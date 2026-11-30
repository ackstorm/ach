//go:build e2e

// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestChatGPTSubscription_LoginRequired — e2e-chatgpt (scripts/cluster.sh) is
// a chatgpt/ deployment, so the forwarder sends the caller's own ChatGPT
// login to it. A caller with none (here an ek_ whose owner never ran
// `ach-cli subscription login chatgpt`) is refused by the forwarder before
// LiteLLM sees the request, and the owner's subscription reads as not
// connected. The full path to OpenAI is not exercised: LiteLLM sends a client
// ChatGPT token only to chatgpt.com.
func TestChatGPTSubscription_LoginRequired(t *testing.T) {
	phase4SuiteGuard(t)
	base := "http://" + phase4GatewayAuthority(t)
	jwt := oauthLogin(t, base, "").Access
	k := keysAPI{t: t, base: base, jwt: jwt}
	keyID, ek := k.create("env-groups", fmt.Sprintf("chatgpt-%d", time.Now().UnixNano()), nil)
	t.Cleanup(func() { _ = k.revoke(keyID) })

	req, _ := http.NewRequest(http.MethodPost, base+"/v1/responses",
		strings.NewReader(`{"model":"e2e-chatgpt","input":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-ach-key", ek)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "chatgpt_login_required") {
		t.Fatalf("POST /v1/responses e2e-chatgpt: %d %s, want 403 chatgpt_login_required", resp.StatusCode, body)
	}

	req, _ = http.NewRequest(http.MethodGet, base+"/platform/subscriptions/chatgpt", nil)
	req.Header.Set("Authorization", "Bearer "+jwt)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"connected":false`) {
		t.Fatalf("GET /platform/subscriptions/chatgpt: %d %s", resp.StatusCode, body)
	}
}
