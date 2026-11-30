// SPDX-License-Identifier: Apache-2.0

package chatgpt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeToken builds an unsigned JWT with the given payload.
func fakeToken(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func TestParseAccessToken(t *testing.T) {
	exp := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	good := fakeToken(t, map[string]any{
		"exp":                            exp.Unix(),
		"https://api.openai.com/auth":    map[string]any{"chatgpt_account_id": "acc-1", "chatgpt_plan_type": "pro"},
		"https://api.openai.com/profile": map[string]any{"email": "someone@personal.example"},
	})
	c, err := ParseAccessToken(good)
	if err != nil {
		t.Fatal(err)
	}
	want := Claims{AccountID: "acc-1", Email: "someone@personal.example", Plan: "pro", ExpiresAt: exp}
	if c != want {
		t.Fatalf("claims = %+v, want %+v", c, want)
	}

	for name, tok := range map[string]string{
		"not a JWT":     "sk-abc",
		"no auth claim": fakeToken(t, map[string]any{"exp": exp.Unix()}),
		"no account id": fakeToken(t, map[string]any{"exp": exp.Unix(), "https://api.openai.com/auth": map[string]any{}}),
		"no exp":        fakeToken(t, map[string]any{"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "a"}}),
		"bad payload":   "a.!!!.c",
	} {
		if _, err := ParseAccessToken(tok); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestRefresh(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		wantErr   error // nil: success
		transient bool
		wantRT    string
	}{
		{name: "rotated", status: 200, body: `{"access_token":"a2","refresh_token":"r2"}`, wantRT: "r2"},
		{name: "no new refresh token keeps the old", status: 200, body: `{"access_token":"a2"}`, wantRT: "r1"},
		{name: "reused", status: 401, body: `{"error":{"code":"refresh_token_reused"}}`, wantErr: ErrRefreshRejected},
		{name: "expired code at top level", status: 400, body: `{"code":"refresh_token_expired"}`, wantErr: ErrRefreshRejected},
		{name: "invalid_grant", status: 400, body: `{"error":"invalid_grant"}`, wantErr: ErrRefreshRejected},
		{name: "any 401", status: 401, body: `{}`, wantErr: ErrRefreshRejected},
		{name: "server error", status: 502, body: `oops`, transient: true},
		{name: "other 400", status: 400, body: `{"error":"invalid_request"}`, transient: true},
		{name: "200 without access token", status: 200, body: `{}`, transient: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/oauth/token" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("request %s %s", r.URL.Path, r.Header.Get("Content-Type"))
				}
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			toks, err := Client{Issuer: srv.URL}.Refresh(context.Background(), "r1")
			if got["grant_type"] != "refresh_token" || got["refresh_token"] != "r1" || got["client_id"] != ClientID {
				t.Errorf("sent %v", got)
			}
			switch {
			case tc.transient:
				if err == nil || errors.Is(err, ErrRefreshRejected) {
					t.Fatalf("err = %v, want a transient error", err)
				}
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			default:
				if err != nil || toks.AccessToken != "a2" || toks.RefreshToken != tc.wantRT {
					t.Fatalf("got %+v %v", toks, err)
				}
			}
		})
	}
}

func TestDeviceLogin(t *testing.T) {
	polls := 0
	var exchange url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/accounts/deviceauth/usercode":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["client_id"] != ClientID {
				t.Errorf("usercode client_id = %q", body["client_id"])
			}
			_, _ = io.WriteString(w, `{"device_auth_id":"dev-1","user_code":"ABCD-1234","interval":"5"}`)
		case "/api/accounts/deviceauth/token":
			polls++
			if polls == 1 {
				w.WriteHeader(http.StatusForbidden) // not approved yet
				return
			}
			_, _ = io.WriteString(w, `{"authorization_code":"code-1","code_challenge":"ch","code_verifier":"ver-1"}`)
		case "/oauth/token":
			_ = r.ParseForm()
			exchange = r.PostForm
			_, _ = io.WriteString(w, `{"access_token":"a1","refresh_token":"r1","id_token":"i1"}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := Client{Issuer: srv.URL}
	dc, err := c.RequestDeviceCode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dc.UserCode != "ABCD-1234" || dc.VerificationURL != srv.URL+"/codex/device" || dc.interval != 5*time.Second {
		t.Fatalf("device code = %+v", dc)
	}
	dc.interval = time.Millisecond
	toks, err := c.CompleteDeviceLogin(context.Background(), dc)
	if err != nil {
		t.Fatal(err)
	}
	if toks != (Tokens{AccessToken: "a1", RefreshToken: "r1"}) {
		t.Fatalf("tokens = %+v", toks)
	}
	if polls != 2 {
		t.Errorf("polls = %d, want 2", polls)
	}
	want := map[string]string{
		"grant_type": "authorization_code", "client_id": ClientID, "code": "code-1",
		"code_verifier": "ver-1", "redirect_uri": srv.URL + "/deviceauth/callback",
	}
	for k, v := range want {
		if exchange.Get(k) != v {
			t.Errorf("exchange %s = %q, want %q", k, exchange.Get(k), v)
		}
	}
}

func TestDeviceLoginRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, err := Client{Issuer: srv.URL}.CompleteDeviceLogin(context.Background(), DeviceCode{deviceAuthID: "d", UserCode: "u", interval: time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("err = %v", err)
	}
}
