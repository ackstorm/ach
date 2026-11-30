// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/httpclient"
)

// subscriptionHTTPClient is the test seam for the subscription HTTP transport.
var subscriptionHTTPClient = &http.Client{Timeout: 30 * time.Second}

// chatgptAuth is the test seam for OpenAI's auth server.
var chatgptAuth = chatgpt.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}

const subscriptionPath = "/platform/subscriptions/chatgpt"

// subscriptionStatus mirrors the platform-api answer.
type subscriptionStatus struct {
	Provider        string     `json:"provider"`
	Connected       bool       `json:"connected"`
	Plan            string     `json:"plan,omitempty"`
	ChatGPTEmail    string     `json:"chatgpt_email,omitempty"`
	AccessExpiresAt *time.Time `json:"access_expires_at,omitempty"`
	LastRefreshAt   *time.Time `json:"last_refresh_at,omitempty"`
}

func newSubscriptionCmd() *cobra.Command {
	parent := &cobra.Command{
		Use:   "subscription",
		Short: "Connect your own ChatGPT subscription",
		Long: `Connect your own ChatGPT subscription (Plus, Pro, Business…) to ACH. A model
whose provider is chatgpt then runs on your subscription whenever you call it,
with your login, an ACH token or any environment key you own. Only chatgpt is
supported.`,
		RunE: helpOrUnknownSubcommand,
	}
	parent.AddCommand(newSubscriptionLoginCmd(), newSubscriptionStatusCmd(), newSubscriptionLogoutCmd())
	return parent
}

// subscriptionCmd builds `subscription <verb> chatgpt`.
func subscriptionCmd(use, short string, run func(cmd *cobra.Command, hc *httpclient.Client) error) *cobra.Command {
	f := &credFlags{}
	cmd := &cobra.Command{
		Use:       use + " chatgpt",
		Short:     short,
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"chatgpt"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := resolveCred(cmd.Context(), *f)
			if err != nil {
				return err
			}
			return run(cmd, newAPIClient(c.BaseURL, c.Bearer, subscriptionHTTPClient, f.Verbose, cmd.ErrOrStderr()))
		},
	}
	registerCredFlags(cmd, f)
	return cmd
}

func newSubscriptionLoginCmd() *cobra.Command {
	cmd := subscriptionCmd("login", "Sign in to ChatGPT and store the login in ACH",
		func(cmd *cobra.Command, hc *httpclient.Client) error {
			dc, err := chatgptAuth.RequestDeviceCode(cmd.Context())
			if err != nil {
				return &exit.CodedError{Code: exit.General, Msg: err.Error(), Wrapped: err}
			}
			deviceLoginPrompt(cmd.ErrOrStderr())(dc.UserCode, dc.VerificationURL, false)
			toks, err := chatgptAuth.CompleteDeviceLogin(cmd.Context(), dc)
			if err != nil {
				return &exit.CodedError{Code: exit.General, Msg: err.Error(), Wrapped: err}
			}
			var st subscriptionStatus
			if err := hc.Do(cmd.Context(), http.MethodPut, subscriptionPath, toks, &st); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Connected your ChatGPT subscription (%s)\n", describeSubscription(st))
			return nil
		})
	cmd.Long = `Sign in to ChatGPT with a one-time code and store the login in ACH. ACH
renews it; run login again when ACH answers chatgpt_login_required. The
ChatGPT account does not have to use the same email as your ACH login.
Logging in again replaces the stored login.`
	cmd.Example = `  ach-cli subscription login chatgpt`
	return cmd
}

func newSubscriptionStatusCmd() *cobra.Command {
	var out outputFlag
	cmd := subscriptionCmd("status", "Show whether a ChatGPT login is stored",
		func(cmd *cobra.Command, hc *httpclient.Client) error {
			var st subscriptionStatus
			if err := hc.Do(cmd.Context(), http.MethodGet, subscriptionPath, nil, &st); err != nil {
				return err
			}
			if out.v == "json" {
				return writeJSON(cmd.OutOrStdout(), st)
			}
			printSubscription(cmd.OutOrStdout(), st)
			return nil
		})
	registerOutputFlag(cmd, &out, "table", "json")
	return cmd
}

func newSubscriptionLogoutCmd() *cobra.Command {
	return subscriptionCmd("logout", "Remove the ChatGPT login stored in ACH",
		func(cmd *cobra.Command, hc *httpclient.Client) error {
			if err := hc.Do(cmd.Context(), http.MethodDelete, subscriptionPath, nil, nil); err != nil {
				return err
			}
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Removed the ChatGPT login from ACH. The session stays open at OpenAI "+
				"until you sign it out in your ChatGPT account settings.")
			return nil
		})
}

func describeSubscription(st subscriptionStatus) string {
	d := "plan " + st.Plan
	if st.ChatGPTEmail != "" {
		d += ", " + st.ChatGPTEmail
	}
	return d
}

func printSubscription(w io.Writer, st subscriptionStatus) {
	if !st.Connected {
		_, _ = fmt.Fprintln(w, "ChatGPT  not connected (run `ach-cli subscription login chatgpt`)")
		return
	}
	_, _ = fmt.Fprintf(w, "ChatGPT  connected (%s)\n", describeSubscription(st))
	if st.LastRefreshAt != nil {
		_, _ = fmt.Fprintf(w, "Renewed  %s\n", st.LastRefreshAt.Local().Format(time.RFC3339))
	}
}

func init() { rootCmd.AddCommand(newSubscriptionCmd()) }
