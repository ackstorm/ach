// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/render"
)

const (
	kindPlugin  = "plugin"
	kindSkill   = "skill"
	mcpToolKind = "mcp-tool"
)

// searchKinds is every --kind value, in the order search prints them.
var searchKinds = []string{
	"environment", kindPlugin, kindSkill, "instruction", "prompt", "artifact",
	kindMCP, "model", a2aKind, mcpToolKind,
}

type searchHit struct {
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Environments []string `json:"environments"`
	Description  string   `json:"description,omitempty"`
	nameHits     int
}

func init() { rootCmd.AddCommand(newSearchCmd()) }

func newSearchCmd() *cobra.Command {
	var kinds []string
	c := searchCmd(&kinds)
	c.Short = "Find anything your Environments offer: MCP tools, agents, skills, models…"
	c.Long = `Find what your Environments offer, by name and description. Every word must match.
Without words, list everything.

Kinds: ` + strings.Join(searchKinds, ", ") + `.
Only mcp-tool opens the MCP servers, and caches their tools for five minutes.`
	c.Example = `  ach-cli search zoho
  ach-cli search zoho contacts --kind mcp-tool
  ach-cli search --kind model`
	c.Flags().StringSliceVar(&kinds, "kind", nil, "Only these kinds, separated by commas")
	return c
}

// newSearchShortcut is "<group> search": ach-cli search with the group's kinds.
func newSearchShortcut(kinds ...string) *cobra.Command {
	c := searchCmd(&kinds)
	c.Short = "Shortcut for ach-cli search --kind " + strings.Join(kinds, ",")
	c.Hidden = true
	return c
}

func searchCmd(kinds *[]string) *cobra.Command {
	var f credFlags
	var o outputFlag
	var admin, refresh bool
	c := &cobra.Command{
		Use:  "search [words...]",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, kind := range *kinds {
				if !slices.Contains(searchKinds, kind) {
					return fmt.Errorf("unknown kind %q; use %s", kind, strings.Join(searchKinds, ", "))
				}
			}
			wanted := *kinds
			if len(wanted) == 0 {
				wanted = searchKinds
			}
			return runSearch(cmd, f, o, wanted, strings.Join(args, " "), admin, refresh)
		},
	}
	c.Flags().BoolVar(&admin, "admin", false, "Search every Environment, not only your teams' (admins only)")
	c.Flags().BoolVar(&refresh, "refresh", false, "Read every MCP server again instead of the five-minute tool cache")
	registerCredFlags(c, &f)
	registerOutputFlag(c, &o, "table", "json")
	return c
}

func runSearch(cmd *cobra.Command, f credFlags, o outputFlag, kinds []string, query string, admin, refresh bool) error {
	ctx := cmd.Context()
	c, err := resolveCred(ctx, f)
	if err != nil {
		return err
	}
	status := startProgress(cmd.ErrOrStderr(), redraws(cmd.ErrOrStderr()), "Searching")
	defer status.stop()
	hc := newAPIClient(c.BaseURL, c.Bearer, envHTTPClient, f.Verbose, os.Stderr)
	own, err := catalogItems(ctx, hc, c.Bearer, false)
	if err != nil {
		return err
	}
	items := own
	if admin {
		if items, err = catalogItems(ctx, hc, c.Bearer, true); err != nil {
			return err
		}
	}
	targets := map[string][]runtimeTarget{}
	for kind, needed := range map[string]bool{
		kindMCP: slices.Contains(kinds, kindMCP) || slices.Contains(kinds, mcpToolKind),
		a2aKind: slices.Contains(kinds, a2aKind),
	} {
		if needed {
			if targets[kind], err = runtimeTargets(ctx, hc, own, kind); err != nil {
				return err
			}
		}
	}

	matches := func(fields ...string) bool {
		return strings.TrimSpace(query) == "" || render.MatchTerms(query, fields...)
	}
	hits := []*searchHit{}
	byKey := map[string]*searchHit{}
	environments := map[string][]string{}
	for _, item := range items {
		if item.Kind == kindMCP {
			environments[item.Name] = append(environments[item.Name], item.Environment)
		}
		if !slices.Contains(kinds, item.Kind) {
			continue
		}
		var target runtimeTarget
		if item.Kind == kindMCP || item.Kind == a2aKind {
			i := slices.IndexFunc(targets[item.Kind], func(t runtimeTarget) bool { return t.Name == item.Name })
			if i >= 0 {
				target = targets[item.Kind][i]
			} else if !admin {
				continue // the gateway does not serve it: it cannot be called
			}
			item.Description = target.Description
		}
		if !matches(item.Name, item.Description, strings.Join(target.Skills, " ")) {
			continue
		}
		key := item.Kind + "/" + item.Name
		if byKey[key] == nil {
			byKey[key] = &searchHit{Kind: item.Kind, Name: item.Name, Description: shortDescription(item.Description)}
			hits = append(hits, byKey[key])
		}
		byKey[key].Environments = append(byKey[key].Environments, item.Environment)
	}

	var failures []mcpQueryFailure
	attempted := 0
	if slices.Contains(kinds, mcpToolKind) {
		servers := targets[kindMCP]
		attempted = len(servers)
		tools, failed := listMCPTools(ctx, c, f.Verbose, servers, refresh, status)
		failures = failed
		for i, s := range servers {
			for j, summary := range summarizeTools(servers, s.Name, tools[i]) {
				nameHits, ok := matchToolTerms(query, s, tools[i][j])
				if ok || matches() {
					hits = append(hits, &searchHit{
						Kind: mcpToolKind, Name: summary.Name, Description: summary.Description,
						Environments: environments[s.Name], nameHits: nameHits,
					})
				}
			}
		}
	}
	slices.SortStableFunc(hits, func(a, b *searchHit) int {
		return cmp.Or(
			cmp.Compare(slices.Index(searchKinds, a.Kind), slices.Index(searchKinds, b.Kind)),
			cmp.Compare(b.nameHits, a.nameHits),
			cmp.Compare(a.Name, b.Name),
		)
	})
	status.stop()
	if err := writeSearch(cmd, o, hits); err != nil {
		return err
	}
	return reportMCPFailures(cmd, failures, attempted)
}

// environmentCell is the first Environment that brings an item and how many
// more do.
func environmentCell(names []string) string {
	if len(names) == 0 {
		return ""
	}
	if more := len(names) - 1; more > 0 {
		return fmt.Sprintf("%s, +%d", names[0], more)
	}
	return names[0]
}

func writeSearch(cmd *cobra.Command, o outputFlag, hits []*searchHit) error {
	if o.v == outputJSON {
		return writeJSON(cmd.OutOrStdout(), hits)
	}
	if len(hits) == 0 {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "No matches.")
		return nil
	}
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KIND\tNAME\tENVIRONMENT\tDESCRIPTION")
	installable := false
	for _, h := range hits {
		_, _ = fmt.Fprint(tw, render.Plain(fmt.Sprintf("%s\t%s\t%s\t%s\n",
			h.Kind, h.Name, environmentCell(h.Environments), h.Description)))
		installable = installable || h.Kind == kindPlugin || h.Kind == kindSkill || h.Kind == kindMCP
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if installable {
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(),
			"Install one: ach-cli environment install <environment> --only <kind>/<name>")
	}
	return nil
}
