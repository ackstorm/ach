// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/cli/exit"
)

func TestSubscription_LoginStatusLogout(t *testing.T) {
	credTestEnv(t)

	openai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/accounts/deviceauth/usercode":
			_, _ = io.WriteString(w, `{"device_auth_id":"d1","user_code":"ABCD-1234","interval":"5"}`)
		case "/api/accounts/deviceauth/token":
			_, _ = io.WriteString(w, `{"authorization_code":"c1","code_challenge":"x","code_verifier":"v1"}`)
		case "/oauth/token":
			_, _ = io.WriteString(w, `{"access_token":"a1","refresh_token":"r1","id_token":"i1"}`)
		}
	}))
	defer openai.Close()
	prev := chatgptAuth
	chatgptAuth = chatgpt.Client{Issuer: openai.URL}
	t.Cleanup(func() { chatgptAuth = prev })

	var put map[string]string
	var methods []string
	connected := false
	ach := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/platform/subscriptions/chatgpt" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		methods = append(methods, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPut:
			_ = json.NewDecoder(r.Body).Decode(&put)
			connected = true
		case http.MethodDelete:
			connected = false
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if connected {
			_, _ = io.WriteString(w, `{"provider":"chatgpt","connected":true,"plan":"pro",`+
				`"chatgpt_email":"me@personal.example","last_refresh_at":"2026-11-30T10:00:00Z"}`)
			return
		}
		_, _ = io.WriteString(w, `{"provider":"chatgpt","connected":false}`)
	}))
	defer ach.Close()
	swapHTTPClientForTest(t, &subscriptionHTTPClient, ach.Client())
	seedProfile(t, "p", oauthProfile(ach.URL))

	run := func(args ...string) (string, string, exit.Code, error) {
		t.Helper()
		return executeCommand(t, newSubscriptionCmd(), args...)
	}

	stdout, stderr, code, err := run("login", "chatgpt")
	if err != nil || code != exit.OK {
		t.Fatalf("login: code=%d err=%v stderr=%s", code, err, stderr)
	}
	if put["access_token"] != "a1" || put["refresh_token"] != "r1" || len(put) != 2 {
		t.Fatalf("PUT body %v", put)
	}
	if !strings.Contains(stderr, "ABCD-1234") || !strings.Contains(stderr, openai.URL+"/codex/device") {
		t.Fatalf("no device prompt: %s", stderr)
	}
	if !strings.Contains(stdout, "plan pro, me@personal.example") {
		t.Fatalf("login stdout %q", stdout)
	}

	if stdout, _, _, err = run("status", "chatgpt"); err != nil || !strings.Contains(stdout, "connected (plan pro") {
		t.Fatalf("status: %q %v", stdout, err)
	}
	stdout, _, _, err = run("status", "chatgpt", "-o", "json")
	if err != nil || !strings.Contains(stdout, `"connected": true`) {
		t.Fatalf("status json: %q %v", stdout, err)
	}
	if stdout, _, _, err = run("logout", "chatgpt"); err != nil || !strings.Contains(stdout, "Removed") {
		t.Fatalf("logout: %q %v", stdout, err)
	}
	if stdout, _, _, err = run("status", "chatgpt"); err != nil || !strings.Contains(stdout, "not connected") {
		t.Fatalf("status after logout: %q %v", stdout, err)
	}

	n := len(methods)
	if _, _, code, err := run("login", "claude"); err == nil || code == exit.OK {
		t.Fatal("an unknown provider was accepted")
	}
	if len(methods) != n {
		t.Fatal("an unknown provider reached ACH")
	}
}
