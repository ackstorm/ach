// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/config"
	"github.com/ackstorm/ach/internal/cli/httpclient"
	"github.com/ackstorm/ach/internal/cli/hydrate"
)

// searchGateway serves two Environments (three to an admin) and counts the MCP sessions.
func searchGateway(t *testing.T) *atomic.Int32 {
	t.Helper()
	dir := envTestEnv(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var sessions atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/environments", func(w http.ResponseWriter, r *http.Request) {
		items := `{"name":"cloud","description":"AWS and costs","context":{"skills":["price-report"],"plugins":["zoho-kit"]},
			"runtime":{"mcpServers":["aws-ec2","billing","gone"],"models":["acme.smart"],"a2aAgents":["ledger"]}},
			{"name":"sales","context":{"skills":["price-report"]},
			"runtime":{"mcpServers":["zoho","billing"],"models":["acme.smart"]}}`
		if r.URL.Query().Get("all") == "true" {
			items += `,{"name":"secret","runtime":{"mcpServers":["price-vault"]}}`
		}
		_, _ = w.Write([]byte(`{"items":[` + items + `]}`))
	})
	mux.HandleFunc("/v1/mcp/server", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"server_name":"billing"},{"server_name":"zoho","description":"Sales records"},
			{"server_name":"aws-ec2"}]`))
	})
	mux.HandleFunc("/v1/agents", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"agent_name":"ledger","agent_card_params":{"description":"Accounts",
			"skills":[{"name":"Forecasts"}]}}]`))
	})
	for server, tools := range map[string]map[string]string{
		"aws-ec2": {
			"instance_price": "", "a_rates": "Instance price", "z_rates": "Instance price", "aws-ec2.reboot": "Restart a node",
		},
		"billing": {"price": "Look up a bill"},
		"zoho":    {"search_contacts": "Search by company"},
	} {
		m := mcp.NewServer(&mcp.Implementation{Name: server, Version: "1"}, nil)
		for name, description := range tools {
			m.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: map[string]string{"type": "object"}},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{}, nil
				})
		}
		handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m },
			&mcp.StreamableHTTPOptions{Stateless: true})
		mux.HandleFunc("/mcp/"+server, func(w http.ResponseWriter, r *http.Request) {
			sessions.Add(1)
			handler.ServeHTTP(w, r)
		})
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	t.Setenv("ACH_INSECURE", "1")
	seedEnvConfig(t, dir, "prod", &config.Profile{URL: ts.URL, OAuth: &config.OAuthCreds{
		ClientID: "oc_test", AccessToken: "a.b.c", RefreshToken: "r1", ExpiresAt: time.Now().Add(time.Hour),
	}})
	return &sessions
}

func TestSearch(t *testing.T) {
	sessions := searchGateway(t)
	names := func(cmd *cobra.Command, args ...string) []string {
		t.Helper()
		out, _, _, err := executeCommand(t, cmd, append(args, "-o", "json")...)
		var hits []searchHit
		if err != nil || json.Unmarshal([]byte(out), &hits) != nil {
			t.Fatalf("search %v: %v, output %s", args, err, out)
		}
		got := []string{}
		for _, h := range hits {
			got = append(got, h.Kind+"/"+h.Name)
		}
		return got
	}
	for query, want := range map[string][]string{
		// One row per thing, tools last, those that match by name first.
		"PRICE": {"skill/price-report", "mcp-tool/aws-ec2.instance_price", "mcp-tool/billing.price",
			"mcp-tool/aws-ec2.a_rates", "mcp-tool/aws-ec2.z_rates"},
		// A word can come from the server, but its own words do not list all its tools.
		"ec2 price":         {"mcp-tool/aws-ec2.instance_price", "mcp-tool/aws-ec2.a_rates", "mcp-tool/aws-ec2.z_rates"},
		"zoho":              {"plugin/zoho-kit", "mcp/zoho"},
		"costs aws":         {"environment/cloud"},
		"forecasts":         {"a2a/ledger"},
		"smart":             {"model/acme.smart"},
		"gone":              {}, // no server behind it: it cannot be called
		"vault":             {}, // another team's
		"price,rates":       {},
		"instance contacts": {},
		"zoho --kind mcp":   {"mcp/zoho"},
		"--kind model,a2a":  {"model/acme.smart", "a2a/ledger"},
		"vault --admin":     {"mcp/price-vault"},
	} {
		if got := names(newSearchCmd(), strings.Fields(query)...); !slices.Equal(got, want) {
			t.Errorf("search %s = %v, want %v", query, got, want)
		}
	}
	for group, tc := range map[string]struct {
		cmd  *cobra.Command
		want []string
	}{
		"mcp":         {newMCPCmd(), []string{"mcp/zoho"}},
		"a2a":         {newA2ACmd(), []string{}},
		"environment": {newEnvCmd(), []string{"plugin/zoho-kit", "mcp/zoho"}},
	} {
		if got := names(tc.cmd, "search", "zoho"); !slices.Equal(got, tc.want) {
			t.Errorf("%s search = %v, want %v", group, got, tc.want)
		}
	}

	before := sessions.Load()
	names(newSearchCmd(), "price", "--kind", "skill,mcp", "--refresh")
	names(newEnvCmd(), "search", "price", "--refresh")
	if sessions.Load() != before {
		t.Error("a search without mcp-tool opened an MCP server")
	}
}

func TestSearchOutput(t *testing.T) {
	searchGateway(t)
	for _, tc := range []struct{ args, stdout, stderr, err string }{
		{"smart", "KIND   NAME        ENVIRONMENT  DESCRIPTION\nmodel  acme.smart  cloud, +1\n", "", ""},
		{"smart -o json", `[{"kind":"model","name":"acme.smart","environments":["cloud","sales"]}]` + "\n", "", ""},
		{"contacts", "KIND      NAME                  ENVIRONMENT  DESCRIPTION\n" +
			"mcp-tool  zoho.search_contacts  sales        Search by company\n", "", ""},
		{"zoho --kind mcp", "KIND  NAME  ENVIRONMENT  DESCRIPTION\nmcp   zoho  sales        Sales records\n",
			"Install one: ach-cli environment hydrate <environment> --only <kind>/<name>\n", ""},
		{"report", "KIND   NAME          ENVIRONMENT  DESCRIPTION\nskill  price-report  cloud, +1\n",
			"Install one: ach-cli environment hydrate <environment> --only <kind>/<name>\n", ""},
		{"nope", "", "No matches.\n", ""},
		{"nope -o json", "[]\n", "", ""},
		{"x --kind tool", "", "", `unknown kind "tool"; use environment, plugin, skill, `},
	} {
		cmd := newSearchCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		out, stderr, _, err := executeCommand(t, cmd, strings.Fields(tc.args)...)
		out = regexp.MustCompile(`(?m) +$`).ReplaceAllString(out, "")
		if out != tc.stdout || stderr != tc.stderr || (err == nil) != (tc.err == "") ||
			(err != nil && !strings.HasPrefix(err.Error(), tc.err)) {
			t.Errorf("search %s: stdout %q, stderr %q, error %v", tc.args, out, stderr, err)
		}
	}
}

func TestHydrateNamesTheItemThatIsNotAnEnvironment(t *testing.T) {
	searchGateway(t)
	prev := hydrateRunFn
	t.Cleanup(func() { hydrateRunFn = prev })
	hydrateRunFn = func(context.Context, hydrate.Opts) (hydrate.Result, error) {
		return hydrate.Result{}, &httpclient.ServerError{Status: 404, Code: "environment_not_found"}
	}
	for name, want := range map[string]string{
		"zoho": "no Environment named \"zoho\"; sales has it as an MCP server\n" +
			"Install it: ach-cli environment hydrate sales --only mcp/zoho",
		"ledger": "no Environment named \"ledger\"; cloud has it as an agent\nCall it: ach-cli a2a call ledger '<message>'",
		"price-report": "no Environment named \"price-report\"; cloud has it as a skill\n" +
			"Install it: ach-cli environment hydrate cloud --only skill/price-report",
		"nope":       "environment_not_found",
		"acme.smart": "environment_not_found",
	} {
		t.Chdir(t.TempDir())
		_, _, _, err := executeCommand(t, newHydrateCmd(), name, "--target", "claude-code", "--no-warnings")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("hydrate %s: %v, want %q", name, err, want)
		}
	}
}
