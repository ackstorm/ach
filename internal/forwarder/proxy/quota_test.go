// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/precheck"
	"github.com/ackstorm/ach/internal/forwarder/quota"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
)

type fakeQuotas struct {
	targets map[string]*db.BackendQuotaRow // "<kind>/<name>"
	models  map[string]*db.BackendQuotaRow
}

func (f fakeQuotas) ForTarget(kind, name string) *db.BackendQuotaRow { return f.targets[kind+"/"+name] }
func (f fakeQuotas) ForModel(m string) *db.BackendQuotaRow           { return f.models[m] }

const (
	toolsCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{}}}`
	toolsList = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
)

var demoKC = middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "demo"}

// quotaDeps wires a handler with the demo Environment (server-x, agent-x),
// the given quotas and a miniredis-backed counter.
func quotaDeps(t *testing.T, upstream *httptest.Server, q QuotaResolver) (HandlerDeps, *miniredis.Miniredis) {
	t.Helper()
	env := makeEnvRow("demo", []string{"server-x"}, []string{"agent-x"}, []string{"team-a"})
	deps := mkDeps(t, upstream, &mockSigner{},
		precheck.Deps{EnvProvider: newEnvProvider(env), TeamsResolver: &mockTeamsResolver{teams: []string{"team-a"}}},
		newBIPResolver())
	mr := miniredis.RunT(t)
	mr.SetTime(time.Now())
	deps.Quotas = q
	deps.QuotaCounter = quota.NewCounter(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	return deps, mr
}

// named builds a /mcp or /a2a request routed to name; kc nil means no ACH identity.
func named(t *testing.T, method, path, name string, kc *middleware.KeyContext, body string) *http.Request {
	t.Helper()
	var r *http.Request
	switch {
	case kc != nil:
		r = requestWithKC(t, method, path, *kc, body)
	case body == "":
		r = httptest.NewRequest(method, path, nil)
	default:
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", name)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func serve(h http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env.Error.Code
}

func daily(scope string, calls int64) []db.QuotaLimit {
	return []db.QuotaLimit{{Scope: scope, Calls: calls, Period: "day"}}
}

func mcpQuota(row db.BackendQuotaRow) fakeQuotas {
	return fakeQuotas{targets: map[string]*db.BackendQuotaRow{"MCPServer/server-x": &row}}
}

func TestQuota_MCPToolsCallLimited(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 2)}))
	logger, logs := capturedLog()
	deps.Deps.Logger = logger
	h := HandlerMCP(deps)

	other := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: "u@e", Environment: "no-such-env"}
	if w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &other, toolsCall)); w.Code != http.StatusForbidden {
		t.Fatalf("precheck-refused call: status %d, want 403", w.Code)
	}
	for i := 1; i <= 2; i++ {
		if w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsCall)); w.Code != http.StatusOK {
			t.Fatalf("call %d: status %d, want 200 (the refused call must not count)", i, w.Code)
		}
	}
	if string(rec.LastBody()) != toolsCall {
		t.Errorf("upstream body = %s, want it byte-identical", rec.LastBody())
	}
	w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsCall))
	if w.Code != http.StatusTooManyRequests || errCode(t, w) != "quota_exceeded" {
		t.Fatalf("third call: status %d code %q, want 429 quota_exceeded", w.Code, errCode(t, w))
	}
	if s, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || s <= 0 {
		t.Errorf("Retry-After = %q, want seconds > 0", w.Header().Get("Retry-After"))
	}
	if want := "the daily perUser call quota (2 calls) of BackendQuota/q is reached"; !strings.Contains(w.Body.String(), want) {
		t.Errorf("body = %s, want %q", w.Body.String(), want)
	}
	if want := `msg="forwarder: quota reached; refusing" quota=q limit="daily perUser" calls=2 owner=u@e`; strings.Count(logs.String(), want) != 1 {
		t.Errorf("logs = %s, want one %q", logs.String(), want)
	}
	if rec.Calls() != 2 {
		t.Errorf("upstream calls = %d, want 2", rec.Calls())
	}
}

func TestQuota_MCPHandshakeNotCounted(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 2)}))
	h := HandlerMCP(deps)

	for i := 0; i < 5; i++ {
		if w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsList)); w.Code != http.StatusOK {
			t.Fatalf("tools/list: status %d", w.Code)
		}
	}
	if w := serve(h, named(t, http.MethodGet, "/mcp/server-x", "server-x", &demoKC, "")); w.Code != http.StatusOK {
		t.Fatalf("GET: status %d", w.Code)
	}
	for i := 1; i <= 2; i++ {
		if w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsCall)); w.Code != http.StatusOK {
			t.Fatalf("tools/call %d: status %d, want 200", i, w.Code)
		}
	}
}

func TestQuota_MCPNonJSONRefused(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 2)}))
	const nan = `{"method":"tools/call","params":{"arguments":{"n":NaN}}}`

	w := serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, nan))
	if w.Code != http.StatusBadRequest || errCode(t, w) != "invalid_request" || rec.Calls() != 0 {
		t.Fatalf("NaN body: status %d code %q upstream %d, want 400 invalid_request and no upstream call", w.Code, errCode(t, w), rec.Calls())
	}
	deps.Quotas = fakeQuotas{}
	if w := serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, nan)); w.Code != http.StatusOK {
		t.Fatalf("NaN body without a quota: status %d, want 200 (forwarded as before)", w.Code)
	}
}

func TestQuota_A2AMessageCountedTaskPollNot(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	row := db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopeTotal, 1)}
	deps, _ := quotaDeps(t, upstream, fakeQuotas{targets: map[string]*db.BackendQuotaRow{"A2AAgent/agent-x": &row}})
	h := HandlerA2A(deps)

	for _, tc := range []struct {
		method string
		want   int
	}{{"message/send", 200}, {"tasks/get", 200}, {"message/stream", 429}} {
		body := `{"jsonrpc":"2.0","id":1,"method":"` + tc.method + `","params":{}}`
		if w := serve(h, named(t, http.MethodPost, "/a2a/agent-x", "agent-x", &demoKC, body)); w.Code != tc.want {
			t.Fatalf("%s: status %d, want %d", tc.method, w.Code, tc.want)
		}
	}
}

func TestQuota_V1ModelSharesCounter(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	row := db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 2)}
	deps, _ := quotaDeps(t, upstream, fakeQuotas{
		targets: map[string]*db.BackendQuotaRow{"A2AAgent/agent-x": &row},
		models:  map[string]*db.BackendQuotaRow{"agent.x": &row},
	})

	if w := serve(HandlerA2A(deps), named(t, http.MethodPost, "/a2a/agent-x", "agent-x", &demoKC,
		`{"jsonrpc":"2.0","id":1,"method":"message/send","params":{}}`)); w.Code != http.StatusOK {
		t.Fatalf("a2a: status %d", w.Code)
	}
	v1 := func(body string) int {
		return serve(HandlerV1(deps), requestWithKC(t, http.MethodPost, "/v1/chat/completions", demoKC, body)).Code
	}
	if got := v1(`{"model":"agent.x","messages":[]}`); got != http.StatusOK {
		t.Fatalf("first /v1: status %d, want 200", got)
	}
	if got := v1(`{"model":"agent.x","messages":[]}`); got != http.StatusTooManyRequests {
		t.Fatalf("second /v1: status %d, want 429 (shares the a2a counter)", got)
	}
	if got := v1(`{"model":"agent.x","Model":"other","messages":[]}`); got != http.StatusTooManyRequests {
		t.Fatalf("second key in another case: status %d, want 429 (exact key)", got)
	}
	if got := v1(`{"model":"other","messages":[]}`); got != http.StatusOK {
		t.Fatalf("other model: status %d, want 200", got)
	}
}

func TestQuota_NoIdentityNotCounted(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopeTotal, 1)}))
	for i := 1; i <= 3; i++ {
		if w := serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", nil, toolsCall)); w.Code != http.StatusOK {
			t.Fatalf("call %d without an ACH identity: status %d, want 200", i, w.Code)
		}
	}
}

func TestQuota_ValkeyDownFailsClosed(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	deps, mr := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 2)}))
	mr.Close()
	w := serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsCall))
	if w.Code != http.StatusServiceUnavailable || errCode(t, w) != "quota_unavailable" || rec.Calls() != 0 {
		t.Fatalf("status %d code %q upstream %d, want 503 quota_unavailable and no upstream call", w.Code, errCode(t, w), rec.Calls())
	}
}

func TestQuota_NilQuotasPassThrough(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, nil)
	if w := serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsCall)); w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
}

func TestQuota_MCPBatchCountsEveryCall(t *testing.T) {
	upstream, rec := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 2)}))
	batch := "[" + toolsCall + "," + toolsCall + "," + toolsCall + "]"
	w := serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, batch))
	if w.Code != http.StatusTooManyRequests || rec.Calls() != 0 {
		t.Fatalf("batch of 3 on a limit of 2: status %d upstream %d, want 429 and no upstream call", w.Code, rec.Calls())
	}
}

func TestQuota_RefusedUpstreamGivesBack(t *testing.T) {
	status := http.StatusForbidden
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}))
	defer upstream.Close()
	row := db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 1)}
	deps, _ := quotaDeps(t, upstream, fakeQuotas{
		targets: map[string]*db.BackendQuotaRow{"MCPServer/server-x": &row},
		models:  map[string]*db.BackendQuotaRow{"agent.x": &row},
	})
	v1 := func() int {
		return serve(HandlerV1(deps), requestWithKC(t, http.MethodPost, "/v1/chat/completions", demoKC, `{"model":"agent.x"}`)).Code
	}
	mcp := func() int {
		return serve(HandlerMCP(deps), named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, toolsCall)).Code
	}
	for i := 0; i < 3; i++ {
		if got := v1(); got != http.StatusForbidden {
			t.Fatalf("/v1 refused by LiteLLM %d: status %d, want 403 (given back, not 429)", i, got)
		}
	}
	status = http.StatusBadGateway
	if got := mcp(); got != http.StatusBadGateway {
		t.Fatalf("/mcp 502: status %d, want 502", got)
	}
	status = http.StatusOK
	if got := mcp(); got != http.StatusOK {
		t.Fatalf("first accepted call: status %d, want 200", got)
	}
	if got := v1(); got != http.StatusTooManyRequests {
		t.Fatalf("after one accepted call: status %d, want 429", got)
	}
}

func TestQuota_TeamPoolByPrimaryTeam(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: []db.QuotaLimit{
		{Scope: db.ScopePerTeam, Team: "growth", Calls: 1, Period: "month"}}}))
	call := func(email, team string) *httptest.ResponseRecorder {
		kc := middleware.KeyContext{KeyType: keys.PrefixEk, OwnerEmail: email, Environment: "demo"}
		r := named(t, http.MethodPost, "/mcp/server-x", "server-x", &kc, toolsCall)
		return serve(HandlerMCP(deps), r.WithContext(withPrimaryTeam(r.Context(), team)))
	}
	if w := call("a@e", "growth"); w.Code != http.StatusOK {
		t.Fatalf("a in growth: status %d, want 200", w.Code)
	}
	w := call("b@e", "growth")
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "monthly perTeam growth") {
		t.Fatalf("b in growth: status %d body %s, want 429 naming the monthly growth pool", w.Code, w.Body)
	}
	if w := call("c@e", "run"); w.Code != http.StatusOK {
		t.Fatalf("c in run (no pool): status %d, want 200", w.Code)
	}
}
