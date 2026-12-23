// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/ackstorm/ach/internal/cli/manifest"
	"github.com/ackstorm/ach/internal/cli/state"
)

// MergeKind is the typed-int enum classifying how an adapter-written
// file is merged with any pre-existing on-disk content per CLI spec
// §7.1 + ADAPT-05.
//
// The zero value is intentionally invalid (MergeKind = 0 is not a
// constant below) so a forgotten Merge field on a FileWrite trips a
// downstream gate rather than silently defaulting to "deep".
type MergeKind int

const (
	// MergeDeep performs deep-merge of JSON/TOML object trees: existing
	// keys preserved unless the adapter contributes a key of the same
	// path. Used for .claude/.mcp.json and .codex/config.toml.
	MergeDeep MergeKind = iota + 1

	// MergeReplace replaces the entire file unconditionally. Used for
	// files the adapter exclusively owns (no caller-side content
	// expected).
	MergeReplace
)

// Confidence is the typed-int enum the autodetection layer (plan
// 07-W3-05) uses to rank candidate adapters when multiple Detect()
// calls return non-zero matches.
type Confidence int

const (
	// ConfidenceLow indicates a weak signal — e.g. only a global-mode
	// hint like $HOME/.<platform>/ exists with no local cwd artifacts.
	ConfidenceLow Confidence = iota + 1

	// ConfidenceMedium indicates two signals present — e.g. local
	// .<platform>/ dir plus one well-known file.
	ConfidenceMedium

	// ConfidenceHigh indicates three or more signals — strong autodetect.
	ConfidenceHigh
)

// Match is the value Adapter.Detect returns for a given root. The
// cobra autodetection layer (plan 07-W3-05) uses this to enforce the
// ADAPT-02 zero/one/multi-match outcomes per spec §7.5.
type Match struct {
	// ID is the canonical adapter ID (matches Adapter.ID()). Empty when
	// the adapter saw no signals.
	ID string

	// Confidence ranks the strength of the signal set.
	Confidence Confidence

	// Reasons is human-readable evidence (e.g. "found .claude/",
	// "found .claude/.mcp.json"); surfaced verbatim to stderr on
	// multi-match exit so the user can disambiguate.
	Reasons []string
}

// Signal is one filesystem probe an adapter's Detect runs: Path is the
// full path to stat, Reason the human-readable evidence on a hit.
type Signal struct {
	Path   string
	Reason string
}

// DetectFromSignals stats each signal and ranks the hits: 0 → empty Match
// (no-match), 1 → Low, 2 → Medium, ≥3 → High.
func DetectFromSignals(id string, signals []Signal) Match {
	reasons := make([]string, 0, len(signals))
	for _, s := range signals {
		if _, err := os.Stat(s.Path); err == nil {
			reasons = append(reasons, s.Reason)
		}
	}
	switch n := len(reasons); {
	case n == 0:
		return Match{}
	case n >= 3:
		return Match{ID: id, Confidence: ConfidenceHigh, Reasons: reasons}
	case n == 2:
		return Match{ID: id, Confidence: ConfidenceMedium, Reasons: reasons}
	default:
		return Match{ID: id, Confidence: ConfidenceLow, Reasons: reasons}
	}
}

// FileWrite is one materialized file produced by Adapter.RenderRuntime.
// The orchestrator (plan 07-W3-05) consumes a []FileWrite, stages each
// entry per spec §6.7 step 7, then atomically publishes them per
// STATE-07 (tmp + fsync + rename).
//
// Path is workspace-relative (under <ach-dir>); the orchestrator joins
// it with the resolved <ach-dir> at publication time.
type FileWrite struct {
	// Path is the workspace-relative target path (e.g. ".claude/.mcp.json").
	//
	// Under --global scope, RemapGlobalPath may replace this with an absolute
	// path when the adapter's own config-dir env var redirects it (e.g.
	// CLAUDE_CONFIG_DIR). Join it with adapter.ResolveDest, never bare
	// filepath.Join.
	Path string

	// Content is the byte sequence to write at Path.
	Content []byte

	// SourceHash is the xxh3 of the pre-conversion source bytes (D-23).
	// For passthrough files it equals the emitted-content Hash (the
	// Phase-1/2 invariant); for converted files (Phase 3: codex .md→.toml,
	// opencode tools[]→{}) it differs from Hash because the emitted bytes
	// are not the source bytes. route.Project captures it from the source
	// bytes BEFORE the Transform overwrite; publishFile threads it into the
	// state.FileEntry.SourceHash. Empty on adapter RenderRuntime output —
	// publishFile then falls back to the emitted Hash.
	SourceHash string

	// Merge classifies how this file combines with any pre-existing
	// on-disk content (CLI spec §7.1 + ADAPT-05).
	Merge MergeKind

	// Keys is the list of contributed top-level keys (for MergeDeep
	// JSON/TOML files; recorded in state.adapter.files[*].keys[] per
	// STATE-02 + ADAPT-05). Drives `--sync` inverse-merge per
	// CLI spec §8.5. For MergeReplace, Keys is nil.
	Keys []string

	// Stale lists dotted keys removed from the file before a MergeDeep: what
	// another kind of credential wrote inside our entries (StaleCredentials).
	Stale []string
}

// Adapter is the closed-set platform-adapter contract. Every adapter MUST
// implement all four methods.
// Pass-through adapters (claudecode) return source bytes verbatim from
// ResolveOutputContent; merge adapters
// recompute the merged target bytes for the extractor's cascade.
//
// Signatures match CONTEXT.md D-07 verbatim. Drift from this surface
// (renamed method, changed return type, added required parameter)
// would force a 4-adapter cascade rewrite — the interface is locked
// for v1alpha1.
type Adapter interface {
	// ID returns the canonical platform identifier (e.g. "claude-code").
	// Used as the primary registry key.
	ID() string

	// Aliases returns case-folded alternate identifiers the user may
	// type at the CLI (e.g. claudecode → ["claude", "cc"]). The
	// registry case-folds the input before lookup; aliases MUST NOT
	// collide across adapters.
	Aliases() []string

	// Detect scans root (workspace cwd or $HOME for global mode) for
	// platform-specific signals and returns a Match. A nil Match (zero
	// ID + zero Confidence) means "no signals seen"; the autodetection
	// layer treats that as a no-match.
	Detect(root string) (Match, error)

	// RenderRuntime emits the runtime-config FileWrite list for this
	// platform. m carries the decoded manifest (Hub spec §15.2); s
	// carries the prior state.File or nil for fresh workspaces. The
	// bearer credential, if any, is on ctx via WithCredential — adapters
	// MUST consume it via CredentialFromContext, never via env vars.
	RenderRuntime(ctx context.Context, m *manifest.Manifest, s *state.File) ([]FileWrite, error)
}

// credentialKey is the unexported typed key used to stuff the bearer
// credential into context.Context. The struct{} type guarantees no
// other package can collide with our key (unlike a string-keyed value
// which is at the mercy of every other package's typed-string
// discipline). Never exported; never logged.
type credentialKey struct{}

// WithCredential returns ctx augmented with the bearer credential
// under our unexported typed key. The orchestrator (plan 07-W3-05)
// calls this once before invoking RenderRuntime; adapters call
// CredentialFromContext to read it back. Credentials MUST NOT be
// passed via function parameter or env var — the context-keyed
// discipline keeps the credential invisible to logging/printf
// surfaces by default.
//
// An empty bearer is permitted (and stored verbatim); adapters
// receiving an empty credential will render an empty header value,
// which is the right behavior for offline / dry-run / unit-test
// invocations.
func WithCredential(ctx context.Context, bearer string) context.Context {
	return context.WithValue(ctx, credentialKey{}, bearer)
}

// CredentialFromContext reads the bearer credential stuffed by
// WithCredential. Returns "" when no credential is present (callers
// MUST tolerate empty — adapters render an empty header value rather
// than panic).
func CredentialFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(credentialKey{}).(string); ok {
		return v
	}
	return ""
}

// helperKey is the typed ctx key for the model-endpoint credential helper.
type helperKey struct{}

// HelperCommand is the command the tools exec to obtain a model credential
// (Claude Code `apiKeyHelper`, Codex `[model_providers.*].auth` command +
// args). Bare name on purpose: the rendered files are shared with teammates
// and the tools find it on the user's PATH.
const HelperCommand = "ach-cli token"

// WithHelperBaseURL marks the render as a PERSON hydrate (OAuth or pk_): the
// adapters wire the model endpoint to baseURL with HelperCommand as the
// credential source. Unset (ek_ / agents / CI) ⇒ no helper wiring at all.
func WithHelperBaseURL(ctx context.Context, baseURL string) context.Context {
	return context.WithValue(ctx, helperKey{}, baseURL)
}

// HelperBaseURLFromContext reads the base URL set by WithHelperBaseURL; ""
// when the render is not a person hydrate.
func HelperBaseURLFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(helperKey{}).(string); ok {
		return v
	}
	return ""
}

// telemetryKey is the typed ctx key for the telemetry wiring.
type telemetryKey struct{}

// TelemetryHeadersHelper is the command the tools run for the headers of
// their OTLP exports (Claude Code `otelHeadersHelper`, Codex
// `otel.headers_helper`, both through a shell): {"x-ach-key": <credential>}.
const TelemetryHeadersHelper = "ach-cli token -o headers"

// mcpTokenKey is the typed ctx key for the MCP credential command.
type mcpTokenKey struct{}

// WithMCPToken marks the render of an OAuth session on the Hub at baseURL: the
// tools that can take an MCP server's credential from a command run
// MCPTokenCommand instead of signing in to each server.
func WithMCPToken(ctx context.Context, baseURL string) context.Context {
	return context.WithValue(ctx, mcpTokenKey{}, HelperCommand+" --url "+strings.TrimRight(baseURL, "/"))
}

// MCPTokenCommand is the command that prints the caller's token for the Hub the
// entries point at, to be completed with -o json or -o bearer; "" when the
// render carries a key. It names the Hub and not a profile: the file is shared
// with teammates, whose profiles have other names.
func MCPTokenCommand(ctx context.Context) string {
	v, _ := ctx.Value(mcpTokenKey{}).(string)
	return v
}

// MCPHeadersHelper is MCPTokenCommand printing the Authorization header, for
// Claude Code (`headersHelper`) and Codex (`http_headers_helper`). Claude Code
// runs it again on a 401 only when it returns Authorization; with x-ach-key it
// starts the server's OAuth.
func MCPHeadersHelper(ctx context.Context) string {
	if c := MCPTokenCommand(ctx); c != "" {
		return c + " -o bearer"
	}
	return ""
}

// HelperRefreshMS is how often a tool re-runs an ach-cli credential helper:
// `ach-cli token` refreshes an OAuth token only once it is within
// oauthlogin.RefreshSkew (6 min) of expiry, so a tool that keeps the output
// longer than that can hold a dead token. Claude Code's apiKeyHelper
// re-runs every 5 min by default; the OTLP header helpers default to 29.
const HelperRefreshMS = 300000

// TelemetryMetricsPath is the forwarder's OTLP/HTTP metrics relay.
const TelemetryMetricsPath = "/otel/v1/metrics"

// WithTelemetryURL marks the render as `hydrate --telemetry`: the adapters
// that export OpenTelemetry metrics send them to baseURL's relay, with
// TelemetryHeadersHelper as the credential source.
func WithTelemetryURL(ctx context.Context, baseURL string) context.Context {
	return context.WithValue(ctx, telemetryKey{}, strings.TrimRight(baseURL, "/")+TelemetryMetricsPath)
}

// TelemetryURLFromContext reads the metrics endpoint set by
// WithTelemetryURL; "" when telemetry was not asked for.
func TelemetryURLFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(telemetryKey{}).(string); ok {
		return v
	}
	return ""
}

// HeadersWithCredential returns the per-server headers map embedding the
// bearer under "x-ach-key" plus, when non-empty, the environment name
// under "x-ach-environment". An empty credential still emits the
// "x-ach-key" header (empty value) so the rendered JSON/TOML shape stays
// stable.
//
// "x-ach-environment" is purely informational — it lets a user reading
// the rendered config see which ACH Environment a server belongs to. It
// is NOT part of the trust path (ek_ is fixed; the pk_ path does not read
// it), and the forwarder strips every "x-ach-*" header by prefix (D-06)
// before forwarding upstream, so it never reaches the MCP/A2A backend. It
// is omitted when env is empty so offline / dry-run / unit-test renders
// stay minimal.
//
// An EMPTY credential emits NO x-ach-key — this is the OAuth hydrate: the
// credential comes from MCPTokenCommand, and a tool that has no such setting
// must see no credential at all so its first request gets the 401 + RFC 9728
// pointer and it runs the ceremony itself. A present-but-empty header would be
// sent as-is and defeat both. With nothing to
// emit the map is nil so the entry's `omitempty` drops the key entirely.
func HeadersWithCredential(cred, env string) map[string]string {
	var h map[string]string
	if cred != "" {
		h = map[string]string{"x-ach-key": cred}
	}
	if env != "" {
		if h == nil {
			h = map[string]string{}
		}
		h["x-ach-environment"] = env
	}
	return h
}

// StaleCredentials lists, for each MCP server under prefix, the credential field this
// render does not write: headersField's x-ach-key when the session's token comes
// from a command, commandField when a key is written. The merge keeps what it
// does not overwrite, so a folder that changes from a key to a personal session,
// or back, would otherwise hold both. commandField is "" for a tool without one.
func StaleCredentials(m *manifest.Manifest, prefix, cred, headersField, commandField string) []string {
	field := headersField + ".x-ach-key"
	if cred != "" {
		field = commandField
	}
	if field == "" {
		return nil
	}
	servers := RuntimeMCPServers(m)
	out := make([]string, len(servers))
	for i, s := range servers {
		out[i] = prefix + s.ID + "." + field
	}
	return out
}

// RuntimeMCPServers returns the MCP servers a tool config lists: the
// Environment's MCP servers, then each A2A agent's MCP face, "a2a-<id>" at
// <endpoint>/mcp (the forwarder's /a2a/<name>/mcp).
func RuntimeMCPServers(m *manifest.Manifest) []manifest.ContentRef {
	out := slices.Clone(m.Runtime.MCPServers)
	for _, a := range m.Runtime.A2AAgents {
		out = append(out, manifest.ContentRef{ID: "a2a-" + a.ID, Endpoint: a.Endpoint + "/mcp"})
	}
	return out
}
