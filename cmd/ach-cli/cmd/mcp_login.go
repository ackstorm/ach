// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ackstorm/ach/internal/cli/oauthlogin"
	"github.com/ackstorm/ach/internal/cli/synthetic"
)

func newMCPLoginCmd() *cobra.Command {
	var flags credFlags
	var noBrowser, device bool
	cmd := &cobra.Command{
		Use:     "login <server>",
		Aliases: []string{"auth"},
		Args:    cobra.ExactArgs(1),
		Short:   "Approve provider access for an MCP server in your browser",
		Long: `Open the authorization URL and sign in with the account for your active
ACH profile. A local browser returns to the CLI automatically. With --device
it shows a code to confirm in any browser; that is the default on Linux without a
display (an SSH session, a container, a Coder workspace). With --no-browser, open
the authorization URL on your own machine and paste the final loopback
URL into this terminal, even if the browser says it could not connect.
The permission you give is kept for you, so ach-cli and every coding tool
hydrated with your sign-in can use the server. If a tool already has it open
without tools, reconnect the server there.
Use the exact server name shown by ach-cli mcp list for your active credential.`,
		Example: "  ach-cli mcp login mcp-zoho-crm-ro",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := args[0]
			c, err := resolveCred(ctx, flags)
			if err != nil {
				return err
			}
			if synthetic.IsRawKey(c.Bearer) {
				return fmt.Errorf("ask the key owner to run ach-cli mcp login %s with their personal profile", name)
			}
			targets, err := runtimeCatalog(ctx, c, flags.Verbose, "mcp")
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(targets, func(target runtimeTarget) bool { return target.Name == name }) {
				return mcpServerNotFound(name)
			}
			resource := strings.TrimRight(c.BaseURL, "/") + "/mcp/" + url.PathEscape(name)
			client := oauthlogin.Client{BaseURL: c.BaseURL, LoginHint: jwtSub(c.Bearer)}
			if device || (!noBrowser && !oauthlogin.CanOpenBrowser()) {
				_, err = client.DeviceLogin(ctx, c.OAuthClientID, resource, deviceLoginPrompt(cmd.ErrOrStderr()))
			} else {
				prompt := mcpLoginPrompt(noBrowser, cmd.InOrStdin(), cmd.ErrOrStderr())
				_, err = client.LoginForResource(ctx, c.OAuthClientID, resource, prompt)
			}
			if err != nil {
				return err
			}
			tools, err := cachedMCPTools(ctx, c, flags.Verbose, name, true)
			if errors.Is(err, context.DeadlineExceeded) {
				_, err = fmt.Fprintf(cmd.ErrOrStderr(), "warning: signed in to %s, but it did not list its tools in time; "+
					"check later with ach-cli mcp describe %s\n", name, name)
				return err
			}
			if err != nil {
				return fmt.Errorf("check access to %s with the active ACH credential: %w", name, err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"Signed in to %s (%d tools). If a coding tool has it open, reconnect it there.\n", name, len(tools))
			return err
		},
	}
	registerCredFlags(cmd, &flags)
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false,
		"Print the authorization URL and accept the final browser URL in this terminal")
	cmd.Flags().BoolVar(&device, "device", false, "Show a code to approve provider access from any browser")
	cmd.MarkFlagsMutuallyExclusive("device", "no-browser")
	return cmd
}

func mcpLoginPrompt(noBrowser bool, in io.Reader, out io.Writer) func(context.Context, string) (string, error) {
	return func(ctx context.Context, authURL string) (string, error) {
		_, _ = fmt.Fprintf(out, "Open this authorization URL:\n%s\n", authURL)
		if !noBrowser && oauthlogin.Opener(authURL) == nil {
			_, _ = fmt.Fprintln(out, "Waiting for the local browser. If it is on another machine, rerun with --device.")
			return "", nil
		}
		return readMCPCallback(ctx, in, out)
	}
}

func readMCPCallback(ctx context.Context, in io.Reader, out io.Writer) (string, error) {
	const prompt = "Paste the final loopback URL here and press Enter (input hidden): "
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var value string
	var err error
	if file, ok := in.(*os.File); ok && isTerminal(file) && term.IsTerminal(int(file.Fd())) {
		fd := int(file.Fd())
		state, err := term.MakeRaw(fd)
		if err != nil {
			return "", fmt.Errorf("hide callback input: %w", err)
		}
		defer func() { _ = term.Restore(fd, state) }()
		line, readErr := term.NewTerminal(rwPair{Reader: file, Writer: out}, "").ReadPassword(prompt)
		if readErr != nil {
			return "", errors.New("callback input canceled")
		}
		value = line
	} else {
		if file, ok := in.(*os.File); ok {
			deadline, bounded := ctx.Deadline()
			if !bounded || file.SetReadDeadline(deadline) != nil {
				return "", errors.New("use an interactive terminal to paste the final loopback URL")
			}
			defer func() { _ = file.SetReadDeadline(time.Time{}) }()
		}
		_, _ = fmt.Fprint(out, prompt)
		scanner := bufio.NewScanner(in)
		if scanner.Scan() {
			value = scanner.Text()
		}
		err = scanner.Err()
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "", context.DeadlineExceeded
	}
	if err != nil {
		return "", errors.New("could not read the callback URL")
	}
	if value == "" {
		return "", errors.New("no callback URL entered")
	}
	return value, nil
}
