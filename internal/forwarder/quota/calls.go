// SPDX-License-Identifier: Apache-2.0

package quota

import "encoding/json"

// counted are the JSON-RPC methods a quota counts, per target kind: an MCP
// tool call, and an A2A message in protocol 0.3 and 1.0 names.
var counted = map[string]map[string]bool{
	"MCPServer": {"tools/call": true},
	"A2AAgent":  {"message/send": true, "message/stream": true, "SendMessage": true, "SendStreamingMessage": true},
}

// Calls returns how many calls the quota counts in body for kind: 1 for a
// JSON-RPC request with a counted method, one per such entry of a batch, 0
// otherwise.
func Calls(kind string, body []byte) int64 {
	if counted[kind][Field(body, "method")] {
		return 1
	}
	var batch []json.RawMessage
	if json.Unmarshal(body, &batch) != nil {
		return 0
	}
	var n int64
	for _, e := range batch {
		if counted[kind][Field(e, "method")] {
			n++
		}
	}
	return n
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
