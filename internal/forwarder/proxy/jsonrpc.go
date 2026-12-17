// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
)

// JSONRPCRefusals runs after Authn on /mcp and /a2a. A POST there is a
// JSON-RPC call, so ACH's own refusal of it is a JSON-RPC error carrying the
// call's id, with the HTTP status kept: A2A and MCP SDK clients read a
// non-2xx body only in that shape. The body is buffered for the id, as /a2a's
// tag scan does.
func JSONRPCRefusals(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		jw := &jsonrpcWriter{ResponseWriter: w}
		body, err := requestBody(r)
		if err != nil {
			family, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
			refuseBody(jw, r, err, "/"+family)
			return
		}
		var call struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(body, &call) == nil {
			jw.id = call.ID
		}
		next.ServeHTTP(jw, r)
	})
}

// jsonrpcWriter shapes render.Error's body as a JSON-RPC error response.
type jsonrpcWriter struct {
	http.ResponseWriter
	id json.RawMessage // nil, written as null, when the call has none
}

func (j *jsonrpcWriter) Unwrap() http.ResponseWriter { return j.ResponseWriter }

func (j *jsonrpcWriter) ErrorBody(code, message, requestID string) any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      j.id,
		"error": map[string]any{
			"code":    -32000,
			"message": message,
			"data":    map[string]string{"code": code, "request_id": requestID},
		},
	}
}
