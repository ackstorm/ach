// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ackstorm/ach/internal/cli/exit"
)

func TestMCPDescribeGolden(t *testing.T) {
	const paramsLine = "Parameters of orders_search: status (string, required, one of open, paid), " +
		"customer (object, required), limit (integer, 1-200, default 50), note (string)."
	credTestEnv(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/hydrate/version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"environment":"sales","items":[{"kind":"mcp","name":"shop"}]}`))
	})
	mux.HandleFunc("/v1/mcp/server", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"server_name":"shop"}]`))
	})
	server := mcp.NewServer(&mcp.Implementation{Name: "shop", Version: "1"},
		&mcp.ServerOptions{Instructions: "Shop orders.\nFind an order with orders_search."})
	search := &mcp.Tool{
		Name:        "shop.orders_search",
		Description: "Find orders.\nDates are ISO 8601.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"status", "customer"},
			"properties": map[string]any{
				"status": map[string]any{"type": "string", "enum": []string{"open", "paid"}},
				"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 50},
				"note":   map[string]any{"type": "string", "description": "Free text"},
				"customer": map[string]any{
					"type": "object", "required": []string{"email"},
					"properties": map[string]any{"email": map[string]any{"type": "string"}},
				},
			},
		},
	}
	server.AddTool(search, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		text := "1 validation error for call[orders_search]\nstatus\n  Missing required argument\n" + paramsLine
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: true}, nil
	})
	server.AddTool(&mcp.Tool{Name: "shop.ping", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil
		})
	mux.Handle("/mcp/shop", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true}))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	t.Setenv("ACH_URL", ts.URL)
	t.Setenv("ACH_KEY", testEK)

	for _, tc := range []struct {
		args []string
		want string
		fail bool
	}{
		{[]string{"describe", "shop"}, `Shop orders.
Find an order with orders_search.

SERVER  TOOL                REQUIRED          DESCRIPTION
shop    shop.orders_search  status, customer  Find orders.
shop    shop.ping
`, false},
		{[]string{"describe", "shop", "-o", "json"}, `{
  "name": "shop",
  "instructions": "Shop orders.\nFind an order with orders_search.",
  "tools": [
    {
      "name": "shop.orders_search",
      "description": "Find orders.",
      "required": [
        "status",
        "customer"
      ]
    },
    {
      "name": "shop.ping"
    }
  ]
}
`, false},
		{[]string{"search", "orders"}, `SERVER  TOOL                REQUIRED          DESCRIPTION
shop
shop    shop.orders_search  status, customer  Find orders.
`, false},
		{[]string{"describe", "shop", "orders_search"}, `shop  shop.orders_search
Find orders.
Dates are ISO 8601.

Input schema
{
  "properties": {
    "customer": {
      "properties": {
        "email": {
          "type": "string"
        }
      },
      "required": [
        "email"
      ],
      "type": "object"
    },
    "limit": {
      "default": 50,
      "maximum": 200,
      "minimum": 1,
      "type": "integer"
    },
    "note": {
      "description": "Free text",
      "type": "string"
    },
    "status": {
      "enum": [
        "open",
        "paid"
      ],
      "type": "string"
    }
  },
  "required": [
    "status",
    "customer"
  ],
  "type": "object"
}
`, false},
		{[]string{"call", "shop", "orders_search", `{"customer":{}}`}, `1 validation error for call[orders_search]
status
  Missing required argument
` + paramsLine + "\n", true},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			parent := newMCPCmd()
			parent.SilenceUsage = true
			out, _, code, err := executeCommand(t, parent, tc.args...)
			if (code != exit.OK) != tc.fail {
				t.Fatalf("exit %d, error %v", code, err)
			}
			// tabwriter pads an empty last cell with spaces.
			out = regexp.MustCompile(`(?m) +$`).ReplaceAllString(out, "")
			if out != tc.want {
				t.Fatalf("output mismatch\n got:\n%s\nwant:\n%s", out, tc.want)
			}
		})
	}
	// The cached inventory keeps the required parameters.
	out, _, _, err := executeCommand(t, newMCPCmd(), "list", "--tools")
	if err != nil || !strings.Contains(out, "shop.orders_search  status, customer") {
		t.Fatalf("cached list: %v\n%s", err, out)
	}
}
