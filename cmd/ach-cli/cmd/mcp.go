// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/ackstorm/ach/internal/cli/render"
)

func init() { rootCmd.AddCommand(newMCPCmd(), newA2ACmd()) }

func newMCPCmd() *cobra.Command {
	c := &cobra.Command{Use: "mcp", Short: "Discover and call MCP tools through ACH", RunE: helpOrUnknownSubcommand}
	c.AddCommand(newMCPListCmd(), newMCPSearchCmd(), newMCPDescribeCmd(), newMCPCallCmd(), newMCPLoginCmd())
	return c
}

type mcpToolSummary struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Required    []string `json:"required,omitempty"`
}

type mcpServerSummary struct {
	Name         string           `json:"name"`
	Description  string           `json:"description,omitempty"`
	Instructions string           `json:"instructions,omitempty"`
	Tools        []mcpToolSummary `json:"tools,omitempty"`
}

type mcpQueryFailure struct {
	Server string `json:"server"`
	Error  string `json:"error"`
	Reason string `json:"reason,omitempty"`
}

type mcpInventory struct {
	Servers   []mcpServerSummary `json:"servers"`
	Tools     []mcpToolSummary   `json:"tools,omitzero"` // nil when the command does not list tools
	Errors    []mcpQueryFailure  `json:"errors,omitempty"`
	attempted int
}

func (v mcpInventory) write(cmd *cobra.Command, o outputFlag) error {
	allFailed := v.attempted > 0 && len(v.Errors) == v.attempted
	out := cmd.OutOrStdout()
	switch {
	case o.v == outputJSON:
		if err := writeJSON(out, v); err != nil {
			return err
		}
	case v.attempted == 0:
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "No MCP servers.")
	case len(v.Servers)+len(v.Tools) == 0 && !allFailed:
		_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "No matches.")
	default:
		if err := writeMCPServers(out, v.Servers); err != nil {
			return err
		}
		if len(v.Servers) > 0 && len(v.Tools) > 0 {
			_, _ = fmt.Fprintln(out)
		}
		if err := writeMCPTools(out, v.Tools); err != nil {
			return err
		}
	}
	var signIn, failures []string
	for _, e := range v.Errors {
		if e.Reason == mcpAuthRequiredStatus {
			signIn = append(signIn, e.Server)
		} else {
			failures = append(failures, e.Server+": "+e.Error)
		}
	}
	if len(signIn) > 0 {
		summary := "sign-in needed: " + strings.Join(signIn, ", ")
		if !allFailed && len(failures) == 0 {
			_, err := fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+summary)
			return err
		}
		failures = append(failures, summary)
	}
	if len(failures) > 0 {
		return fmt.Errorf("partial MCP inventory: %s", strings.Join(failures, "; "))
	}
	return nil
}

func writeMCPServers(out io.Writer, servers []mcpServerSummary) error {
	if len(servers) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	described := slices.ContainsFunc(servers, func(s mcpServerSummary) bool { return s.Description != "" })
	if !described {
		_, _ = fmt.Fprintln(tw, "SERVER")
	} else {
		_, _ = fmt.Fprintln(tw, "SERVER\tDESCRIPTION")
	}
	for _, s := range servers {
		if !described {
			_, _ = fmt.Fprintln(tw, s.Name)
		} else {
			_, _ = fmt.Fprintf(tw, "%s\t%s\n", s.Name, shortDescription(s.Description))
		}
	}
	return tw.Flush()
}

func writeMCPTools(out io.Writer, tools []mcpToolSummary) error {
	if len(tools) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TOOL\tREQUIRED\tDESCRIPTION")
	for _, t := range tools {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", t.Name, strings.Join(t.Required, ", "), t.Description)
	}
	return tw.Flush()
}

// summarizeTools names each tool the way call and describe take it: the dotted
// reference, or "<server> <tool>" when the dotted one resolves to a different
// server or tool.
func summarizeTools(servers []runtimeTarget, server string, tools []*mcp.Tool) []mcpToolSummary {
	wireNames := make(map[string]bool, len(tools))
	for _, tool := range tools {
		wireNames[tool.Name] = true
	}
	summaries := make([]mcpToolSummary, 0, len(tools))
	for _, tool := range tools {
		ref := tool.Name
		if !strings.HasPrefix(ref, server+".") {
			ref = server + "." + ref
		}
		target, suffix, _ := resolveMCPReference(servers, ref, true, true)
		if suffix == "" || target.Name != server || (ref != tool.Name && wireNames[ref]) {
			ref = server + " " + tool.Name
		}
		summaries = append(summaries, mcpToolSummary{
			Name: ref, Description: shortDescription(tool.Description), Required: requiredParams(tool),
		})
	}
	return summaries
}

func requiredParams(tool *mcp.Tool) []string {
	var schema struct{ Required []string }
	if data, err := json.Marshal(tool.InputSchema); err == nil {
		_ = json.Unmarshal(data, &schema)
	}
	return schema.Required
}

func shortDescription(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	text := []rune(strings.Join(strings.Fields(first), " "))
	if len(text) > 80 {
		return string(text[:79]) + "…"
	}
	return string(text)
}

func newMCPListCmd() *cobra.Command {
	var f credFlags
	var o outputFlag
	var expand, refresh bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List accessible MCP servers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runMCPInventory(cmd, f, o, expand, "", refresh)
		},
	}
	cmd.Flags().BoolVar(&expand, "tools", false, "Include tools grouped by server")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "Read every server again instead of the day-old tool cache")
	registerCredFlags(cmd, &f)
	registerOutputFlag(cmd, &o, "table", "json")
	return cmd
}

func newMCPSearchCmd() *cobra.Command {
	var f credFlags
	var o outputFlag
	var refresh bool
	cmd := &cobra.Command{
		Use:   "search <words...>",
		Short: "Find servers and tools by name and description",
		Long:  "Find MCP servers and tools by name and description. Every word must match.",
		Example: `  ach-cli mcp search contacts
  ach-cli mcp search zoho contacts`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMCPInventory(cmd, f, o, true, strings.Join(args, " "), refresh)
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "Read every server again instead of the day-old tool cache")
	registerCredFlags(cmd, &f)
	registerOutputFlag(cmd, &o, "table", "json")
	return cmd
}

func runMCPInventory(cmd *cobra.Command, f credFlags, o outputFlag, expand bool, query string, refresh bool) error {
	c, err := resolveCred(cmd.Context(), f)
	if err != nil {
		return err
	}
	label := "Searching MCP servers"
	if query == "" {
		label = "Listing MCP servers"
	}
	status := startProgress(cmd.ErrOrStderr(), isTerminal(cmd.ErrOrStderr()), label)
	defer status.stop()
	servers, err := runtimeCatalog(cmd.Context(), c, f.Verbose, "mcp")
	if err != nil {
		return err
	}
	inventory := mcpInventory{Servers: []mcpServerSummary{}, attempted: len(servers)}
	for _, s := range servers {
		if query == "" || render.MatchTerms(query, s.Name, s.Description) {
			inventory.Servers = append(inventory.Servers, mcpServerSummary{Name: s.Name, Description: s.Description})
		}
	}
	if !expand {
		status.stop()
		return inventory.write(cmd, o)
	}
	type entry struct {
		tools []*mcp.Tool
		err   error
	}
	entries := make([]entry, len(servers))
	var jobs errgroup.Group
	jobs.SetLimit(6)
	status.total.Store(int64(len(servers)))
	for i, s := range servers {
		jobs.Go(func() error {
			entries[i].tools, entries[i].err = cachedMCPTools(cmd.Context(), c, f.Verbose, s.Name, refresh)
			status.done.Add(1)
			return nil
		})
	}
	_ = jobs.Wait()
	status.stop()
	inventory.Tools = []mcpToolSummary{}
	nameHits := map[string]int{}
	for i, s := range servers {
		for j, summary := range summarizeTools(servers, s.Name, entries[i].tools) {
			if query != "" {
				hits, ok := matchToolTerms(query, s, entries[i].tools[j])
				if !ok {
					continue
				}
				nameHits[summary.Name] = hits
			}
			inventory.Tools = append(inventory.Tools, summary)
		}
		if err := entries[i].err; err != nil {
			failure := mcpQueryFailure{Server: s.Name, Error: err.Error()}
			if errors.Is(err, errMCPAuthRequired) {
				failure.Reason = mcpAuthRequiredStatus
			}
			inventory.Errors = append(inventory.Errors, failure)
		}
	}
	slices.SortStableFunc(inventory.Tools, func(a, b mcpToolSummary) int {
		return cmp.Compare(nameHits[b.Name], nameHits[a.Name])
	})
	return inventory.write(cmd, o)
}

// matchToolTerms reports whether every word is in the tool or its server and at
// least one is in the tool itself, so a server's name does not match all its
// tools. nameHits counts the words in the tool's own name.
func matchToolTerms(query string, server runtimeTarget, tool *mcp.Tool) (nameHits int, ok bool) {
	// A gateway-qualified name repeats the server on every tool.
	name := strings.TrimPrefix(strings.TrimPrefix(tool.Name, server.Name+"."), server.Name+"/")
	if !render.MatchTerms(query, server.Name, server.Description, name, tool.Description) {
		return 0, false
	}
	for _, word := range strings.Fields(query) {
		if render.MatchTerms(word, name) {
			nameHits++
		}
		ok = ok || render.MatchTerms(word, name, tool.Description)
	}
	return nameHits, ok
}

const mcpDiscoveryTimeout = 30 * time.Second

func readMCPTools(ctx context.Context, c cred, verbose bool, name string) ([]*mcp.Tool, error) {
	tools, _, err := readMCPServer(ctx, c, verbose, name)
	return tools, err
}

// readMCPServer also answers the instructions the server sent at initialize.
func readMCPServer(ctx context.Context, c cred, verbose bool, name string) ([]*mcp.Tool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpDiscoveryTimeout)
	defer cancel()
	cs, err := openToolSession(ctx, c, verbose, "mcp", name)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = cs.Close() }()
	tools, err := listRuntimeTools(ctx, cs, name)
	return tools, cs.InitializeResult().Instructions, err
}

func newMCPDescribeCmd() *cobra.Command {
	var f credFlags
	var o outputFlag
	cmd := &cobra.Command{
		Use:   "describe <server> [tool] | <server.tool>",
		Short: "Show a server's instructions and tools, or a tool's parameters",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := resolveCred(cmd.Context(), f)
			if err != nil {
				return err
			}
			status := startProgress(cmd.ErrOrStderr(), isTerminal(cmd.ErrOrStderr()), "Reading "+args[0])
			defer status.stop()
			servers, err := runtimeCatalog(cmd.Context(), c, f.Verbose, "mcp")
			if err != nil {
				return err
			}
			server, toolSuffix, err := resolveMCPReference(servers, args[0], true, len(args) == 1)
			if err != nil {
				return err
			}
			tools, instructions, err := readMCPServer(cmd.Context(), c, f.Verbose, server.Name)
			status.stop()
			if err != nil {
				return err
			}
			if len(args) == 2 || toolSuffix != "" {
				name := args[len(args)-1]
				tool, err := matchMCPTool(tools, name, toolSuffix)
				if err != nil {
					return err
				}
				if tool == nil {
					return mcpToolNotFound(server.Name, cmp.Or(toolSuffix, name))
				}
				if o.v == outputJSON {
					return writeJSON(cmd.OutOrStdout(), tool)
				}
				return writeMCPTool(cmd.OutOrStdout(), tool)
			}
			summary := mcpServerSummary{
				Name: server.Name, Description: server.Description, Instructions: instructions,
				Tools: summarizeTools(servers, server.Name, tools),
			}
			if o.v == outputJSON {
				return writeJSON(cmd.OutOrStdout(), summary)
			}
			for _, text := range []string{summary.Description, summary.Instructions} {
				if text = strings.TrimSpace(text); text != "" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\n\n", text)
				}
			}
			return writeMCPTools(cmd.OutOrStdout(), summary.Tools)
		},
	}
	registerCredFlags(cmd, &f)
	registerOutputFlag(cmd, &o, "table", "json")
	return cmd
}

// A server name may contain dots. The longest visible prefix owns a qualified tool.
func resolveMCPReference(
	servers []runtimeTarget, name string, allowServer, allowTool bool,
) (runtimeTarget, string, error) {
	var best runtimeTarget
	for _, server := range servers {
		if allowServer && server.Name == name {
			return server, "", nil
		}
		prefix := server.Name + "."
		if allowTool && len(server.Name) > len(best.Name) && len(name) > len(prefix) && strings.HasPrefix(name, prefix) {
			best = server
		}
	}
	if best.Name != "" {
		return best, strings.TrimPrefix(name, best.Name+"."), nil
	}
	if allowTool {
		name, _, _ = strings.Cut(name, ".")
	}
	return runtimeTarget{}, "", mcpServerNotFound(name)
}

func mcpServerNotFound(name string) error {
	return fmt.Errorf("MCP server %q not found\nSee 'ach-cli mcp list'.", name)
}

func mcpToolNotFound(server, name string) error {
	return fmt.Errorf("tool %q not found in %s\nSee 'ach-cli mcp describe %s'.", name, server, server)
}

// Gateways may prefix a tool with its server and a dot or slash.
func matchMCPTool(tools []*mcp.Tool, name, toolSuffix string) (*mcp.Tool, error) {
	if toolSuffix != "" {
		for _, tool := range tools {
			if tool.Name == name {
				return tool, nil
			}
		}
		name = toolSuffix
	}
	var match *mcp.Tool
	count := 0
	for _, tool := range tools {
		if name == tool.Name {
			return tool, nil
		}
		if strings.HasSuffix(tool.Name, "."+name) || strings.HasSuffix(tool.Name, "/"+name) {
			match = tool
			count++
		}
	}
	if count > 1 {
		return nil, fmt.Errorf("tool %q is ambiguous; use its full name", name)
	}
	return match, nil
}

var errMCPArguments = errors.New("tool arguments must be a valid JSON object")

func readMCPArguments(cmd *cobra.Command, arg string) (json.RawMessage, error) {
	if arg == "-" {
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, fmt.Errorf("read tool arguments from stdin: %w", err)
		}
		arg = string(data)
	}
	raw := json.RawMessage(strings.TrimSpace(arg))
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return nil, errMCPArguments
	}
	return raw, nil
}

func splitMCPCallArgs(cmd *cobra.Command, args []string) ([]string, json.RawMessage, error) {
	names := args
	arguments := json.RawMessage("{}")
	if len(args) == 3 || (len(args) == 2 && strings.Contains(args[0], ".") &&
		(args[1] == "-" || strings.HasPrefix(strings.TrimSpace(args[1]), "{"))) {
		last := len(args) - 1
		var err error
		arguments, err = readMCPArguments(cmd, args[last])
		if err != nil {
			return nil, nil, err
		}
		names = args[:last]
	}
	if len(names) == 1 && !strings.Contains(names[0], ".") {
		return nil, nil, errors.New("specify a server and tool or a qualified server.tool name")
	}
	return names, arguments, nil
}

func newMCPCallCmd() *cobra.Command {
	var f credFlags
	var o outputFlag
	cmd := &cobra.Command{
		Use:   "call <server> <tool> [json-object|-] | <server.tool> [json-object|-]",
		Short: "Call one MCP tool with an optional JSON object (use - for stdin)",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			names, arguments, err := splitMCPCallArgs(cmd, args)
			if err != nil {
				return err
			}
			c, err := resolveCred(cmd.Context(), f)
			if err != nil {
				return err
			}
			status := startProgress(cmd.ErrOrStderr(), isTerminal(cmd.ErrOrStderr()), "Calling "+strings.Join(names, " "))
			defer status.stop()
			ctx, cancel := context.WithTimeout(cmd.Context(), mcpDiscoveryTimeout)
			defer cancel()
			servers, err := runtimeCatalog(ctx, c, f.Verbose, "mcp")
			if err != nil {
				return err
			}
			server, toolSuffix, err := resolveMCPReference(servers, names[0], len(names) == 2, len(names) == 1)
			if err != nil {
				// A JSON scalar can also be a tool name on a dotted server.
				if len(names) == 2 && len(args) == 2 && strings.Contains(args[0], ".") && json.Valid([]byte(args[1])) {
					return errMCPArguments
				}
				return err
			}
			name := names[len(names)-1]
			cs, err := openToolSession(ctx, c, f.Verbose, "mcp", server.Name)
			if err != nil {
				return err
			}
			defer func() { _ = cs.Close() }()
			tools, err := listRuntimeTools(ctx, cs, server.Name)
			if err != nil {
				return err
			}
			tool, err := matchMCPTool(tools, name, toolSuffix)
			if err != nil {
				return err
			}
			if tool == nil {
				return mcpToolNotFound(server.Name, cmp.Or(toolSuffix, name))
			}
			report := func(message string) { status.note(tool.Name, message) }
			result, err := callRuntimeTool(cmd.Context(), cs, tool.Name, arguments, report)
			status.stop()
			if err != nil {
				return err
			}
			ref := summarizeTools(servers, server.Name, tools)[slices.Index(tools, tool)].Name
			return writeToolResult(cmd, o, result, toolOutput{Tool: ref}, "See 'ach-cli mcp describe "+ref+"'.")
		},
	}
	registerCredFlags(cmd, &f)
	registerOutputFlag(cmd, &o, "table", "json")
	return cmd
}

// toolOutput is the -o json form of a call. Output is what the tool returned:
// its structured content, else its text, nested as JSON when it is JSON.
type toolOutput struct {
	Tool    string `json:"tool,omitempty"`
	Agent   string `json:"agent,omitempty"`
	IsError bool   `json:"isError"`
	Output  any    `json:"output"`
}

// writeToolResult prints what the tool returned. A result the tool marks as an
// error becomes the command's error, followed by see when set.
func writeToolResult(cmd *cobra.Command, o outputFlag, result *runtimeToolResult, v toolOutput, see string) error {
	var raw struct {
		Content           []json.RawMessage
		StructuredContent json.RawMessage
	}
	if err := json.Unmarshal(result.Raw, &raw); err != nil {
		return err
	}
	structured := result.StructuredContent != nil
	parts, allText := make([]string, len(result.Content)), true
	for i, part := range result.Content {
		if text, ok := part.(*mcp.TextContent); ok {
			parts[i] = text.Text
		} else {
			parts[i], allText = string(raw.Content[i]), false
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" && structured {
		text = string(raw.StructuredContent)
	}
	if o.v == outputJSON {
		v.IsError = result.IsError
		switch trimmed := strings.TrimSpace(text); {
		case structured:
			v.Output = raw.StructuredContent
		case !allText:
			v.Output = raw.Content
		case strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "["):
			v.Output = text
			if json.Valid([]byte(trimmed)) {
				v.Output = json.RawMessage(trimmed)
			}
		default:
			v.Output = text
		}
		if err := writeJSON(cmd.OutOrStdout(), v); err != nil {
			return err
		}
	} else if !result.IsError && text != "" {
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), text); err != nil {
			return err
		}
	}
	if !result.IsError {
		return nil
	}
	message := cmp.Or(strings.TrimSpace(text), "the call failed without a message")
	if see != "" {
		message += "\n" + see
	}
	return errors.New(message)
}
