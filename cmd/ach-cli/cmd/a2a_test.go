// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestA2ASearch(t *testing.T) {
	envTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/platform/hydrate/version":
			fmt.Fprint(w, `{"items":[{"kind":"a2a","name":"accounting"},{"kind":"a2a","name":"unavailable"}]}`)
		case "/v1/agents":
			if r.URL.Query().Get("health_check") != "false" {
				t.Error("catalog must not probe agent health")
			}
			fmt.Fprint(w, `[{"agent_name":"accounting","agent_card_params":{"description":"Ledger",
				"skills":[{"id":"forecasts","name":"Forecasts"}]}},{"agent_name":"other"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("ACH_KEY", testEK)
	t.Setenv("ACH_URL", srv.URL)
	out, _, _, err := executeCommand(t, newA2ACmd(), "search", "LEDGER", "foreCAST", "-o", "json")
	var got []runtimeTarget
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got) != 1 || got[0].Name != "accounting" {
		t.Fatalf("search: %q, %v", out, err)
	}
	out, _, _, err = executeCommand(t, newA2ACmd(), "list")
	if err != nil || !strings.Contains(out, "accounting") ||
		strings.Contains(out, "other") || strings.Contains(out, "unavailable") {
		t.Fatalf("list: %q, %v", out, err)
	}
	if all, _, _, err := executeCommand(t, newA2ACmd(), "search"); err != nil || all != out {
		t.Fatalf("search without words: %q, %v; want the list %q", all, err, out)
	}
}

func TestA2ACallUsesBridge(t *testing.T) {
	envTestEnv(t)
	m := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	type args struct {
		Message   string `json:"message"`
		ContextID string `json:"context_id,omitempty"`
	}
	send := func(ctx context.Context, r *mcp.CallToolRequest, a args) (*mcp.CallToolResult, any, error) {
		for i, message := range []string{"Starting the agent", "Still working", "Still working", ""} {
			if err := r.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: r.Params.GetProgressToken(), Progress: float64(i + 1), Message: message,
			}); err != nil {
				t.Error(err)
			}
		}
		if a.Message != "next step" || a.ContextID != "thread" {
			t.Errorf("arguments = %+v", a)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "response"}}}, nil, nil
	}
	mcp.AddTool(m, &mcp.Tool{Name: "send_message"}, send)
	mux := http.NewServeMux()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m },
		&mcp.StreamableHTTPOptions{Stateless: true})
	mux.Handle("/a2a/accounting/mcp", handler)
	mux.HandleFunc("/platform/hydrate/version", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"items":[{"kind":"a2a","name":"accounting"}]}`)
	})
	mux.HandleFunc("/v1/agents", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"agent_name":"accounting"},{"agent_name":"private"}]`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("ACH_KEY", testEK)
	t.Setenv("ACH_URL", srv.URL)
	out, progress, _, err := executeCommand(t, newA2ACmd(), "call", "accounting", "next step",
		"--context-id", "thread", "-o", "json")
	if err != nil || out != `{"agent":"accounting","isError":false,"output":"response"}`+"\n" {
		t.Fatalf("call: %q, %v", out, err)
	}
	for i, line := range []string{"Waiting for accounting", "Starting the agent", "Still working", ""} {
		got := strings.Split(progress, "\n")
		if len(got) != 4 || !strings.HasSuffix(got[i], line) || (line != "" && !strings.HasPrefix(got[i], "[00:")) {
			t.Fatalf("stderr = %q, want line %d to be %q", progress, i, line)
		}
	}
	_, _, _, err = executeCommand(t, newA2ACmd(), "call", "private", "hello")
	if err == nil || err.Error() != "agent \"private\" not found\nSee 'ach-cli a2a list'." {
		t.Errorf("ungranted agent: %v", err)
	}
}
