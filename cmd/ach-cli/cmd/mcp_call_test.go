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
	add := func(name, text string, structured any, isError bool) {
		tool := &mcp.Tool{Name: name, Description: "About " + name, InputSchema: map[string]any{
			"type": "object", "required": []string{"limit"},
			"properties": map[string]any{"limit": map[string]any{"type": "integer", "maximum": int64(9007199254740993)}},
		}}
		server.AddTool(tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: text}}, StructuredContent: structured, IsError: isError,
			}, nil
		})
	}
	add("desk_get_tickets", "Access forbidden", nil, true)
	add("publish", "Published", map[string]any{"id": int64(9007199254740993)}, false)
	add("same_json", `{ "id": 1 }`, map[string]any{"id": 1}, false)
	add("wrapped_text", "hello", map[string]any{"result": "hello"}, false)
	add("wrapped_list", `[1, 2]`, map[string]any{"result": []int{1, 2}}, false)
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

	for _, tc := range []struct {
		name, args, stdout string
		errs               []string
		calls              int32
	}{
		{"failure prints the exact schema", "desk.desk_get_tickets", "Access forbidden\n",
			[]string{"desk.desk_get_tickets failed. Its input schema:\n{", `"maximum":9007199254740993`}, 1},
		{"unknown tool lists the closest", "desk.tickets_list", "",
			[]string{`desk has no tool "tickets_list". Closest:`, "\n  desk.desk_get_tickets  About desk_get_tickets",
				"\nAll tools: ach-cli mcp describe desk"}, 0},
		{"unknown tool as two arguments", "desk tickets_list", "", []string{"desk.desk_get_tickets"}, 0},
		{"unknown tool without a near name", "desk.zzz", "",
			[]string{"desk has no tool \"zzz\".\nAll tools: ach-cli mcp describe desk"}, 0},
		{"structured content the text lacks", "desk.publish",
			"Published\nStructured result:\n{\"id\":9007199254740993}\n", nil, 1},
		{"structured content equal to the text", "desk.same_json", "{ \"id\": 1 }\n", nil, 1},
		{"wrapped text", "desk.wrapped_text", "hello\n", nil, 1},
		{"wrapped list", "desk.wrapped_list", "[1, 2]\n", nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			cmd := newMCPCmd()
			cmd.SilenceUsage = true
			out, _, _, err := executeCommand(t, cmd, append([]string{"call"}, strings.Fields(tc.args)...)...)
			if out != tc.stdout || calls.Load() != tc.calls || (err == nil) != (tc.errs == nil) {
				t.Fatalf("stdout %q, calls %d, error %v", out, calls.Load(), err)
			}
			for _, want := range tc.errs {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("missing %q in %q", want, err)
				}
			}
		})
	}
}
