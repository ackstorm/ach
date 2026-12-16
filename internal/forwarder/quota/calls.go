// SPDX-License-Identifier: Apache-2.0

package quota

import "encoding/json"

// counted are the JSON-RPC methods a quota counts, per target kind: an MCP
// tool call, and an A2A message in protocol 0.3 and 1.0 names.
var counted = map[string]map[string]bool{
	"MCPServer": {"tools/call": true},
	"A2AAgent":  {"message/send": true, "message/stream": true, "SendMessage": true, "SendStreamingMessage": true},
}

// IsCall reports whether body is a JSON-RPC request, or a batch holding one,
// whose method the quota counts for kind. A batch counts once.
func IsCall(kind string, body []byte) bool {
	if counted[kind][Field(body, "method")] {
		return true
	}
	var batch []json.RawMessage
	if json.Unmarshal(body, &batch) != nil {
		return false
	}
	for _, e := range batch {
		if counted[kind][Field(e, "method")] {
			return true
		}
	}
	return false
}

// Field returns the string under exactly key in a JSON object, "" otherwise.
// A map, not a struct: Go matches struct fields case-insensitively and keeps
// the last match, while LiteLLM (Python) reads the exact key.
func Field(body []byte, key string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	var v string
	if json.Unmarshal(m[key], &v) != nil {
		return ""
	}
	return v
}
