// SPDX-License-Identifier: Apache-2.0

package quota

import "testing"

func TestCalls(t *testing.T) {
	for _, tc := range []struct {
		kind, body string
		want       int64
	}{
		{"MCPServer", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`, 1},
		{"MCPServer", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 0},
		{"MCPServer", `{"jsonrpc":"2.0","method":"initialize"}`, 0},
		{"MCPServer", `[{"method":"tools/list"},{"method":"tools/call"}]`, 1},
		{"MCPServer", `[{"method":"tools/call"},{"method":"tools/call"},{"method":"tools/call"}]`, 3},
		// Python reads the exact key; a second key in another case must not hide it.
		{"MCPServer", `{"jsonrpc":"2.0","id":1,"method":"tools/call","Method":"x","params":{}}`, 1},
		{"MCPServer", `[{"method":"tools/call","Method":"x"}]`, 1},
		{"MCPServer", `{"Method":"tools/call"}`, 0},
		{"A2AAgent", `{"method":"message/send"}`, 1},
		{"A2AAgent", `{"method":"message/stream"}`, 1},
		{"A2AAgent", `{"method":"SendMessage"}`, 1},
		{"A2AAgent", `{"method":"SendStreamingMessage"}`, 1},
		{"A2AAgent", `{"method":"tasks/get"}`, 0},
		{"A2AAgent", `{"method":"GetTask"}`, 0},
		{"A2AAgent", `{"method":"tools/call"}`, 0},
		{"MCPServer", ``, 0},
		{"MCPServer", `not json`, 0},
	} {
		if got := Calls(tc.kind, []byte(tc.body)); got != tc.want {
			t.Errorf("Calls(%s, %s) = %d, want %d", tc.kind, tc.body, got, tc.want)
		}
	}
}

func TestField_ExactKey(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"model":"agent.codex"}`, "agent.codex"},
		{`{"model":"agent.codex","Model":"other"}`, "agent.codex"},
		{`{"Model":"agent.codex"}`, ""},
		{`{"model":1}`, ""},
		{`[]`, ""},
	} {
		if got := Field([]byte(tc.body), "model"); got != tc.want {
			t.Errorf("Field(%s) = %q, want %q", tc.body, got, tc.want)
		}
	}
}
