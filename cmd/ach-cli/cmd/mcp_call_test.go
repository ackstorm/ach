// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPCallOutput(t *testing.T) {
	credTestEnv(t)
	var calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "desk", Version: "1"}, nil)
	add := func(name string, result *mcp.CallToolResult) {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				calls.Add(1)
				return result, nil
			})
	}
	text := func(s string) []mcp.Content { return []mcp.Content{&mcp.TextContent{Text: s}} }
	add("refused", &mcp.CallToolResult{Content: text("Access forbidden"), IsError: true})
	add("refused_data", &mcp.CallToolResult{
		Content: text("NOT_FOUND: gone"), StructuredContent: map[string]any{"code": "NOT_FOUND"}, IsError: true,
	})
	add("publish", &mcp.CallToolResult{
		Content: text("Published <b>"), StructuredContent: map[string]any{"id": int64(9007199254740993)},
	})
	add("data_only", &mcp.CallToolResult{Content: []mcp.Content{}, StructuredContent: map[string]any{"id": 1}})
	add("json_text", &mcp.CallToolResult{Content: text(`{ "id": 9007199254740993 }`)})
	add("plain", &mcp.CallToolResult{Content: text("007 <ok>")})
	add("image", &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{Data: []byte("x"), MIMEType: "image/png"}}})
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/hydrate/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"environment":"support","items":[{"kind":"mcp","name":"desk"}]}`))
	})
	mux.HandleFunc("/v1/mcp/server", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"server_name":"desk"}]`))
	})
	mux.Handle("/mcp/desk", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true}))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	t.Setenv("ACH_URL", ts.URL)
	t.Setenv("ACH_KEY", testEK)

	const image = `{"type":"image","mimeType":"image/png","data":"eA=="}`
	const see = "\nSee 'ach-cli mcp describe desk"
	for _, tc := range []struct {
		args, text, json, err string
		calls                 int32
	}{
		{"desk.plain", "007 <ok>\n", `{"tool":"desk.plain","isError":false,"output":"007 <ok>"}`, "", 1},
		{"desk json_text", "{ \"id\": 9007199254740993 }\n",
			`{"tool":"desk.json_text","isError":false,"output":{"id":9007199254740993}}`, "", 1},
		{"desk.publish", "Published <b>\n",
			`{"tool":"desk.publish","isError":false,"output":{"id":9007199254740993}}`, "", 1},
		{"desk.data_only", "{\"id\":1}\n", `{"tool":"desk.data_only","isError":false,"output":{"id":1}}`, "", 1},
		{"desk.image", image + "\n", `{"tool":"desk.image","isError":false,"output":[` + image + `]}`, "", 1},
		{"desk.refused", "", `{"tool":"desk.refused","isError":true,"output":"Access forbidden"}`,
			"Access forbidden" + see + ".refused'.", 1},
		{"desk.refused_data", "", `{"tool":"desk.refused_data","isError":true,"output":{"code":"NOT_FOUND"}}`,
			"NOT_FOUND: gone" + see + ".refused_data'.", 1},
		{"desk.tickets_list", "", "", `tool "tickets_list" not found in desk` + see + "'.", 0},
		{"desk tickets_list", "", "", `tool "tickets_list" not found in desk` + see + "'.", 0},
		{"nope.tickets_list", "", "", "MCP server \"nope\" not found\nSee 'ach-cli mcp list'.", 0},
	} {
		for _, format := range []string{"table", outputJSON} {
			t.Run(tc.args+" "+format, func(t *testing.T) {
				calls.Store(0)
				cmd := newMCPCmd()
				cmd.SilenceUsage = true
				args := append([]string{"call", "-o", format}, strings.Fields(tc.args)...)
				out, _, _, err := executeCommand(t, cmd, args...)
				want := tc.text
				if format == outputJSON && tc.json != "" {
					want = tc.json + "\n"
				}
				message := ""
				if err != nil {
					message = err.Error()
				}
				if out != want || message != tc.err || calls.Load() != tc.calls {
					t.Fatalf("calls %d\nstdout %q\n  want %q\n error %q\n  want %q", calls.Load(), out, want, message, tc.err)
				}
			})
		}
	}
}
