// SPDX-License-Identifier: Apache-2.0

package quota

import "testing"

func TestIsCall(t *testing.T) {
	for _, tc := range []struct {
		kind, body string
		want       bool
	}{
		{"MCPServer", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`, true},
		{"MCPServer", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, false},
		{"MCPServer", `{"jsonrpc":"2.0","method":"initialize"}`, false},
		{"MCPServer", `[{"method":"tools/list"},{"method":"tools/call"}]`, true},
		// Python reads the exact key; a second key in another case must not hide it.
		{"MCPServer", `{"jsonrpc":"2.0","id":1,"method":"tools/call","Method":"x","params":{}}`, true},
		{"MCPServer", `[{"method":"tools/call","Method":"x"}]`, true},
		{"MCPServer", `{"Method":"tools/call"}`, false},
		{"A2AAgent", `{"method":"message/send"}`, true},
		{"A2AAgent", `{"method":"message/stream"}`, true},
		{"A2AAgent", `{"method":"SendMessage"}`, true},
		{"A2AAgent", `{"method":"SendStreamingMessage"}`, true},
		{"A2AAgent", `{"method":"tasks/get"}`, false},
		{"A2AAgent", `{"method":"GetTask"}`, false},
		{"A2AAgent", `{"method":"tools/call"}`, false},
		{"MCPServer", ``, false},
		{"MCPServer", `not json`, false},
	} {
		if got := IsCall(tc.kind, []byte(tc.body)); got != tc.want {
			t.Errorf("IsCall(%s, %s) = %v, want %v", tc.kind, tc.body, got, tc.want)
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
