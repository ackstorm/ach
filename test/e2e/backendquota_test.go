//go:build e2e

// SPDX-License-Identifier: Apache-2.0

// BackendQuota end to end: a quota of 2 tool calls per person per day on
// demo-mcp-nojwt refuses the third with 429 quota_exceeded, and deleting the
// quota lifts the limit. Each run names its own quota, so a kept cluster's
// earlier counters never apply.

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBackendQuotaMCP(t *testing.T) {
	phase4SuiteGuard(t)
	if err := waitDeploymentReady(t, phase4Namespace, mcpEchoDeployment, 15*time.Second); err != nil {
		t.Skipf("ach-mcp-echo Deployment not Ready (%v); run `make cluster-up` with testMocks.mcpEcho.enabled=true", err)
	}

	gatewayLocal := "8197"
	gwCleanup := phase4StartGatewayPortForward(t, gatewayLocal)
	defer gwCleanup()
	pk := phase4AcquirePkAutomatically(t, phase4GatewayAuthority(t))

	name := fmt.Sprintf("bq-e2e-%d", time.Now().Unix())
	path := filepath.Join(t.TempDir(), "quota.yaml")
	manifest := fmt.Sprintf(`apiVersion: ach.ackstorm.ai/v1alpha1
kind: BackendQuota
metadata:
  name: %s
  namespace: %s
spec:
  target:
    kind: MCPServer
    name: %s
  perUser:
    calls: 2
    period: week
`, name, phase4Namespace, bipNoJWTRouteName)
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runCmd("kubectl", "apply", "-f", path); err != nil {
		t.Fatalf("apply quota: %v\n%s", err, out)
	}
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			_, _ = runCmd("kubectl", "delete", "-f", path, "--wait=true")
		}
	})
	waitForACHPostgresCount(t, "backend_quotas", "name='"+name+"'", 1, 30*time.Second)

	// The forwarder sees the quota within one NOTIFY; call until the first
	// refusal, which comes once two calls have counted.
	url := fmt.Sprintf("http://localhost:%s/mcp/%s/", gatewayLocal, bipNoJWTRouteName)
	var status int
	var body []byte
	var hdr http.Header
	for i := 0; i < 22 && status != http.StatusTooManyRequests; i++ {
		status, body, hdr = postEchoCall(t, url, pk, bipNoJWTRouteName)
		if status != http.StatusOK && status != http.StatusTooManyRequests {
			t.Fatalf("call %d: status %d body %s", i+1, status, body)
		}
		if status == http.StatusOK {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("no 429 within 22 calls on a quota of 2")
	}
	var env struct {
		Error struct {
			Data struct {
				Code string `json:"code"`
			} `json:"data"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &env)
	if env.Error.Data.Code != "quota_exceeded" {
		t.Fatalf("429 code = %q, want quota_exceeded; body %s", env.Error.Data.Code, body)
	}
	if s, err := strconv.Atoi(hdr.Get("Retry-After")); err != nil || s <= 0 {
		t.Fatalf("Retry-After = %q, want seconds > 0", hdr.Get("Retry-After"))
	}

	if out, err := runCmd("kubectl", "delete", "-f", path, "--wait=true"); err != nil {
		t.Fatalf("delete quota: %v\n%s", err, out)
	}
	deleted = true
	for i := 0; ; i++ {
		if status, _, _ = postEchoCall(t, url, pk, bipNoJWTRouteName); status == http.StatusOK {
			break
		}
		if i == 60 {
			t.Fatalf("calls still refused (%d) 30 s after the quota was deleted", status)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// postEchoCall sends the echo tools/call callEchoViaForwarder sends and
// returns the status, body and headers without judging them.
func postEchoCall(t *testing.T, url, pk, server string) (int, []byte, http.Header) {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"%s.echo","arguments":{"text":"hola-quota"}}}`, server)
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("x-ach-key", pk)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, resp.Header
}
