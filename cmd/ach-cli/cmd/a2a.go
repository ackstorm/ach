// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

func newA2ACmd() *cobra.Command {
	parent := &cobra.Command{
		Use:        a2aKind,
		Short:      "Discover agents and send them messages",
		SuggestFor: []string{"agent", "agents"},
		RunE:       helpOrUnknownSubcommand,
	}
	parent.AddCommand(newA2AListCmd(), newSearchShortcut(a2aKind), newA2ACallCmd())
	return parent
}

func newA2AListCmd() *cobra.Command {
	var f credFlags
	var out outputFlag
	c := &cobra.Command{
		Use: "list", Short: "List agents visible to the active credential", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cr, err := resolveCred(cmd.Context(), f)
			if err != nil {
				return err
			}
			targets, err := runtimeCatalog(cmd.Context(), cr, f.Verbose, a2aKind)
			if err != nil {
				return err
			}
			if out.v == outputJSON {
				return writeJSON(cmd.OutOrStdout(), targets)
			}
			if len(targets) == 0 {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "No agents.")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tDESCRIPTION\tSKILLS")
			for _, t := range targets {
				description := strings.Join(strings.Fields(t.Description), " ")
				skills := strings.Join(strings.Fields(strings.Join(t.Skills, ", ")), " ")
				_, _ = fmt.Fprint(w, plain(fmt.Sprintf("%s\t%s\t%s\n", t.Name, description, skills)))
			}
			return w.Flush()
		},
	}
	registerCredFlags(c, &f)
	registerOutputFlag(c, &out, "table", "json")
	return c
}

func newA2ACallCmd() *cobra.Command {
	var f credFlags
	var out outputFlag
	var contextID string
	c := &cobra.Command{
		Use: "call <agent> <message>", Short: "Send a message to an agent",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(args[1]) == "" {
				return errors.New("message cannot be empty")
			}
			cr, err := resolveCred(cmd.Context(), f)
			if err != nil {
				return err
			}
			waiting := "Waiting for " + args[0]
			tty := redraws(cmd.ErrOrStderr())
			status := startProgress(cmd.ErrOrStderr(), tty, waiting)
			defer status.stop()
			agents, err := runtimeCatalog(cmd.Context(), cr, f.Verbose, a2aKind)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(agents, func(a runtimeTarget) bool { return a.Name == args[0] }) {
				return fmt.Errorf("agent %q not found\nSee 'ach-cli a2a list'.", args[0])
			}
			cs, err := openToolSession(cmd.Context(), cr, f.Verbose, a2aKind, args[0])
			if err != nil {
				return err
			}
			defer func() { _ = cs.Close() }()
			in := map[string]string{"message": args[1]}
			if contextID != "" {
				in["context_id"] = contextID
			}
			raw, err := json.Marshal(in)
			if err != nil {
				return err
			}
			if !tty {
				status.note(args[0], waiting)
			}
			report := func(message string) { status.note(args[0], message) }
			result, err := callRuntimeTool(cmd.Context(), cs, "send_message", raw, report)
			status.stop()
			if err != nil {
				return err
			}
			return writeToolResult(cmd, out, result, toolOutput{Agent: args[0]}, "")
		},
	}
	c.Flags().StringVar(&contextID, "context-id", "", "Continue the conversation with this context ID")
	registerCredFlags(c, &f)
	registerOutputFlag(c, &out, "table", "json")
	return c
}
