// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ackstorm/ach/internal/cli/config"
	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/synthetic"
	"github.com/ackstorm/ach/internal/keys"
)

// newTokenCmd prints a valid credential and NOTHING else — it is the
// credential helper the tools run: Claude Code `apiKeyHelper`, Codex
// `[model_providers.*].auth.command`, opencode `.well-known/opencode`.
// An OAuth profile prints its access token, refreshed first when it is near
// expiry (profileBearer: the tools exec this helper on their own timers, so
// two of them inside the refresh window together is the normal case); a key
// profile prints its Key. Every diagnostic goes to stderr.
func newTokenCmd() *cobra.Command {
	var (
		flagProfile string
		flagURL     string
		out         outputFlag
	)
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Print the active profile's token, or its key (credential helper)",
		Long: `Print the credential and nothing else. -o json prints {token, type, expires_at}
(type jwt or ek; expires_at is null for a key). -o headers prints {"x-ach-key": token},
the header map an OpenTelemetry headers helper returns. -o bearer prints
{"Authorization": "Bearer <token>"}, the header map an MCP headers helper returns. -o oauth prints
{access_token, expires_in, token_type}, the OAuth token response other tools'
credential helpers read: expires_in is the seconds left on the token, absent
for a key.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := synthetic.GuardCommand(synthetic.Params{Gate: synthetic.GateSession}); err != nil {
				return err
			}
			path, err := config.Path()
			if err != nil {
				return &exit.CodedError{Code: exit.ConfigFile, Msg: err.Error(), Wrapped: err}
			}
			file, err := config.Load(path)
			if err != nil {
				return &exit.CodedError{Code: exit.ConfigFile, Msg: err.Error(), Wrapped: err}
			}
			if file == nil {
				return &exit.CodedError{Code: exit.General, Msg: "no profile configured; run `ach-cli login`"}
			}
			name, prof, err := config.ResolveActive(file, flagProfile, os.Getenv("ACH_PROFILE"))
			if flagURL != "" {
				name, prof, err = config.ResolveURL(file, flagURL, os.Getenv("ACH_PROFILE"))
			}
			if err != nil {
				return &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("%v; run `ach-cli login`", err), Wrapped: err}
			}
			tok, err := profileBearer(cmd.Context(), path, name, prof, config.InsecureFromEnv())
			if err != nil {
				return err
			}
			if tok == "" {
				return &exit.CodedError{
					Code: exit.General, Msg: fmt.Sprintf("profile %q has no login; run `ach-cli login`", name),
				}
			}
			switch out.v {
			case outputJSON:
				return writeJSON(cmd.OutOrStdout(), newTokenView(tok))
			case outputHeaders:
				return writeJSON(cmd.OutOrStdout(), map[string]string{"x-ach-key": tok})
			case outputBearer:
				return writeJSON(cmd.OutOrStdout(), map[string]string{"Authorization": "Bearer " + tok})
			case outputOAuth:
				v := oauthTokenView{AccessToken: tok, TokenType: "Bearer"}
				if exp, ok := jwtExp(tok); ok {
					left := int64(time.Until(exp).Seconds())
					v.ExpiresIn = &left
				}
				return writeJSON(cmd.OutOrStdout(), v)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), tok)
			return err
		},
	}
	cmd.Flags().StringVar(&flagProfile, "profile", "", "Use this profile instead of the active one")
	cmd.Flags().StringVar(&flagURL, "url", "",
		"Use your sign-in to the ACH at this URL, the active profile's first; never a key")
	cmd.MarkFlagsMutuallyExclusive("profile", "url")
	registerOutputFlag(cmd, &out, "table", outputJSON, outputHeaders, outputBearer, outputOAuth)
	return cmd
}

// outputHeaders is `token -o headers`: the header map Claude Code's
// otelHeadersHelper and Codex's otel.headers_helper read.
const outputHeaders = "headers"

// outputBearer is `token -o bearer`: the header map Claude Code's MCP
// headersHelper and Codex's http_headers_helper read.
const outputBearer = "bearer"

// outputOAuth is `token -o oauth`: the token response of RFC 6749 §5.1, the
// shape a tool that runs a command for its bearer token reads the lifetime from.
const outputOAuth = "oauth"

// oauthTokenView is the `token -o oauth` document. A key has no expires_in.
type oauthTokenView struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   *int64 `json:"expires_in,omitempty"`
	TokenType   string `json:"token_type"`
}

// tokenView is the `token -o json` document.
type tokenView struct {
	Token     string  `json:"token"`
	Type      string  `json:"type"`
	ExpiresAt *string `json:"expires_at"`
}

// newTokenView describes tok. A key carries no expiry the profile records.
func newTokenView(tok string) tokenView {
	v := tokenView{Token: tok, Type: "ek"}
	if !strings.HasPrefix(tok, "ek-") {
		v.Type = "jwt"
	}
	if exp, ok := jwtExp(tok); ok {
		s := exp.UTC().Format(time.RFC3339)
		v.ExpiresAt = &s
	}
	return v
}

// jwtClaims reads a JWT's exp and sub claims without verifying the
// signature: the token is the caller's own, exp only says when to ask again
// and sub only names the account a new sign-in must match.
func jwtClaims(tok string) (exp int64, sub string) {
	if !keys.LooksLikeJWS(tok) {
		return 0, ""
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[1])
	if err != nil {
		return 0, ""
	}
	var c struct {
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	_ = json.Unmarshal(b, &c)
	return c.Exp, c.Sub
}

func jwtExp(tok string) (time.Time, bool) {
	if exp, _ := jwtClaims(tok); exp > 0 {
		return time.Unix(exp, 0), true
	}
	return time.Time{}, false
}

func jwtSub(tok string) string {
	_, sub := jwtClaims(tok)
	return sub
}

func init() { rootCmd.AddCommand(newTokenCmd()) }
