// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/jwt"
	"github.com/ackstorm/ach/internal/forwarder/precheck"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/go-chi/chi/v5"
)

// fakeBIPResolver is a tiny in-memory BIPResolver for handler unit
// tests. Keyed by (kind, name) → row pointer; returns nil for absent
// keys mirroring bipcache.Cache.Resolve semantics.
type fakeBIPResolver struct {
	rows map[string]*db.BIPRow
}

func (f *fakeBIPResolver) Resolve(kind, name string) *db.BIPRow {
	if f == nil {
		return nil
	}
	return f.rows[kind+"/"+name]
}

func newBIPResolver(rows ...*db.BIPRow) *fakeBIPResolver {
	f := &fakeBIPResolver{rows: map[string]*db.BIPRow{}}
	for _, r := range rows {
		f.rows[r.TargetKind+"/"+r.TargetName] = r
	}
	return f
}

// fakeEnvProvider satisfies precheck.EnvProvider for unit tests.
type fakeEnvProvider struct {
	byName map[string]db.EnvironmentRow
}

func (f *fakeEnvProvider) Get(name string) (*db.EnvironmentRow, bool) {
	r, ok := f.byName[name]
	if !ok {
		return nil, false
	}
	return &r, true
}

func (f *fakeEnvProvider) List() []db.EnvironmentRow {
	out := make([]db.EnvironmentRow, 0, len(f.byName))
	for _, r := range f.byName {
		out = append(out, r)
	}
	return out
}

func newEnvProvider(rows ...db.EnvironmentRow) *fakeEnvProvider {
	f := &fakeEnvProvider{byName: map[string]db.EnvironmentRow{}}
	for _, r := range rows {
		f.byName[r.Name] = r
	}
	return f
}

type mockSigner struct {
	mu          sync.Mutex
	lastClaims  jwt.Claims
	signCalls   int
	returnToken string
	returnErr   error
}

func (m *mockSigner) Sign(_ context.Context, c jwt.Claims) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.signCalls++
	m.lastClaims = c
	if m.returnErr != nil {
		return "", m.returnErr
	}
	if m.returnToken == "" {
		return "TOKEN", nil
	}
	return m.returnToken, nil
}

func (m *mockSigner) JWKS() []jwt.JWK { return nil }

func (m *mockSigner) Loaded() bool { return true }

type mockTeamsResolver struct {
	teams []string
	err   error
}

func (m *mockTeamsResolver) Resolve(_ context.Context, _ string) ([]string, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.teams, nil
}

func makeEnvRow(name string, mcps, a2as, teams []string) db.EnvironmentRow {
	return db.EnvironmentRow{
		Namespace:         "ach-system",
		Name:              name,
		AuthorizedTeams:   teams,
		RuntimeMCPServers: mcps,
		RuntimeA2AAgents:  a2as,
	}
}

func makeBIPRow(name, kind, target string, forwardJWT bool) *db.BIPRow {
	return &db.BIPRow{
		Namespace:          "ach-system",
		Name:               name,
		TargetKind:         kind,
		TargetName:         target,
		ForwardIdentityJWT: forwardJWT,
	}
}

// requestWithKC constructs a request with KeyContext + request-id attached.
// Returns the request configured with chi URL params for {name} routes.
func requestWithKC(t *testing.T, method, path string, kc middleware.KeyContext, body string) *http.Request {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.ContentLength = int64(len(body))
	}
	ctx := middleware.WithKeyContext(r.Context(), &keystore.KeyInfo{
		KeyID:              kc.KeyID,
		KeyType:            kc.KeyType,
		OwnerEmail:         kc.OwnerEmail,
		Environment:        kc.Environment,
		LiteLLMToken:       kc.LiteLLMToken,
		LiteLLMKeyMaterial: kc.LiteLLMKeyMaterial,
		LiteLLMUserID:      kc.LiteLLMUserID,
	}, kc.IsAdmin)
	ctx = middleware.WithRequestID(ctx, "req_test")
	return r.WithContext(ctx)
}

func upstreamSpy() (*httptest.Server, *upstreamRec) {
	rec := &upstreamRec{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A development host may probe every port that opens; no route forwards to "/".
		if r.URL.Path == "/" {
			return
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.calls++
		rec.lastAuth = r.Header.Get("Authorization")
		rec.lastKey = r.Header.Get("X-Litellm-Api-Key")
		rec.lastTags = r.Header.Get("X-Litellm-Tags")
		body, _ := io.ReadAll(r.Body)
		rec.lastBody = body
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	return srv, rec
}

type upstreamRec struct {
	mu       sync.Mutex
	calls    int
	lastAuth string
	lastKey  string
	lastTags string
	lastBody []byte
}

func (r *upstreamRec) LastTags() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastTags
}

func (r *upstreamRec) LastKey() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastKey
}

func (r *upstreamRec) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}
func (r *upstreamRec) LastAuth() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastAuth
}
func (r *upstreamRec) LastBody() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastBody
}

func mkDeps(t *testing.T, upstream *httptest.Server, signer jwt.Signer, resolver precheck.Deps, bipResolver BIPResolver) HandlerDeps {
	t.Helper()
	u := mustParseURL(t, upstream.URL)
	return HandlerDeps{
		Deps: Deps{
			LiteLLMUpstream: u,
			Logger:          slog.Default(),
		},
		Signer:       signer,
		BIPResolver:  bipResolver,
		PrecheckDeps: resolver,
		BaseURL:      "https://ach.example.com",
	}
}

// H1: HandlerV1 with pk_ — pure proxy, no JWT, body unchanged.
func TestHandlerV1_PkPassthrough(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	signer := &mockSigner{}
	deps := mkDeps(t, upstream, signer, precheck.Deps{EnvProvider: newEnvProvider(), TeamsResolver: &mockTeamsResolver{}}, newBIPResolver())

	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}
	body := `{"model":"x","messages":[]}`
	r := requestWithKC(t, http.MethodPost, "/v1/chat/completions", kc, body)
	w := httptest.NewRecorder()
	HandlerV1(deps)(w, r)

	if rec.Calls() != 1 {
		t.Errorf("upstream calls = %d; want 1", rec.Calls())
	}
	if rec.LastAuth() != "" {
		t.Errorf("Authorization = %q; want empty (no JWT on /v1)", rec.LastAuth())
	}
	if signer.signCalls != 0 {
		t.Errorf("signer called %d times on /v1; want 0", signer.signCalls)
	}
	// body must be byte-identical to input for pk_ traffic
	if string(rec.LastBody()) != body {
		t.Errorf("body changed for pk_; got %s; want %s", rec.LastBody(), body)
	}
}

// A WebSocket on /v1/responses is answered 426 without reaching LiteLLM; the
// same upgrade on /v1/realtime is still forwarded.
func TestHandlerV1_ResponsesWebSocket426(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider()}, newBIPResolver())
	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}

	r := requestWithKC(t, http.MethodGet, "/v1/responses", kc, "")
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	w := httptest.NewRecorder()
	HandlerV1(deps)(w, r)
	if w.Code != http.StatusUpgradeRequired {
		t.Errorf("status = %d; want 426", w.Code)
	}
	if rec.Calls() != 0 {
		t.Errorf("upstream calls = %d; want 0", rec.Calls())
	}

	r = requestWithKC(t, http.MethodGet, "/v1/realtime", kc, "")
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	HandlerV1(deps)(httptest.NewRecorder(), r)
	if rec.Calls() != 1 {
		t.Errorf("realtime upstream calls = %d; want 1", rec.Calls())
	}
}

// LiteLLM's /v1/a2a/* reaches an agent past the /a2a/{name} precheck, JWT
// and quota: it is answered 404 without reaching LiteLLM, encoded or not.
func TestHandlerV1_A2ARouteNotAllowed(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider()}, newBIPResolver())
	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}

	for _, path := range []string{
		"/v1/a2a/codex/message/send",
		"/v1/a2a/codex",
		"/v1/a2a",
		"/v1/%61%32a/codex/message/send",
	} {
		r := requestWithKC(t, http.MethodPost, path, kc, `{"jsonrpc":"2.0","id":1,"method":"message/send"}`)
		w := httptest.NewRecorder()
		HandlerV1(deps)(w, r)
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		if w.Code != http.StatusNotFound || env.Error.Code != "route_not_allowed" {
			t.Errorf("%s: status %d code %q; want 404 route_not_allowed", path, w.Code, env.Error.Code)
		}
	}
	if rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d; want 0", rec.Calls())
	}

	r := requestWithKC(t, http.MethodPost, "/v1/a2aish", kc, `{"model":"x"}`)
	HandlerV1(deps)(httptest.NewRecorder(), r)
	if rec.Calls() != 1 {
		t.Errorf("/v1/a2aish upstream calls = %d; want 1", rec.Calls())
	}
}

// H14: HandlerV1 with ek_ + Environment → the three budget tags ride the
// x-litellm-tags header and the body reaches LiteLLM byte-for-byte (the
// FWD-06 metadata.tags rewrite is gone).
func TestHandlerV1_EkTagStamping(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider()}, newBIPResolver())

	const body = `{"model":"x"}`
	kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "prod", KeyID: "ek_7"}
	r := requestWithKC(t, http.MethodPost, "/v1/chat/completions", kc, body)
	w := httptest.NewRecorder()
	HandlerV1(deps)(w, r)

	if rec.Calls() != 1 {
		t.Fatalf("upstream calls = %d", rec.Calls())
	}
	if got, want := rec.LastTags(), "user:u@e,environment:prod,key:ek_7"; got != want {
		t.Errorf("x-litellm-tags = %q; want %q", got, want)
	}
	if string(rec.LastBody()) != body {
		t.Errorf("body = %s; want it untouched", rec.LastBody())
	}
}

// H3: with a BIP, an ek_ carries exactly its owner's pk_ claims plus azp, and
// that JWT replaces any client Authorization.
func TestHandlerMCPAndA2A_EkJWTEqualsOwnerPkJWT(t *testing.T) {
	for _, tc := range []struct {
		name   string
		h      func(HandlerDeps) http.HandlerFunc
		kind   string
		target string
		path   string
	}{
		{name: "mcp", h: HandlerMCP, kind: "MCPServer", target: "server-x", path: "/mcp/server-x"},
		{name: "a2a", h: HandlerA2A, kind: "A2AAgent", target: "agent-x", path: "/a2a/agent-x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream, rec := upstreamSpy()
			defer upstream.Close()
			// "other" also hosts the target: the owner's pk_ is granted through
			// both Environments, so the ek_ bound to "demo" carries both teams.
			bound := makeEnvRow("demo", []string{"server-x"}, []string{"agent-x"}, []string{"team-a"})
			other := makeEnvRow("other", []string{"server-x"}, []string{"agent-x"}, []string{"team-b"})
			signer := &mockSigner{returnToken: "ACH-TOKEN"}
			deps := mkDeps(t, upstream, signer, precheck.Deps{
				EnvProvider:   newEnvProvider(bound, other),
				TeamsResolver: &mockTeamsResolver{teams: []string{"team-a", "team-b"}},
			}, newBIPResolver(makeBIPRow("pol-a", tc.kind, tc.target, true)))

			mint := func(kc middleware.KeyContext) jwt.Claims {
				t.Helper()
				r := requestWithKC(t, http.MethodPost, tc.path, kc, "{}")
				r.Header.Set("Authorization", "Bearer client-token")
				chiWithName(tc.h(deps))(httptest.NewRecorder(), r)
				if rec.LastAuth() != "Bearer ACH-TOKEN" {
					t.Fatalf("upstream Authorization = %q; want the minted JWT", rec.LastAuth())
				}
				return signer.lastClaims
			}

			pk := mint(middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"})
			ek := mint(middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"})

			if ek.Azp != "ek:demo" {
				t.Errorf("ek_ azp = %q; want ek:demo", ek.Azp)
			}
			if pk.Azp != "" {
				t.Errorf("pk_ azp = %q; want empty", pk.Azp)
			}
			ek.Azp = ""
			if !reflect.DeepEqual(ek, pk) {
				t.Errorf("ek_ claims = %+v; want the owner's pk_ claims %+v", ek, pk)
			}
			if !slices.Equal(ek.Groups, []string{"team-a", "team-b"}) {
				t.Errorf("groups = %v; want [team-a team-b]", ek.Groups)
			}
		})
	}
}

// Without a BIP an ek_ gets no JWT, and a client Authorization never reaches
// the backend. An opted-out BIP resolves to nil too, so it takes this branch.
func TestHandlerMCPAndA2A_EkNoPolicyStripsAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    func(HandlerDeps) http.HandlerFunc
		path string
	}{
		{name: "mcp", h: HandlerMCP, path: "/mcp/server-x"},
		{name: "a2a", h: HandlerA2A, path: "/a2a/agent-x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream, rec := upstreamSpy()
			defer upstream.Close()
			env := makeEnvRow("demo", []string{"server-x"}, []string{"agent-x"}, []string{"team-a"})
			signer := &mockSigner{returnToken: "ACH-TOKEN"}
			deps := mkDeps(t, upstream, signer, precheck.Deps{
				EnvProvider:   newEnvProvider(env),
				TeamsResolver: &mockTeamsResolver{teams: []string{"team-a"}},
			}, newBIPResolver())
			kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}
			r := requestWithKC(t, http.MethodPost, tc.path, kc, "{}")
			r.Header.Set("Authorization", "Bearer client-token")

			chiWithName(tc.h(deps))(httptest.NewRecorder(), r)
			if rec.Calls() != 1 {
				t.Fatalf("upstream calls = %d; want 1", rec.Calls())
			}
			if rec.LastAuth() != "" {
				t.Fatalf("upstream Authorization = %q; want empty", rec.LastAuth())
			}
			if signer.signCalls != 0 {
				t.Fatalf("signer calls = %d; want 0", signer.signCalls)
			}
		})
	}
}

// H4: HandlerMCP with no BIP → no JWT, request forwarded.
func TestHandlerMCP_NoPolicyNoJWT(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", []string{"server-x"}, nil, []string{"team-a"})
	signer := &mockSigner{}
	deps := mkDeps(t, upstream, signer, precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{teams: []string{"team-a"}}}, newBIPResolver())

	kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}
	r := requestWithKC(t, http.MethodGet, "/mcp/server-x", kc, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "server-x")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	HandlerMCP(deps)(w, r)

	if rec.Calls() != 1 {
		t.Fatalf("upstream calls = %d", rec.Calls())
	}
	if rec.LastAuth() != "" {
		t.Errorf("Authorization = %q; want empty (no BIP)", rec.LastAuth())
	}
	if signer.signCalls != 0 {
		t.Errorf("signer.signCalls = %d; want 0", signer.signCalls)
	}
}

// H6: HandlerMCP — precheck fails (ek_ name not in env) → 403 envelope, upstream not reached.
func TestHandlerMCP_PrecheckFail(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", []string{"server-x"}, nil, nil)
	deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{}}, newBIPResolver())

	kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}
	r := requestWithKC(t, http.MethodGet, "/mcp/server-MISSING", kc, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "server-MISSING")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	HandlerMCP(deps)(w, r)

	if w.Code != http.StatusForbidden {
		t.Errorf("status = %d; want 403", w.Code)
	}
	if rec.Calls() != 0 {
		t.Errorf("upstream calls = %d; want 0 (failure must not reach upstream)", rec.Calls())
	}
	var env2 struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env2); err != nil {
		t.Fatalf("unmarshal: %v; body=%s", err, w.Body.String())
	}
	if env2.Error.Code != "unauthorized_resource" {
		t.Errorf("code = %s; want unauthorized_resource", env2.Error.Code)
	}
}

// H11: HandlerA2A claims aud is "a2a:<name>".
func TestHandlerA2A_ClaimsShape(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", nil, []string{"agent-y"}, []string{"team"})
	bipRow := makeBIPRow("pol-a", "A2AAgent", "agent-y", true)
	signer := &mockSigner{}
	deps := mkDeps(t, upstream, signer, precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{teams: []string{"team"}}}, newBIPResolver(bipRow))

	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}
	r := requestWithKC(t, http.MethodGet, "/a2a/agent-y", kc, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "agent-y")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	HandlerA2A(deps)(w, r)

	if signer.lastClaims.Aud != "a2a:agent-y" {
		t.Errorf("aud = %s; want a2a:agent-y", signer.lastClaims.Aud)
	}
}

// H9: HandlerMCP — signing failure → 500 envelope, upstream not reached.
func TestHandlerMCP_SigningFailure(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", []string{"server-x"}, nil, []string{"team"})
	bipRow := makeBIPRow("pol-a", "MCPServer", "server-x", true)
	signer := &mockSigner{returnErr: errors.New("signer down")}
	deps := mkDeps(t, upstream, signer, precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{teams: []string{"team"}}}, newBIPResolver(bipRow))

	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}
	r := requestWithKC(t, http.MethodGet, "/mcp/server-x", kc, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "server-x")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	HandlerMCP(deps)(w, r)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d; want 500", w.Code)
	}
	if rec.Calls() != 0 {
		t.Errorf("upstream calls = %d; want 0", rec.Calls())
	}
	var env2 struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env2)
	if env2.Error.Code != "internal_error" {
		t.Errorf("code = %s; want internal_error", env2.Error.Code)
	}
}

// H10: HandlerMCP — on a resolving BIP the forwarder emits an Info
// "backend identity forwarded" log (the BFI visibility hook) carrying the
// target, audience and owner so operators can confirm identity forwarding
// from the logs, not just metrics.
func TestHandlerMCP_LogsBFIOnMint(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	env := makeEnvRow("demo", []string{"server-x"}, nil, []string{"team"})
	bipRow := makeBIPRow("pol-a", "MCPServer", "server-x", true)
	deps := mkDeps(t, upstream, &mockSigner{returnToken: "JWT"},
		precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{teams: []string{"team"}}}, newBIPResolver(bipRow))
	deps.Deps.Logger = logger // capture the BFI line

	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}
	r := requestWithKC(t, http.MethodGet, "/mcp/server-x", kc, "")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "server-x")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	HandlerMCP(deps)(httptest.NewRecorder(), r)

	const wantMsg = "forwarder: backend identity forwarded (JWT minted)"
	var rec struct {
		Msg    string `json:"msg"`
		Kind   string `json:"kind"`
		Target string `json:"target"`
		Aud    string `json:"aud"`
		Owner  string `json:"owner"`
	}
	found := false
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line not JSON: %q (%v)", line, err)
		}
		if rec.Msg == wantMsg {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("BFI log line %q not emitted; logs:\n%s", wantMsg, buf.String())
	}
	if rec.Kind != "MCPServer" || rec.Target != "server-x" || rec.Aud != "mcp:server-x" || rec.Owner != "u@e" {
		t.Errorf("BFI log fields = %+v; want kind=MCPServer target=server-x aud=mcp:server-x owner=u@e", rec)
	}
}

// classifyPrecheckErr sanity table.
func TestClassifyPrecheckErr(t *testing.T) {
	tests := []struct {
		err        error
		wantStatus int
		wantCode   string
	}{
		{precheck.ErrUnauthorizedResource, http.StatusForbidden, "unauthorized_resource"},
		{precheck.ErrUnauthorizedTeam, http.StatusForbidden, "unauthorized_team"},
		{precheck.ErrLiteLLMUnreachable, http.StatusServiceUnavailable, "litellm_unreachable"},
		{precheck.ErrInvalidKeyType, http.StatusUnauthorized, "invalid_key_type"},
		{errors.New("anything else"), http.StatusInternalServerError, "internal_error"},
	}
	for _, tt := range tests {
		_, status, code := classifyPrecheckErr(tt.err)
		if status != tt.wantStatus || code != tt.wantCode {
			t.Errorf("err=%v → (%d, %s); want (%d, %s)", tt.err, status, code, tt.wantStatus, tt.wantCode)
		}
	}
}

// An ek_ never carries a team its owner is not in, even one its Environment
// authorizes, and ACH's shell teams never reach the backend.
func TestHandlerMCP_EkGroupsExcludeTeamsOwnerLacks(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", []string{"server-x"}, nil, []string{"team-b", "ach-env-demo", "team-a"})
	bipRow := makeBIPRow("pol-a", "MCPServer", "server-x", true)

	signer := &mockSigner{returnToken: "ACH-TOKEN"}
	deps := mkDeps(t, upstream, signer, precheck.Deps{
		EnvProvider:   newEnvProvider(env),
		TeamsResolver: &mockTeamsResolver{teams: []string{"team-a", "ach-env-demo"}},
	}, newBIPResolver(bipRow))

	kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}
	r := requestWithKC(t, http.MethodGet, "/mcp/server-x/tools", kc, "")
	w := httptest.NewRecorder()
	chiWithName(HandlerMCP(deps))(w, r)

	if rec.Calls() != 1 {
		t.Fatalf("upstream calls = %d; w body=%s", rec.Calls(), w.Body.String())
	}
	if got := signer.lastClaims.Groups; !slices.Equal(got, []string{"team-a"}) {
		t.Errorf("groups = %v; want [team-a]", got)
	}
}

// H-groups-pk: the pk_ path mints the caller∩Environment intersection.
func TestHandlerMCP_PkGroupsClaim(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", []string{"server-x"}, nil, []string{"team-a", "team-x"})
	bipRow := makeBIPRow("pol-a", "MCPServer", "server-x", true)

	signer := &mockSigner{returnToken: "ACH-TOKEN"}
	deps := mkDeps(t, upstream, signer, precheck.Deps{
		EnvProvider: newEnvProvider(env),
		// ach-user-u@e is dropped by the precheck intersection against the
		// Environment's authorizedTeams (team-a/team-x) before
		// filterShellTeams ever sees it — this test exercises the
		// intersection, not the shell filter (see G1 for that). team-q is
		// a membership no Environment here authorizes.
		TeamsResolver: &mockTeamsResolver{teams: []string{"team-a", "ach-user-u@e", "team-q"}},
	}, newBIPResolver(bipRow))

	kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}
	r := requestWithKC(t, http.MethodGet, "/mcp/server-x/tools", kc, "")

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "server-x")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	HandlerMCP(deps)(w, r)

	if rec.Calls() != 1 {
		t.Fatalf("upstream calls = %d; w body=%s", rec.Calls(), w.Body.String())
	}
	got := signer.lastClaims.Groups
	if len(got) != 1 || got[0] != "team-a" {
		t.Errorf("groups = %v; want [team-a] (intersection only)", got)
	}
}

// key_share is on /mcp tokens when the secret is configured, never on /a2a.
func TestHandlers_KeyShareClaimOnMCPOnly(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()

	const server, agent, owner = "mcp-gcp-cli-ro", "agent-y", "user@example.com"
	env := makeEnvRow("demo", []string{server}, []string{agent}, []string{"team"})
	mint := func(secret []byte, path, name string, h func(HandlerDeps) http.HandlerFunc) string {
		t.Helper()
		signer := &mockSigner{}
		deps := mkDeps(t, upstream, signer, precheck.Deps{
			EnvProvider:   newEnvProvider(env),
			TeamsResolver: &mockTeamsResolver{teams: []string{"team"}},
		}, newBIPResolver(makeBIPRow("pol-m", "MCPServer", server, true), makeBIPRow("pol-a", "A2AAgent", agent, true)))
		deps.MCPShareSecret = secret
		r := requestWithKC(t, http.MethodGet, path, middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: owner}, "")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("name", name)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		h(deps)(httptest.NewRecorder(), r)
		if signer.signCalls != 1 {
			t.Fatalf("%s: sign calls = %d; want 1", path, signer.signCalls)
		}
		return signer.lastClaims.KeyShare
	}

	secret := []byte("test-secret-0123456789abcdef0123")
	if got, want := mint(secret, "/mcp/"+server, server, HandlerMCP), "L7cb17nvOPFQFJIyXEF4atVSJTPmoKtjmMtt5cjrNKw"; got != want {
		t.Errorf("/mcp key_share = %q; want %q", got, want)
	}
	if got := mint(secret, "/a2a/"+agent, agent, HandlerA2A); got != "" {
		t.Errorf("/a2a key_share = %q; want none", got)
	}
	if got := mint(nil, "/mcp/"+server, server, HandlerMCP); got != "" {
		t.Errorf("/mcp key_share without a secret = %q; want none", got)
	}
}

// A caller with a raw sk- has no KeyContext; the proxy writes the key
// through and, on /mcp, skips precheck and the per-target JWT mint.
func TestHandlers_RawLiteLLMKeyIsForwardedWithoutIdentity(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	signer := &mockSigner{}
	deps := mkDeps(t, upstream, signer, precheck.Deps{EnvProvider: newEnvProvider(), TeamsResolver: &mockTeamsResolver{}}, newBIPResolver())

	for _, tc := range []struct {
		path string
		h    http.HandlerFunc
	}{
		{"/v1/chat/completions", HandlerV1(deps)},
		{"/mcp/some-server", chiWithName(HandlerMCP(deps))},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{}"))
		req = req.WithContext(middleware.WithRawLiteLLMKey(req.Context(), "sk-raw-123"))
		req.Header.Set("Authorization", "Bearer upstream-cred")
		w := httptest.NewRecorder()
		tc.h(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body)
		}
		if got := rec.LastKey(); !strings.HasSuffix(got, "sk-raw-123") {
			t.Fatalf("%s: upstream x-litellm-api-key = %q", tc.path, got)
		}
	}
	if signer.signCalls != 0 {
		t.Fatalf("no JWT may be minted for a raw key; signCalls=%d", signer.signCalls)
	}
}

// chiWithName wraps a named-route handler with a chi route context whose
// {name} is the second path segment.
func chiWithName(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("name", strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[1])
		h(w, r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx)))
	}
}

// /a2a runs the body-tag strip like /v1 and /gemini: params.tags never
// reaches LiteLLM, and a rejected body is a 400 that is not forwarded.
func TestHandlerA2A_StripsBodyTags(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	env := makeEnvRow("demo", nil, []string{"agent-x"}, []string{"team-a"})
	deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{teams: []string{"team-a"}}}, newBIPResolver())
	kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}
	do := func(body string) *httptest.ResponseRecorder {
		r := requestWithKC(t, http.MethodPost, "/a2a/agent-x", kc, body)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("name", "agent-x")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		HandlerA2A(deps)(w, r)
		return w
	}
	if w := do(`{"method":"message/send","params":{"tags":["user:v"],"metadata":{"tags":["x"]}}}`); w.Code != 200 {
		t.Fatalf("code = %d %s", w.Code, w.Body)
	}
	if got := string(rec.LastBody()); strings.Contains(got, "tags") {
		t.Fatalf("tags reached upstream: %s", got)
	}
	calls := rec.Calls()
	if w := do(`{"params":NaN}`); w.Code != 400 || rec.Calls() != calls {
		t.Fatalf("bad body: code = %d forwarded = %v", w.Code, rec.Calls() != calls)
	}
}

// HandlerA2AMCP — an agent the bound Environment does not grant is 403
// unauthorized_resource, exactly as on /a2a/{name}; nothing is called.
func TestHandlerA2AMCP_PrecheckFail(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()

	env := makeEnvRow("demo", nil, []string{"agent-x"}, nil)
	deps := mkDeps(t, upstream, &mockSigner{}, precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{}}, newBIPResolver())

	kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}
	r := requestWithKC(t, http.MethodPost, "/a2a/agent-MISSING/mcp", kc, `{}`)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "agent-MISSING")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	HandlerA2AMCP(deps, upstream.URL)(w, r)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d; want 403 (body=%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"unauthorized_resource"`) {
		t.Errorf("body = %s; want code unauthorized_resource", w.Body.String())
	}
	if rec.Calls() != 0 {
		t.Errorf("upstream calls = %d; want 0", rec.Calls())
	}
}

// forwardTeams on: "teams" is every team of the caller minus ACH's shell
// teams. Off: no "teams". "groups" is the intersection either way.
func TestHandlerMCP_TeamsClaimFollowsForwardTeams(t *testing.T) {
	for _, on := range []bool{true, false} {
		upstream, rec := upstreamSpy()
		env := makeEnvRow("demo", []string{"server-x"}, nil, []string{"team-a"})
		bipRow := makeBIPRow("pol-a", "MCPServer", "server-x", true)
		bipRow.ForwardTeams = on
		signer := &mockSigner{returnToken: "ACH-TOKEN"}
		deps := mkDeps(t, upstream, signer, precheck.Deps{
			EnvProvider:   newEnvProvider(env),
			TeamsResolver: &mockTeamsResolver{teams: []string{"team-q", "ach-user-u@e", "team-a"}},
		}, newBIPResolver(bipRow))

		kc := middleware.KeyContext{KeyType: keys.PrefixPk, OwnerEmail: "u@e"}
		w := httptest.NewRecorder()
		chiWithName(HandlerMCP(deps))(w, requestWithKC(t, http.MethodGet, "/mcp/server-x/tools", kc, ""))
		upstream.Close()

		if rec.Calls() != 1 {
			t.Fatalf("forwardTeams=%v: upstream calls = %d; body=%s", on, rec.Calls(), w.Body.String())
		}
		var want []string
		if on {
			want = []string{"team-a", "team-q"}
		}
		if got := signer.lastClaims.Teams; !slices.Equal(got, want) {
			t.Errorf("forwardTeams=%v: teams = %v; want %v", on, got, want)
		}
		if got := signer.lastClaims.Groups; !slices.Equal(got, []string{"team-a"}) {
			t.Errorf("forwardTeams=%v: groups = %v; want [team-a]", on, got)
		}
	}
}
