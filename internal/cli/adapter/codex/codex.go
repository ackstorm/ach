// SPDX-License-Identifier: Apache-2.0

// Package codex is the OpenAI Codex CLI platform adapter. It is the
// first NON-pass-through adapter — its runtime-config target is
// TOML (not JSON) and its plugin transformation rewrites Claude-format
// agent frontmatter into the Codex agent schema, with silent-drop
// accounting for source-tree components Codex has no destination for.
//
// The adapter set translates
// the same Hub manifest into distinct on-disk shapes; the codex
// adapter is the first non-trivial transformation reference that the
// opencode and pi siblings mirror.
//
// Design notes:
//
//   - Runtime-config target: ".codex/config.toml" with [mcp_servers.<id>]
//     tables (CLI spec §7.4 codex), each carrying url +
//     http_headers["x-ach-key"] (codex infers HTTP from url presence —
//     there is NO transport key). MergeDeep classification; contributed
//     top-level keys recorded under "mcp_servers.<id>" so STATE-05
//     inverse-merge can target the right TOML subtable.
//
//   - Plugin transformation: src follows the Claude Code plugin layout
//     (.claude-plugin/plugin.json + agents/ + commands/ + prompts/ +
//     skills/ + hooks/ + .mcp.json). Codex destinations preserve the
//     Claude layout under dst (the orchestrator picks the per-plugin
//     dst, typically .codex/plugins/<plugin-name>/) but apply two
//     transformations:
//
//     1. ADAPT-07 silent-drop: src/commands/ and src/hooks/ are NOT
//     copied; route.Project accumulates them in its drop set, and
//     the orchestrator emits a single stderr warning at end of
//     hydration listing every dropped component across every plugin;
//     exit code is unchanged.
//
//     2. Frontmatter rewrite for src/agents/<name>.md: the YAML
//     frontmatter block at file head is parsed line-by-line; the
//     Claude `tools:` key is renamed to `allowed_tools:` per CLI
//     spec §7.4. Other keys (model, permissions, name, description)
//     pass through verbatim. The body after frontmatter is copied
//     verbatim.
//
//   - .mcp.json discipline: the plugin's optional .mcp.json is consumed
//     by the orchestrator at runtime-config rendering time (merged into
//     .codex/config.toml's [mcp_servers] tables — handled by the
//     orchestrator + a future Hub-to-runtime bridge). It is therefore
//     NOT copied to dst and NOT accumulated in Dropped (it IS consumed,
//     just at a different layer).
//
//   - ADAPT-06 scope rule: this adapter emits ONLY .codex/-prefixed
//     paths. Prompts and artifacts are written by the hydrator core
//     directly (CLI spec §6.4); the adapter never touches them.
//
//   - Credential discipline: the bearer is obtained via
//     adapter.CredentialFromContext(ctx) — never from env vars. An empty
//     credential still renders an empty header value so the TOML shape
//     stays stable for unit/dry-run paths.
package codex

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/route"
	"github.com/ackstorm/ach/internal/cli/manifest"
	"github.com/ackstorm/ach/internal/cli/state"
)

// Target paths emitted by this adapter. Centralized as constants so the
// test assertions and the production code stay in lock-step.
const (
	configTOMLPath = ".codex/config.toml"

	// canonicalID is the registry key.
	canonicalID = "codex"
)

// Adapter is the empty struct holding the codex Adapter impl. Like the
// claudecode reference, the adapter holds no state — every method is a
// pure function of its arguments (and ctx for credential propagation).
type Adapter struct{}

// init registers the adapter with the package-level registry. The cobra
// autodetection layer (plan 07-W3-05) blank-imports this subpackage so
// the init() fires before main() reaches Lookup / Iter.
func init() {
	adapter.Register(&Adapter{})
}

// ID returns the canonical adapter ID.
func (a *Adapter) ID() string { return canonicalID }

// Aliases returns the case-folded alternate identifiers a user may type
// at the CLI. Plan 07-W3-02 contract: ["codex-cli"]. Note that this is
// a single alias, NOT the spec §7.2 pair ["codex-cli", "openai-codex"]
// — the plan must_haves explicitly select the shorter single-alias set,
// same parallelism-enabling discipline as claudecode's
// ["claude", "cc"]. The registry case-folds at registration + Lookup,
// so callers passing "Codex-CLI" or "CODEX-CLI" resolve correctly.
func (a *Adapter) Aliases() []string { return []string{"codex-cli"} }

// Detect scans root for codex signals. Each present signal boosts
// confidence; 3+ → High, 2 → Medium, 1 → Low. Reasons accumulate
// human-readable evidence the autodetection layer surfaces on
// multi-match exit.
//
// Signals checked (matching plan behavior section):
//
//   - .codex/ directory at root
//   - .codex/config.toml file
//   - .codex/agents/ directory
//   - $HOME/.codex/ directory (global-mode signal — Detect can return
//     Low confidence even when the local cwd has no codex artifacts IF
//     $HOME/.codex/ is present, supporting global-mode discovery per
//     CLI spec §7.3)
//
// Returns an empty Match (zero ID + zero Confidence) when no signals
// are seen — the autodetection layer treats that as a no-match.
func (a *Adapter) Detect(root string) (adapter.Match, error) {
	return adapter.DetectFromSignals(canonicalID, []adapter.Signal{
		{Path: filepath.Join(root, ".codex"), Reason: "found .codex/ directory"},
		{Path: filepath.Join(root, ".codex", "config.toml"), Reason: "found .codex/config.toml"},
		{Path: filepath.Join(root, ".codex", "agents"), Reason: "found .codex/agents/ directory"},
	}), nil
}

// mcpServerTable is the per-server TOML shape Codex consumes at
// [mcp_servers.<id>]. Codex infers an HTTP server from the PRESENCE of
// `url` (no `transport` key exists) and reads static headers from
// `http_headers` (a generic `headers` table is ignored). The earlier
// {url, headers, transport:"http"} shape meant the x-ach-key auth header
// was never sent. Schema:
// https://developers.openai.com/codex/config-reference. This mirrors the
// already-correct plugin surgery path (codexMCPSurgery).
type mcpServerTable struct {
	URL         string            `toml:"url"`
	HTTPHeaders map[string]string `toml:"http_headers,omitempty"`
	// HTTPHeadersHelper is a shell command that prints more headers as JSON.
	HTTPHeadersHelper string `toml:"http_headers_helper,omitempty"`
}

// configTOMLShape is the .codex/config.toml document Codex reads. The
// top-level keys are emitted by BurntSushi/toml in source-declaration
// order — but our values are maps, and TOML map encoding sorts keys
// lexicographically, so the output is deterministic across invocations
// with the same input. FMT-05 deterministic re-hydrate / drift no-op
// detection depends on this.
type configTOMLShape struct {
	ModelProvider  string                        `toml:"model_provider,omitempty"`
	ModelProviders map[string]modelProviderTable `toml:"model_providers,omitempty"`
	MCPServers     map[string]mcpServerTable     `toml:"mcp_servers,omitempty"`
	Otel           *otelTable                    `toml:"otel,omitempty"`
}

// otelTable is the `[otel]` slice --telemetry writes: the OTLP/HTTP metrics
// exporter and the helper that prints its headers, re-run every
// adapter.HelperRefreshMS (Codex's default, 29 min, outlives the token the
// helper prints). Codex reads these only
// from the user's config (a project's .codex/config.toml can't set
// headers_helper). Temporality stays Codex's delta: Codex takes it only
// from OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE, never config.
type otelTable struct {
	MetricsExporter                map[string]otlpHTTPExporter `toml:"metrics_exporter"`
	HeadersHelper                  string                      `toml:"headers_helper"`
	HeadersHelperRefreshIntervalMS int                         `toml:"headers_helper_refresh_interval_ms"`
}

// otlpHTTPExporter is `otlp-http = { endpoint, protocol }`.
type otlpHTTPExporter struct {
	Endpoint string `toml:"endpoint"`
	Protocol string `toml:"protocol"`
}

// modelProviderTable is `[model_providers.<id>]` — the Hub as a custom model
// provider whose credential comes from a command (`[auth] command`), written
// ONLY on a person hydrate (OAuth / pk_). Codex re-runs the command every
// refresh_interval_ms; 5 min sits under the token's 1 h life.
type modelProviderTable struct {
	Name    string            `toml:"name"`
	BaseURL string            `toml:"base_url"`
	WireAPI string            `toml:"wire_api"`
	Auth    modelProviderAuth `toml:"auth"`
}

// modelProviderAuth is `[model_providers.<id>.auth]`. Codex runs Command as a
// program name, not through a shell, so its arguments go in Args.
type modelProviderAuth struct {
	Command           string   `toml:"command"`
	Args              []string `toml:"args"`
	RefreshIntervalMS int      `toml:"refresh_interval_ms"`
}

// modelProviderID is the `[model_providers.<id>]` key and `model_provider` value.
const modelProviderID = "ach"

// renderConfigTOML builds the .codex/config.toml bytes from a manifest
// + credential. Returned bytes are deterministic.
//
// Each MCP server contributes a [mcp_servers.<id>] table with the
// credential under headers["x-ach-key"] per the on-disk plaintext
// discipline CLI-04 (D-04) establishes. A2A agents are not written: Codex
// reads no A2A table.
func renderConfigTOML(m *manifest.Manifest, credential, headersHelper, helperBaseURL, telemetryURL string) ([]byte, []string, error) {
	shape := configTOMLShape{
		MCPServers: map[string]mcpServerTable{},
	}

	// Track contributed top-level keys for state.adapter.files[*].keys[]
	// (STATE-02 + ADAPT-05). The "mcp_servers." prefix lets STATE-05
	// inverse-merge target the right TOML subtable.
	servers := adapter.RuntimeMCPServers(m)
	contributedKeys := make([]string, 0, len(servers))

	for _, server := range servers {
		shape.MCPServers[server.ID] = mcpServerTable{
			URL:         server.Endpoint,
			HTTPHeaders: adapter.HeadersWithCredential(credential, m.Environment),

			HTTPHeadersHelper: headersHelper,
		}
		contributedKeys = append(contributedKeys, "mcp_servers."+server.ID)
	}

	if helperBaseURL != "" {
		helper := strings.Fields(adapter.HelperCommand)
		shape.ModelProvider = modelProviderID
		shape.ModelProviders = map[string]modelProviderTable{modelProviderID: {
			Name:    "ACH",
			BaseURL: strings.TrimRight(helperBaseURL, "/") + "/v1",
			WireAPI: "responses",
			Auth:    modelProviderAuth{Command: helper[0], Args: helper[1:], RefreshIntervalMS: adapter.HelperRefreshMS},
		}}
		contributedKeys = append(contributedKeys, "model_provider", "model_providers."+modelProviderID)
	}

	if telemetryURL != "" {
		shape.Otel = &otelTable{
			MetricsExporter:                map[string]otlpHTTPExporter{"otlp-http": {Endpoint: telemetryURL, Protocol: "binary"}},
			HeadersHelper:                  adapter.TelemetryHeadersHelper,
			HeadersHelperRefreshIntervalMS: adapter.HelperRefreshMS,
		}
		contributedKeys = append(contributedKeys, "otel.headers_helper", "otel.headers_helper_refresh_interval_ms", "otel.metrics_exporter")
	}

	sort.Strings(contributedKeys)

	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = "  "
	if err := enc.Encode(shape); err != nil {
		return nil, nil, fmt.Errorf("codex: encode config.toml: %w", err)
	}

	return buf.Bytes(), contributedKeys, nil
}

// RenderRuntime emits the single .codex/config.toml FileWrite per
// CLI spec §7.4 codex section. Merge=MergeDeep; Keys carries the
// contributed "mcp_servers.<id>" / "a2a_agents.<id>" entries for
// STATE-02 + ADAPT-05 inverse-merge.
//
// ADAPT-03 credential propagation: the bearer is sourced from
// adapter.CredentialFromContext(ctx) — never from env vars.
func (a *Adapter) RenderRuntime(ctx context.Context, m *manifest.Manifest, _ *state.File) ([]adapter.FileWrite, error) {
	if m == nil || m.Runtime == nil {
		return nil, fmt.Errorf("codex: RenderRuntime called with nil manifest or runtime block")
	}

	cred := adapter.CredentialFromContext(ctx)
	content, keys, err := renderConfigTOML(m, cred, adapter.MCPHeadersHelper(ctx), adapter.HelperBaseURLFromContext(ctx), adapter.TelemetryURLFromContext(ctx))
	if err != nil {
		return nil, err
	}

	return []adapter.FileWrite{
		{
			Path:    configTOMLPath,
			Content: content,
			Merge:   adapter.MergeDeep,
			Keys:    keys,
			Stale:   adapter.StaleCredentials(m, "mcp_servers.", cred, "http_headers", "http_headers_helper"),
		},
	}, nil
}

// ProjectionRules returns the codex projection table satisfying
// route.RuleProvider. It is a format-converting table, mirroring the claudecode.go
// rule-list-literal shape (Transform only on the converting
// rows):
//
//   - commands/**/*.md → .codex/prompts/**/*.md (MergeReplace): codex calls
//     them "prompts".
//   - skills/**/*       → .agents/skills/**/* (MergeReplace): codex skills
//     live under .agents/, NOT .codex/skills/.
//   - agents/**/*.md    → .codex/agents/**/*.toml (MergeReplace) via
//     codexAgentTOML (transform.go).
//   - mcp/**/*          → .codex/config.toml (MergeDeep) via codexMCPSurgery
//     (transform.go), N→1 onto the runtime config file.
//
// The drop set {rules, AGENTS.md, hooks} arises naturally in route.Project:
// those kinds have no matching Rule, so each is recorded once via
// dropped.add. This method is pure data — no I/O.
func (a *Adapter) ProjectionRules() []route.Rule {
	return []route.Rule{
		{FromGlob: "commands/**/*.md", ToGlob: ".codex/prompts/**/*.md", Merge: adapter.MergeReplace, Prefix: route.PrefixCommand, Sep: "-"},
		{FromGlob: "skills/**/*", ToGlob: ".agents/skills/**/*", Merge: adapter.MergeReplace, Prefix: route.PrefixSkill, Sep: "-"},
		{FromGlob: "agents/**/*.md", ToGlob: ".codex/agents/**/*.toml", Merge: adapter.MergeReplace, Transform: codexAgentTOML},
		{FromGlob: "mcp/**/*", ToGlob: configTOMLPath, Merge: adapter.MergeDeep, Transform: codexMCPSurgery},
		// Root .mcp.json is Claude Code's standard plugin MCP location — merge it
		// into .codex/config.toml too (same header surgery as mcp/**/*).
		{FromGlob: ".mcp.json", ToGlob: configTOMLPath, Merge: adapter.MergeDeep, Transform: codexMCPSurgery},
	}
}
