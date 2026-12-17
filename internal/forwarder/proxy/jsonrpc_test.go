// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/db"
)

func TestJSONRPCRefusals_RefusedCallIsJSONRPCError(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, mcpQuota(db.BackendQuotaRow{Name: "q", Limits: daily(db.ScopePerUser, 1)}))
	h := JSONRPCRefusals(HandlerMCP(deps)).ServeHTTP
	call := strings.Replace(toolsCall, `"id":1`, `"id":"call-7"`, 1)

	if w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, call)); w.Code != http.StatusOK {
		t.Fatalf("first call: status %d, want 200", w.Code)
	}
	w := serve(h, named(t, http.MethodPost, "/mcp/server-x", "server-x", &demoKC, call))
	var resp struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Code      string `json:"code"`
				RequestID string `json:"request_id"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v", w.Body, err)
	}
	if w.Code != http.StatusTooManyRequests || resp.JSONRPC != "2.0" || string(resp.ID) != `"call-7"` ||
		resp.Error.Code != -32000 || resp.Error.Data.Code != "quota_exceeded" ||
		!strings.Contains(resp.Error.Message, "call quota of BackendQuota/q is reached") {
		t.Fatalf("status %d body %s; want 429 and a JSON-RPC error for id call-7", w.Code, w.Body)
	}
}

func TestJSONRPCRefusals_GetKeepsTheEnvelope(t *testing.T) {
	upstream, _ := upstreamSpy()
	defer upstream.Close()
	deps, _ := quotaDeps(t, upstream, fakeQuotas{})
	h := JSONRPCRefusals(HandlerMCP(deps)).ServeHTTP
	w := serve(h, named(t, http.MethodGet, "/mcp/not-granted", "not-granted", &demoKC, ""))
	if w.Code != http.StatusForbidden || errCode(t, w) != "unauthorized_resource" {
		t.Fatalf("status %d body %s; want 403 with the ACH envelope", w.Code, w.Body)
	}
}
