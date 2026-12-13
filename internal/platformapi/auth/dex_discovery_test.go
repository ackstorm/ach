// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// lateDex is a Dex that answers 503 until up is set.
func lateDex(t *testing.T) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var up atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() || r.URL.Path != "/.well-known/openid-configuration" {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth",
			"token_endpoint": srv.URL + "/token", "jwks_uri": srv.URL + "/keys",
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &up
}

func TestDexDiscovery_RetriesUntilDexAnswers(t *testing.T) {
	srv, up := lateDex(t)
	dex := NewDexDiscovery(srv.URL, "ach", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := dex.Endpoint(); !errors.Is(err, ErrIdPUnreachable) {
		t.Fatalf("Dex down: err = %v, want ErrIdPUnreachable", err)
	}
	if _, err := dex.Verify(t.Context(), "x.y.z"); !errors.Is(err, ErrIdPUnreachable) {
		t.Fatalf("Dex down: Verify err = %v, want ErrIdPUnreachable", err)
	}
	up.Store(true)
	if _, err := dex.Endpoint(); !errors.Is(err, ErrIdPUnreachable) {
		t.Fatalf("inside the backoff window: err = %v, want ErrIdPUnreachable without a new attempt", err)
	}
	dex.failedAt = time.Now().Add(-dexDiscoveryBackoff)
	ep, err := dex.Endpoint()
	if err != nil || ep.AuthURL != srv.URL+"/auth" || ep.TokenURL != srv.URL+"/token" {
		t.Fatalf("Dex up: endpoint = %+v, err = %v", ep, err)
	}
}

// Every way into a login answers 503 while Dex does not answer, spends
// nothing, and reaches Dex once it answers.
func TestLogin_503UntilDexAnswers(t *testing.T) {
	srv, up := lateDex(t)
	dex := NewDexDiscovery(srv.URL, "ach", slog.New(slog.NewTextHandler(io.Discard, nil)))
	f := newAS(t)
	f.deps.Auth.OAuth2Cfg = &oauth2.Config{ClientID: "ach"}
	f.deps.Auth.DexEndpoint = dex.Endpoint
	f.mountConsole()
	device := startDevice(t, f, "cli")

	logins := map[string]func() *httptest.ResponseRecorder{
		"authorize": func() *httptest.ResponseRecorder { return f.do(t, "GET", authorizeURL("cli", nil), nil, nil) },
		"console": func() *httptest.ResponseRecorder {
			return f.do(t, "GET", "/platform/console/session/login", nil, nil)
		},
		"device": func() *httptest.ResponseRecorder {
			return f.do(t, "POST", "/platform/oauth/device", "user_code="+device.UserCode, sameOriginForm)
		},
	}
	for name, login := range logins {
		w := login()
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), dexDownMessage) {
			t.Errorf("%s, Dex down: %d %s, want 503 naming the identity provider", name, w.Code, w.Body)
		}
		if len(w.Result().Cookies()) != 0 {
			t.Errorf("%s, Dex down: set a cookie for a login that did not start", name)
		}
	}
	if parked, err := f.store.RDB.Keys(t.Context(), oauthKey("pending", "*")).Result(); err != nil || len(parked) != 0 {
		t.Errorf("Dex down: parked %v (err %v), want no pending authorization", parked, err)
	}

	up.Store(true)
	dex.failedAt = time.Now().Add(-dexDiscoveryBackoff)
	for name, login := range logins {
		w := login()
		if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(loc, srv.URL+"/auth?") {
			t.Errorf("%s, Dex up: %d Location=%q, want a redirect to Dex", name, w.Code, loc)
		}
	}
}

// A refresh while Dex does not answer is no verdict on the user: the Dex
// token and the sessions stay.
func TestRevalidate_DexDownEndsNothing(t *testing.T) {
	f := newAS(t)
	f.deps.DexRefresh = nil // the real Dex leg
	f.deps.Auth.OAuth2Cfg = &oauth2.Config{ClientID: "ach"}
	f.deps.Auth.DexEndpoint = func() (oauth2.Endpoint, error) { return oauth2.Endpoint{}, ErrIdPUnreachable }
	ctx := t.Context()
	_ = f.store.Put(ctx, dexRefreshKind, "u@x.com", "dex-rt-0", time.Minute)
	if _, err := f.deps.revalidateAtIdP(ctx, "u@x.com"); !errors.Is(err, ErrIdPUnreachable) {
		t.Fatalf("err = %v, want ErrIdPUnreachable", err)
	}
	var cur string
	if ok, _ := f.store.Get(ctx, dexRefreshKind, "u@x.com", &cur); !ok || cur != "dex-rt-0" {
		t.Fatalf("the Dex token must stay: %q (stored %v)", cur, ok)
	}
	if gen, _ := f.store.SessionGen(ctx, "u@x.com", time.Hour); gen != 0 || len(f.refusals) != 0 {
		t.Fatalf("nothing may end: generation %d, refusals %v", gen, f.refusals)
	}
}
