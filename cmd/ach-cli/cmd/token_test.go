// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/cli/config"
	"github.com/ackstorm/ach/internal/cli/oauthlogin"
)

// oauthRefreshCalls counts refresh grants the fake AS served; the refresh
// handler sleeps so two concurrent helpers overlap inside the window.
var oauthRefreshCalls atomic.Int32

// oauthASForTest is a minimal fake AS: metadata + DCR + authorize (bounces
// straight back with a code) + token (code → a.b.c/r1, refresh → d.e.f/r2).
func oauthASForTest(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize",
			"token_endpoint": srv.URL + "/token", "registration_endpoint": srv.URL + "/register",
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "oc_test"})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=thecode&state="+q.Get("state"), 302)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") == "refresh_token" {
			oauthRefreshCalls.Add(1)
			time.Sleep(150 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "d.e.f", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "r2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "a.b.c", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "r1",
		})
	})
	srv = httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	prevOpener, prevClient := oauthlogin.Opener, oauthlogin.HTTPClient
	oauthlogin.HTTPClient = srv.Client()
	oauthlogin.Opener = func(u string) error {
		go func() {
			resp, err := srv.Client().Get(u) // trusts the test cert; follows the loopback redirect
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	t.Cleanup(func() { oauthlogin.Opener, oauthlogin.HTTPClient = prevOpener, prevClient })
	return srv
}

func TestLogin_OAuthDefault_WritesOAuthBlockAndNoKey(t *testing.T) {
	dir := loginTestEnv(t)
	as := oauthASForTest(t)
	_, stderr, code, err := executeLogin(t, "", as.URL, "--profile", "prod")
	if err != nil {
		t.Fatalf("code=%v err=%v stderr=%s", code, err, stderr)
	}
	file, err := config.Load(filepath.Join(dir, "ach", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p := file.Profiles["prod"]
	if p == nil || p.Key != "" || p.OAuth == nil || p.OAuth.AccessToken != "a.b.c" ||
		p.OAuth.ClientID != "oc_test" || p.OAuth.RefreshToken != "r1" {
		t.Fatalf("profile: %+v oauth=%+v", p, p.OAuth)
	}
}

func TestToken_PrintsExactlyTheAccessToken(t *testing.T) {
	dir := loginTestEnv(t)
	as := oauthASForTest(t)
	path := filepath.Join(dir, "ach", "config.yaml")
	save := func(exp time.Time) {
		t.Helper()
		if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
			URL:   as.URL,
			OAuth: &config.OAuthCreds{ClientID: "oc_test", AccessToken: "a.b.c", RefreshToken: "r1", ExpiresAt: exp},
		}}}); err != nil {
			t.Fatal(err)
		}
	}

	save(time.Now().Add(time.Hour))
	stdout, stderr, code, err := executeCommand(t, newTokenCmd())
	if err != nil || stdout != "a.b.c\n" {
		t.Fatalf("fresh: stdout=%q stderr=%q code=%v err=%v", stdout, stderr, code, err)
	}

	// near expiry → refreshed, persisted, and still exactly one line
	save(time.Now().Add(30 * time.Second))
	stdout, _, _, err = executeCommand(t, newTokenCmd())
	if err != nil || stdout != "d.e.f\n" {
		t.Fatalf("refresh: stdout=%q err=%v", stdout, err)
	}
	file, _ := config.Load(path)
	if got := file.Profiles["p"].OAuth; got.RefreshToken != "r2" || got.AccessToken != "d.e.f" {
		t.Fatalf("not persisted: %+v", got)
	}
	if strings.Count(stdout, "\n") != 1 {
		t.Fatalf("credential helpers need exactly one line: %q", stdout)
	}
}

func TestToken_ConcurrentHelpersRefreshOnce(t *testing.T) {
	dir := loginTestEnv(t)
	as := oauthASForTest(t)
	path := filepath.Join(dir, "ach", "config.yaml")
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL:   as.URL,
		OAuth: &config.OAuthCreds{ClientID: "oc_test", AccessToken: "a.b.c", RefreshToken: "r1", ExpiresAt: time.Now()},
	}}}); err != nil {
		t.Fatal(err)
	}
	oauthRefreshCalls.Store(0)
	var wg sync.WaitGroup
	outs := make([]string, 2)
	errs := make([]error, 2)
	for i := range outs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			outs[i], _, _, errs[i] = executeCommand(t, newTokenCmd())
		}(i)
	}
	wg.Wait()
	for i := range outs {
		if errs[i] != nil || outs[i] != "d.e.f\n" {
			t.Fatalf("helper %d: stdout=%q err=%v", i, outs[i], errs[i])
		}
	}
	if n := oauthRefreshCalls.Load(); n != 1 {
		t.Fatalf("refresh grants = %d, want 1 (a second refresh spends the rotated token)", n)
	}
}

// The AS spends the refresh token as it answers: a caller that gives up while
// the refresh is in flight (the launched tool dropped its request) must still
// leave the rotated pair in the profile.
func TestResolveCred_RefreshOutlivesACancelledCaller(t *testing.T) {
	dir := loginTestEnv(t)
	as := oauthASForTest(t)
	path := filepath.Join(dir, "ach", "config.yaml")
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL:   as.URL,
		OAuth: &config.OAuthCreds{ClientID: "oc_test", AccessToken: "a.b.c", RefreshToken: "r1", ExpiresAt: time.Now()},
	}}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop := time.AfterFunc(50*time.Millisecond, cancel) // the fake AS takes 150 ms to answer
	defer stop.Stop()
	c, err := resolveCred(ctx, credFlags{})
	if err != nil || c.Bearer != "d.e.f" {
		t.Fatalf("bearer = %q, err = %v; want the refreshed token", c.Bearer, err)
	}
	file, _ := config.Load(path)
	if got := file.Profiles["p"].OAuth; got.RefreshToken != "r2" {
		t.Fatalf("rotated pair not saved: refresh token %q", got.RefreshToken)
	}
}

func TestToken_KeyProfilePrintsKey(t *testing.T) {
	dir := loginTestEnv(t)
	path := filepath.Join(dir, "ach", "config.yaml")
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL: "https://ach.example.com", Key: testEK,
	}}}); err != nil {
		t.Fatal(err)
	}
	stdout, _, _, err := executeCommand(t, newTokenCmd())
	if err != nil || stdout != testEK+"\n" {
		t.Fatalf("stdout=%q err=%v", stdout, err)
	}
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL: "https://ach.example.com",
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := executeCommand(t, newTokenCmd()); err == nil {
		t.Fatal("a profile with no credential must not print one")
	}
}

// -o headers is what Claude Code's otelHeadersHelper and Codex's
// otel.headers_helper parse: one JSON object of header names to values.
func TestToken_HeadersOutput(t *testing.T) {
	dir := loginTestEnv(t)
	path := filepath.Join(dir, "ach", "config.yaml")
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL: "https://ach.example.com", Key: testEK,
	}}}); err != nil {
		t.Fatal(err)
	}
	stdout, _, _, err := executeCommand(t, newTokenCmd(), "-o", "headers")
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]string
	if err := json.Unmarshal([]byte(stdout), &h); err != nil || len(h) != 1 || h["x-ach-key"] != testEK {
		t.Fatalf("stdout=%q err=%v", stdout, err)
	}
}

// -o oauth is the token-endpoint shape (RFC 6749 §5.1) other tools' credential
// helpers read: the lifetime left lets them ask again before the token expires.
func TestToken_OAuthOutput(t *testing.T) {
	dir := loginTestEnv(t)
	path := filepath.Join(dir, "ach", "config.yaml")
	payload, _ := json.Marshal(map[string]any{"exp": time.Now().Add(time.Hour).Unix()})
	jwt := "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL: "https://ach.example.com",
		OAuth: &config.OAuthCreds{ClientID: "oc", AccessToken: jwt, RefreshToken: "r1",
			ExpiresAt: time.Now().Add(time.Hour)},
	}}}); err != nil {
		t.Fatal(err)
	}
	stdout, _, _, err := executeCommand(t, newTokenCmd(), "-o", "oauth")
	if err != nil {
		t.Fatal(err)
	}
	m := decodeJSON(t, stdout)
	left, _ := m["expires_in"].(float64)
	if len(m) != 3 || m["access_token"] != jwt || m["token_type"] != "Bearer" || left < 3590 || left > 3600 {
		t.Errorf("jwt: %v", m)
	}

	// A key has no expiry to report.
	if err := config.Save(path, &config.File{Default: "p", Profiles: map[string]*config.Profile{"p": {
		URL: "https://ach.example.com", Key: testEK,
	}}}); err != nil {
		t.Fatal(err)
	}
	stdout, _, _, err = executeCommand(t, newTokenCmd(), "-o", "oauth")
	if err != nil {
		t.Fatal(err)
	}
	if m := decodeJSON(t, stdout); len(m) != 2 || m["access_token"] != testEK || m["token_type"] != "Bearer" {
		t.Errorf("key: %v", m)
	}
}

func TestToken_SyntheticModeExit1(t *testing.T) {
	loginTestEnv(t)
	t.Setenv("ACH_URL", "https://synth.example")
	t.Setenv("ACH_KEY", testEK)
	if _, _, code, err := executeCommand(t, newTokenCmd()); err == nil || code != 1 {
		t.Fatalf("code=%d err=%v; want exit 1", code, err)
	}
}

func TestJWTSub(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString
	tok := enc([]byte(`{"alg":"EdDSA"}`)) + "." + enc([]byte(`{"sub":"ai.run@x.com","exp":1}`)) + "." + enc([]byte("sig"))
	if got := jwtSub(tok); got != "ai.run@x.com" {
		t.Fatalf("jwtSub = %q", got)
	}
	if got := jwtSub("ek-abc"); got != "" {
		t.Fatalf("non-JWT: %q", got)
	}
}

// -o bearer is what the MCP header helpers read; --url picks the person's
// sign-in to that ACH, so a config written for one never sends another's token
// to it, nor the key of a machine profile that is active or sorts first.
func TestToken_BearerForURL(t *testing.T) {
	dir := loginTestEnv(t)
	signIn := func(url, token string) *config.Profile {
		return &config.Profile{URL: url, OAuth: &config.OAuthCreds{
			ClientID: "oc_test", AccessToken: token, RefreshToken: "r1", ExpiresAt: time.Now().Add(time.Hour),
		}}
	}
	profiles := map[string]*config.Profile{
		"a":     {URL: "https://a.example.com", Key: testEK},
		"agent": {URL: "https://b.example.com", Key: testEK},
		"me-a":  signIn("https://a.example.com", "me.a.1"),
		"me-b":  signIn("https://b.example.com/", "me.b.1"),
		"robot": {URL: "https://key-only.example.com", Key: testEK},
	}
	path := filepath.Join(dir, "ach", "config.yaml")
	if err := config.Save(path, &config.File{Default: "a", Profiles: profiles}); err != nil {
		t.Fatal(err)
	}
	for url, want := range map[string]string{
		"https://a.example.com/": "me.a.1", "https://b.example.com": "me.b.1",
		"https://c.example.com": "", "https://key-only.example.com": "",
	} {
		stdout, _, _, err := executeCommand(t, newTokenCmd(), "--url", url, "-o", "bearer")
		if want == "" {
			if err == nil {
				t.Errorf("%s: want an error", url)
			}
			continue
		}
		if err != nil || stdout != `{"Authorization":"Bearer `+want+`"}`+"\n" {
			t.Errorf("%s: stdout=%q err=%v", url, stdout, err)
		}
	}
}
