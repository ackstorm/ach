// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestWriteMCPToolKeepsTheWholeSchema(t *testing.T) {
	var out strings.Builder
	err := writeMCPTool(&out, &mcp.Tool{Description: "Edit rows.", InputSchema: json.RawMessage(`{
		"type": "object", "required": ["target"], "$defs": {"Row": {"type": "object"}},
		"properties": {
			"note":   {"anyOf": [{"type": "string", "maxLength": 9}, {"type": "null"}], "default": null,
			           "description": "Free\ntext"},
			"id":     {"type": ["integer", "string"], "maximum": 9007199254740993},
			"any":    true,
			"either": {"anyOf": [{"type": "string"}, {"type": "integer"}]},
			"target": {"$ref": "#/$defs/Row"}
		}}`)})
	const want = `Edit rows.

PARAMETERS
  target -required-
    $ref: #/$defs/Row
  note <string>
    Free
    text
    maxLength: 9
  id <integer|string>
    maximum: 9007199254740993
  any
  either
    anyOf: [{"type":"string"},{"type":"integer"}]

$defs: {"Row":{"type":"object"}}
`
	if err != nil || out.String() != want {
		t.Fatalf("error %v, got:\n%s\nwant:\n%s", err, out.String(), want)
	}
}
