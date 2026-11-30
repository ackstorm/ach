// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/chatgptlogin"
	"github.com/ackstorm/ach/internal/forwarder/precheck"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
)

type chatgptCaps struct{}

func (chatgptCaps) ListDeploymentCapabilities(context.Context) (map[string]litellm.ModelCaps, error) {
	chatgpt, openai := "chatgpt", "openai"
	return map[string]litellm.ModelCaps{
		"chatgpt/gpt-5.6-sol": {LiteLLMProvider: &chatgpt},
		"gpt-4o-mini":         {LiteLLMProvider: &openai},
	}, nil
}

func (chatgptCaps) ModelGroupAliases(context.Context) (map[string]string, error) {
	return map[string]string{"sol": "chatgpt/gpt-5.6-sol"}, nil
}

// clientChatGPTToken is an unsigned JWT carrying the ChatGPT auth claim.
var clientChatGPTToken = "h." + base64.RawURLEncoding.EncodeToString([]byte(
	`{"exp":4102444800,"https://api.openai.com/auth":{"chatgpt_account_id":"client-acc"}}`)) + ".s"

type fakeLogins struct {
	err    error
	owners []string
}

func (f *fakeLogins) Token(_ context.Context, owner string) (string, string, error) {
	f.owners = append(f.owners, owner)
	return "chatgpt-token-" + owner, "acc-1", f.err
}

func TestHandlerV1_ChatGPTLogin(t *testing.T) {
	var gotAuth, gotAccount string
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotAuth, gotAccount = r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-ID")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	pk := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "ana@corp.example"}
	ek := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "bo@corp.example", Environment: "env1"}
	for _, tc := range []struct {
		name       string
		kc         middleware.KeyContext
		body       string
		clientAuth string // "" = a non-ChatGPT bearer
		loginErr   error
		wantStatus int
		wantAuth   string // upstream Authorization; "" = none
		wantOwner  string // "" = no lookup
	}{
		{name: "the client's own ChatGPT login wins", kc: pk, body: `{"model":"chatgpt/gpt-5.6-sol"}`,
			clientAuth: "Bearer " + clientChatGPTToken, wantStatus: 200, wantAuth: "Bearer " + clientChatGPTToken},
		{name: "chatgpt model", kc: pk, body: `{"model":"chatgpt/gpt-5.6-sol"}`,
			wantStatus: 200, wantAuth: "Bearer chatgpt-token-ana@corp.example", wantOwner: "ana@corp.example"},
		{name: "alias of a chatgpt model", kc: pk, body: `{"model":"sol","input":"hi"}`,
			wantStatus: 200, wantAuth: "Bearer chatgpt-token-ana@corp.example", wantOwner: "ana@corp.example"},
		{name: "ek_ uses its owner's login", kc: ek, body: `{"model":"chatgpt/gpt-5.6-sol"}`,
			wantStatus: 200, wantAuth: "Bearer chatgpt-token-bo@corp.example", wantOwner: "bo@corp.example"},
		{name: "other provider", kc: pk, body: `{"model":"gpt-4o-mini"}`, wantStatus: 200},
		{name: "unknown model", kc: pk, body: `{"model":"nope"}`, wantStatus: 200},
		{name: "no model", kc: pk, body: `{"input":"hi"}`, wantStatus: 200},
		{name: "no login", kc: pk, body: `{"model":"chatgpt/gpt-5.6-sol"}`, loginErr: chatgptlogin.ErrLoginRequired,
			wantStatus: 403, wantOwner: "ana@corp.example"},
		{name: "OpenAI unreachable", kc: pk, body: `{"model":"chatgpt/gpt-5.6-sol"}`, loginErr: chatgptlogin.ErrUnreachable,
			wantStatus: 503, wantOwner: "ana@corp.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotAuth, gotAccount, calls = "", "", 0
			logins := &fakeLogins{err: tc.loginErr}
			deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider(), TeamsResolver: &mockTeamsResolver{}}, newBIPResolver())
			deps.Deps.Caps = litellm.NewCapsCache(chatgptCaps{}, slog.Default())
			deps.ChatGPT = logins

			r := requestWithKC(t, http.MethodPost, "/v1/responses", tc.kc, tc.body)
			r.Header.Set("Authorization", "Bearer not-a-chatgpt-token")
			if tc.clientAuth != "" {
				r.Header.Set("Authorization", tc.clientAuth)
			}
			w := httptest.NewRecorder()
			HandlerV1(deps).ServeHTTP(w, r)

			if w.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.wantStatus, w.Body)
			}
			if tc.wantOwner == "" && len(logins.owners) != 0 || tc.wantOwner != "" && (len(logins.owners) != 1 || logins.owners[0] != tc.wantOwner) {
				t.Fatalf("login lookups %v, want %q", logins.owners, tc.wantOwner)
			}
			if tc.wantStatus != 200 {
				if calls != 0 {
					t.Fatal("a refused request reached LiteLLM")
				}
				if want := map[int]string{403: "chatgpt_login_required", 503: "chatgpt_unreachable"}[tc.wantStatus]; !strings.Contains(w.Body.String(), want) {
					t.Fatalf("body %s, want code %s", w.Body, want)
				}
				return
			}
			if tc.clientAuth != "" {
				if gotAuth != tc.wantAuth || gotAccount != "" {
					t.Fatalf("upstream Authorization %q account %q, want the client's untouched", gotAuth, gotAccount)
				}
			} else if tc.wantAuth != "" {
				if gotAuth != tc.wantAuth || gotAccount != "acc-1" {
					t.Fatalf("upstream Authorization %q account %q", gotAuth, gotAccount)
				}
			} else if gotAccount != "" || gotAuth != "Bearer not-a-chatgpt-token" {
				t.Fatalf("a non-chatgpt model's headers changed: %q %q", gotAuth, gotAccount)
			}
		})
	}
}
