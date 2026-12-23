// SPDX-License-Identifier: Apache-2.0

package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/route"
	"github.com/ackstorm/ach/internal/cli/manifest"
)

func TestClaudeCode_ID(t *testing.T) {
	a := &Adapter{}
	if got := a.ID(); got != "claude-code" {
		t.Fatalf("ID() = %q, want %q", got, "claude-code")
	}
}

func TestClaudeCode_Aliases(t *testing.T) {
	a := &Adapter{}
	got := a.Aliases()
	if len(got) != 2 {
		t.Fatalf("Aliases() returned %d entries, want 2", len(got))
	}
	want := map[string]bool{"claude": true, "cc": true}
	for _, alias := range got {
		if !want[alias] {
			t.Errorf("Aliases() includes unexpected entry %q", alias)
		}
	}
}

func TestClaudeCode_Detect_NoClaudeDir_ZeroMatch(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	got, err := a.Detect(tmp)
	if err != nil {
		t.Fatalf("Detect: unexpected error: %v", err)
	}
	if got.ID != "" {
		t.Errorf("Detect(empty root) returned ID=%q, want empty", got.ID)
	}
	if got.Confidence != 0 {
		t.Errorf("Detect(empty root) returned Confidence=%v, want zero", got.Confidence)
	}
}

func TestClaudeCode_Detect_OneSignal_LowConfidence(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, ".claude"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	got, err := a.Detect(tmp)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.ID != "claude-code" {
		t.Errorf("Detect returned ID=%q, want %q", got.ID, "claude-code")
	}
	if got.Confidence != adapter.ConfidenceLow {
		t.Errorf("Detect with 1 signal returned Confidence=%v, want ConfidenceLow", got.Confidence)
	}
	if len(got.Reasons) != 1 {
		t.Errorf("Detect with 1 signal returned %d Reasons, want 1", len(got.Reasons))
	}
}

func TestClaudeCode_Detect_TwoSignals_MediumConfidence(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, ".claude"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".claude", ".mcp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := a.Detect(tmp)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.Confidence != adapter.ConfidenceMedium {
		t.Errorf("Detect with 2 signals returned Confidence=%v, want ConfidenceMedium", got.Confidence)
	}
}

func TestClaudeCode_Detect_AllSignals_HighConfidence(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, ".claude", "agents"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".claude", ".mcp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".mcp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := a.Detect(tmp)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.Confidence != adapter.ConfidenceHigh {
		t.Errorf("Detect with 4 signals returned Confidence=%v, want ConfidenceHigh", got.Confidence)
	}
	if len(got.Reasons) < 3 {
		t.Errorf("Detect with 4 signals returned %d Reasons, want >=3", len(got.Reasons))
	}
}

// buildManifest constructs a non-nil Manifest with 2 MCP servers + 1
// A2A agent, each carrying an Endpoint URL. The shape mirrors what
// internal/cli/manifest.Decode produces against examples/hydrate.json.
func buildManifest() *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: "v1alpha1",
		Environment:   "demo",
		Runtime: &manifest.RuntimeBlock{
			Models: []manifest.ContentRef{
				{ID: "demo-model", Endpoint: "http://localhost:8080/v1"},
			},
			MCPServers: []manifest.ContentRef{
				{ID: "demo-mcp-jwt", Endpoint: "http://localhost:8080/mcp/demo-mcp-jwt"},
				{ID: "demo-mcp-nojwt", Endpoint: "http://localhost:8080/mcp/demo-mcp-nojwt"},
			},
			A2AAgents: []manifest.ContentRef{
				{ID: "demo-agent", Endpoint: "http://localhost:8080/a2a/demo-agent"},
			},
		},
		Context: &manifest.ContextBlock{},
	}
}

func TestRenderRuntime_EmitsMcpJson(t *testing.T) {
	a := &Adapter{}
	m := buildManifest()

	writes, err := a.RenderRuntime(context.Background(), m, nil)
	if err != nil {
		t.Fatalf("RenderRuntime: %v", err)
	}
	if len(writes) != 1 {
		t.Fatalf("RenderRuntime returned %d FileWrites, want 1", len(writes))
	}
	w := writes[0]
	if w.Path != ".mcp.json" {
		t.Errorf("FileWrite.Path = %q, want %q", w.Path, ".mcp.json")
	}
	if w.Merge != adapter.MergeDeep {
		t.Errorf("FileWrite.Merge = %v, want MergeDeep", w.Merge)
	}
	// Keys contributed: the 2 MCP servers and the A2A agent's MCP face.
	if len(w.Keys) != 3 {
		t.Errorf("FileWrite.Keys count = %d, want 3", len(w.Keys))
	}

	// Decode the content and verify shape.
	var got struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
		A2AAgents map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"a2aAgents"`
	}
	if err := json.Unmarshal(w.Content, &got); err != nil {
		t.Fatalf("json.Unmarshal Content: %v", err)
	}
	if len(got.MCPServers) != 3 {
		t.Errorf("mcpServers map size = %d, want 3", len(got.MCPServers))
	}
	if a := got.MCPServers["a2a-demo-agent"]; a.Type != "http" || a.URL != "http://localhost:8080/a2a/demo-agent/mcp" {
		t.Errorf("mcpServers[a2a-demo-agent] = %+v; want http entry at /a2a/demo-agent/mcp", a)
	}
	if got.MCPServers["demo-mcp-jwt"].URL != "http://localhost:8080/mcp/demo-mcp-jwt" {
		t.Errorf("MCP url = %q, want endpoint from manifest", got.MCPServers["demo-mcp-jwt"].URL)
	}
	if got.MCPServers["demo-mcp-jwt"].Type != "http" {
		t.Errorf("MCP type = %q, want http", got.MCPServers["demo-mcp-jwt"].Type)
	}
	if len(got.A2AAgents) != 0 {
		t.Errorf("a2aAgents written = %v; no tool reads it, so hydrate writes none", got.A2AAgents)
	}
}

func TestRenderRuntime_CredentialPropagation(t *testing.T) {
	a := &Adapter{}
	m := buildManifest()

	ctx := adapter.WithCredential(context.Background(), "pk_demo")
	writes, err := a.RenderRuntime(ctx, m, nil)
	if err != nil {
		t.Fatalf("RenderRuntime: %v", err)
	}
	if !bytes.Contains(writes[0].Content, []byte(`"x-ach-key": "pk_demo"`)) {
		t.Errorf("rendered content missing x-ach-key credential header; got:\n%s", string(writes[0].Content))
	}
	// The informational x-ach-environment header carries the manifest
	// Environment ("demo") into both MCP and A2A entries.
	if !bytes.Contains(writes[0].Content, []byte(`"x-ach-environment": "demo"`)) {
		t.Errorf("rendered content missing x-ach-environment header; got:\n%s", string(writes[0].Content))
	}
}

func TestRenderRuntime_EmptyRuntime_EmitsEmptyMcpJson(t *testing.T) {
	a := &Adapter{}
	m := &manifest.Manifest{
		SchemaVersion: "v1alpha1",
		Environment:   "demo",
		Runtime:       &manifest.RuntimeBlock{},
		Context:       &manifest.ContextBlock{},
	}

	writes, err := a.RenderRuntime(context.Background(), m, nil)
	if err != nil {
		t.Fatalf("RenderRuntime: %v", err)
	}
	if len(writes) != 1 {
		t.Fatalf("RenderRuntime returned %d FileWrites, want 1", len(writes))
	}
	var got struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(writes[0].Content, &got); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if len(got.MCPServers) != 0 {
		t.Errorf("empty runtime → mcpServers should be empty, got %d entries", len(got.MCPServers))
	}
	if len(writes[0].Keys) != 0 {
		t.Errorf("empty runtime → Keys should be empty, got %d entries", len(writes[0].Keys))
	}
}

func TestRenderRuntime_NilManifest_Errors(t *testing.T) {
	a := &Adapter{}
	_, err := a.RenderRuntime(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("RenderRuntime(nil manifest) returned nil error; want error")
	}
}

func TestRegistry_RegistersOnImport(t *testing.T) {
	// This file imports github.com/ackstorm/ach/internal/cli/adapter
	// and is itself in the claudecode package — so init() has fired by
	// the time this test runs.
	got, ok := adapter.Lookup("claude-code")
	if !ok {
		t.Fatal("adapter.Lookup(\"claude-code\") returned false; init() did not register")
	}
	if got.ID() != "claude-code" {
		t.Errorf("Lookup returned adapter with ID %q, want %q", got.ID(), "claude-code")
	}

	// Aliases should also resolve.
	if _, ok := adapter.Lookup("claude"); !ok {
		t.Error("adapter.Lookup(\"claude\") returned false; alias did not register")
	}
	if _, ok := adapter.Lookup("CC"); !ok {
		t.Error("adapter.Lookup(\"CC\") returned false; case-insensitive alias missed")
	}
}

// TestProjectionRules_Rows (D-11/D-02) asserts the claude-code ProjectionRules
// table: the four file-owned kinds stay verbatim MergeReplace with NO Transform
// (FMT-03 cut), AGENTS.md has no route, and mcp/**/* deep-merges
// into settingsJSONPath with the mcpDeepKeys Transform wired.
func TestProjectionRules_Rows(t *testing.T) {
	rules := (&Adapter{}).ProjectionRules()

	// Build a lookup keyed by FromGlob for membership + field assertions.
	type rowFields struct {
		to        string
		merge     adapter.MergeKind
		hasXform  bool
		seenTwice bool
	}
	byFrom := map[string]*rowFields{}
	for _, r := range rules {
		if _, dup := byFrom[r.FromGlob]; dup {
			byFrom[r.FromGlob].seenTwice = true
			continue
		}
		byFrom[r.FromGlob] = &rowFields{
			to:       r.ToGlob,
			merge:    r.Merge,
			hasXform: r.Transform != nil,
		}
	}

	// The four file-owned kinds: MergeReplace, no Transform (FMT-03 cut, D-02).
	fileKinds := map[string]string{
		"rules/**/*":       ".claude/rules/**/*",
		"commands/**/*.md": ".claude/commands/**/*.md",
		"agents/**/*":      ".claude/agents/**/*",
		"skills/**/*":      ".claude/skills/**/*",
	}
	for from, wantTo := range fileKinds {
		row, ok := byFrom[from]
		if !ok {
			t.Fatalf("ProjectionRules missing file-kind row %q", from)
		}
		if row.to != wantTo {
			t.Errorf("row %q ToGlob = %q, want %q", from, row.to, wantTo)
		}
		if row.merge != adapter.MergeReplace {
			t.Errorf("row %q Merge = %v, want MergeReplace", from, row.merge)
		}
		if row.hasXform {
			t.Errorf("row %q has a non-nil Transform; file kinds must be verbatim (FMT-03 cut)", from)
		}
	}

	// A plugin's AGENTS.md has no route: nothing is written to CLAUDE.md.
	if _, ok := byFrom["AGENTS.md"]; ok {
		t.Errorf("ProjectionRules must not route AGENTS.md")
	}

	// mcp/**/* -> mcpJSONPath (project-root .mcp.json) as MergeDeep WITH a
	// non-nil Transform. Claude reads plugin MCP from project-root .mcp.json,
	// NOT from settings.json — so plugin MCP projects there.
	mcp, ok := byFrom["mcp/**/*"]
	if !ok {
		t.Fatalf("ProjectionRules missing mcp/**/* deep-merge row")
	}
	if mcp.to != mcpJSONPath {
		t.Errorf("mcp/**/* ToGlob = %q, want mcpJSONPath %q", mcp.to, mcpJSONPath)
	}
	if mcp.merge != adapter.MergeDeep {
		t.Errorf("mcp/**/* Merge = %v, want MergeDeep", mcp.merge)
	}
	if !mcp.hasXform {
		t.Errorf("mcp/**/* row must wire a non-nil Transform (mcpDeepKeys)")
	}
}

// TestMcpDeepKeys_Enumerates (D-09): a plugin mcp.json with two mcpServers
// enumerates sorted "mcpServers.<id>" keys and returns the input bytes exactly.
func TestMcpDeepKeys_Enumerates(t *testing.T) {
	in := []byte(`{"mcpServers":{"b":{"type":"http","url":"https://b"},"a":{"type":"http","url":"https://a"}}}`)

	out, keys, err := mcpDeepKeys("mcp/servers.json", in)
	if err != nil {
		t.Fatalf("mcpDeepKeys returned error: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Errorf("out bytes differ from in: got %q, want %q (no byte conversion)", out, in)
	}
	want := []string{"mcpServers.a", "mcpServers.b"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("keys = %v, want sorted %v", keys, want)
	}
}

// TestMcpDeepKeys_A2A (D-09): input carrying both mcpServers and a2aAgents
// enumerates both families (sorted), bytes unchanged.
func TestMcpDeepKeys_A2A(t *testing.T) {
	in := []byte(`{"mcpServers":{"srv":{"type":"http"}},"a2aAgents":{"agt":{"type":"http"}}}`)

	out, keys, err := mcpDeepKeys("mcp/x.json", in)
	if err != nil {
		t.Fatalf("mcpDeepKeys returned error: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Errorf("out bytes differ from in: got %q", out)
	}
	want := []string{"a2aAgents.agt", "mcpServers.srv"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("keys = %v, want sorted %v", keys, want)
	}
}

// TestMcpDeepKeys_Empty: an input with no mcpServers object returns empty keys,
// no error, and out==in.
func TestMcpDeepKeys_Empty(t *testing.T) {
	in := []byte(`{}`)

	out, keys, err := mcpDeepKeys("mcp/empty.json", in)
	if err != nil {
		t.Fatalf("mcpDeepKeys returned error on empty object: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Errorf("out bytes differ from in: got %q, want %q", out, in)
	}
	if len(keys) != 0 {
		t.Errorf("keys = %v, want empty", keys)
	}
}

// TestMcpDeepKeys_Malformed (T-02-07): invalid JSON returns a non-nil error so
// the projection aborts that file rather than silently dropping servers.
func TestMcpDeepKeys_Malformed(t *testing.T) {
	in := []byte(`{"mcpServers": this is not json}`)

	out, keys, err := mcpDeepKeys("mcp/bad.json", in)
	if err == nil {
		t.Fatalf("expected error on malformed JSON, got nil (out=%q keys=%v)", out, keys)
	}
	if out != nil || keys != nil {
		t.Errorf("on error want out==nil keys==nil, got out=%q keys=%v", out, keys)
	}
}

// TestClaudeCode_PassThrough_NoFieldRewrite_Conformance is the FMT-03-cut guard
// (VER-01, Phase 06). FMT-03 was CUT 2026-06-01 (REQUIREMENTS.md): the canonical
// plugin source is ALWAYS Claude-vanilla, so running a universal→claude
// rewrite (model-provider regex, tools array→capitalized-comma-string, the
// permissions→permissionMode 9-row ladder) would CORRUPT already-Claude input.
// This test projects a Claude-vanilla agent markdown — carrying a `model:` value,
// a `tools:` STRING (Claude's native comma-string form), and a `permissions` block
// — through the REAL route.Project engine and asserts the emitted Content is
// byte-identical to the source: NO model rewrite, NO tools transform, NO
// permissionMode mapping fired (the claude `agents/**/*` rule is MergeReplace with
// a nil Transform per the adapter table §claude-code: drops = NONE, pass-through).
func TestClaudeCode_PassThrough_NoFieldRewrite_Conformance(t *testing.T) {
	src := t.TempDir()
	// A Claude-vanilla agent: model set, tools as a STRING (not an array),
	// and a permissions block — exactly the fields FMT-03 would have rewritten.
	agent := "---\n" +
		"name: cave\n" +
		"model: claude-sonnet-4\n" +
		"tools: \"Read, Edit\"\n" +
		"permissions:\n" +
		"  edit: allow\n" +
		"  bash: ask\n" +
		"---\n" +
		"agent body prose\n"
	full := filepath.Join(src, "agents", "cave.md")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(full, []byte(agent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	rules := (&Adapter{}).ProjectionRules()
	pr, err := route.Project(rules, src, "")
	if err != nil {
		t.Fatalf("route.Project: %v", err)
	}

	var agentFW *adapter.FileWrite
	for i := range pr.FileWrites {
		if filepath.ToSlash(pr.FileWrites[i].Path) == ".claude/agents/cave.md" {
			agentFW = &pr.FileWrites[i]
		}
	}
	if agentFW == nil {
		t.Fatalf("no FileWrite for .claude/agents/cave.md; got %+v", pr.FileWrites)
	}
	// Byte-identical pass-through: FMT-03 cut means NO field rewrite at all.
	if string(agentFW.Content) != agent {
		t.Errorf("claude-vanilla agent was rewritten (FMT-03 must be CUT):\ngot:  %q\nwant: %q", agentFW.Content, agent)
	}
	if agentFW.Merge != adapter.MergeReplace {
		t.Errorf("agent Merge = %v, want MergeReplace (file-owned, no transform)", agentFW.Merge)
	}
	// Negative assertions: none of the universal→claude rewrite artifacts appear.
	if bytes.Contains(agentFW.Content, []byte("inherit")) {
		t.Errorf("model rewrite to \"inherit\" fired — FMT-03 model pipeline must be cut")
	}
	if bytes.Contains(agentFW.Content, []byte("permissionMode")) {
		t.Errorf("permissions→permissionMode ladder fired — FMT-03 must be cut")
	}
}

// An OAuth hydrate (empty credential) writes MCP entries with NO headers
// key at all: the tool must see no credential so it runs OAuth itself.
func TestRenderRuntime_EmptyCredentialWritesNoHeaders(t *testing.T) {
	a := &Adapter{}
	m := buildManifest()
	m.Environment = ""
	writes, err := a.RenderRuntime(adapter.WithCredential(context.Background(), ""), m, nil)
	if err != nil {
		t.Fatalf("RenderRuntime: %v", err)
	}
	if bytes.Contains(writes[0].Content, []byte(`"headers"`)) || bytes.Contains(writes[0].Content, []byte(`x-ach-key`)) {
		t.Errorf("credential-free render must carry no headers block; got:\n%s", writes[0].Content)
	}
}

// A person hydrate (helper base URL set) adds the .claude/settings.json
// model-endpoint wiring; without it (ek_) nothing beyond .mcp.json is written.
func TestRenderRuntime_HelperWiring(t *testing.T) {
	a := &Adapter{}
	m := buildManifest()

	writes, err := a.RenderRuntime(adapter.WithCredential(context.Background(), ""), m, nil)
	if err != nil || len(writes) != 1 {
		t.Fatalf("no helper: writes=%d err=%v", len(writes), err)
	}

	ctx := adapter.WithHelperBaseURL(adapter.WithCredential(context.Background(), ""), "https://ach.example.com")
	writes, err = a.RenderRuntime(ctx, m, nil)
	if err != nil || len(writes) != 2 {
		t.Fatalf("helper: writes=%d err=%v", len(writes), err)
	}
	w := writes[1]
	if w.Path != settingsJSONPath || w.Merge != adapter.MergeDeep {
		t.Fatalf("path=%q merge=%v", w.Path, w.Merge)
	}
	var got struct {
		APIKeyHelper string            `json:"apiKeyHelper"`
		Env          map[string]string `json:"env"`
	}
	if err := json.Unmarshal(w.Content, &got); err != nil {
		t.Fatal(err)
	}
	if got.APIKeyHelper != "ach-cli token" || got.Env["ANTHROPIC_BASE_URL"] != "https://ach.example.com" {
		t.Fatalf("settings: %s", w.Content)
	}
	if want := []string{"apiKeyHelper", "env.ANTHROPIC_BASE_URL"}; !reflect.DeepEqual(w.Keys, want) {
		t.Fatalf("keys=%v want %v", w.Keys, want)
	}
}

// --telemetry alone writes only the metrics export, in the user settings
// Claude Code reads it from; every key is tracked so uninstall prunes it.
func TestRenderRuntime_TelemetryWiring(t *testing.T) {
	ctx := adapter.WithTelemetryURL(adapter.WithCredential(context.Background(), ""), "https://ach.example.com/")
	writes, err := (&Adapter{}).RenderRuntime(ctx, buildManifest(), nil)
	if err != nil || len(writes) != 2 {
		t.Fatalf("writes=%d err=%v", len(writes), err)
	}
	w := writes[1]
	var got map[string]any
	if err := json.Unmarshal(w.Content, &got); err != nil {
		t.Fatal(err)
	}
	env, _ := got["env"].(map[string]any)
	if got["otelHeadersHelper"] != "ach-cli token -o headers" || got["apiKeyHelper"] != nil ||
		env["OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"] != "https://ach.example.com/otel/v1/metrics" ||
		env["CLAUDE_CODE_ENABLE_TELEMETRY"] != "1" || env["ANTHROPIC_BASE_URL"] != nil ||
		env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] != "delta" ||
		env["CLAUDE_CODE_OTEL_HEADERS_HELPER_DEBOUNCE_MS"] != "300000" {
		t.Fatalf("settings: %s", w.Content)
	}
	want := []string{"env.CLAUDE_CODE_ENABLE_TELEMETRY", "env.CLAUDE_CODE_OTEL_HEADERS_HELPER_DEBOUNCE_MS", "env.OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"env.OTEL_EXPORTER_OTLP_METRICS_PROTOCOL", "env.OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE",
		"env.OTEL_METRICS_EXPORTER",
		"env.OTEL_METRICS_INCLUDE_SESSION_ID", "otelHeadersHelper"}
	if !reflect.DeepEqual(w.Keys, want) {
		t.Fatalf("keys=%v want %v", w.Keys, want)
	}
}

// An OAuth session writes the command that prints the Authorization header.
func TestRenderRuntime_PersonalSessionWritesHeadersHelper(t *testing.T) {
	ctx := adapter.WithMCPToken(adapter.WithCredential(context.Background(), ""), "https://ach.example/")
	writes, err := (&Adapter{}).RenderRuntime(ctx, buildManifest(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]adapter.MCPServerEntry
	}
	if err := json.Unmarshal(writes[0].Content, &doc); err != nil || len(doc.MCPServers) == 0 {
		t.Fatalf("servers %v, error %v", doc.MCPServers, err)
	}
	for id, s := range doc.MCPServers {
		if s.HeadersHelper != "ach-cli token --url https://ach.example -o bearer" || s.Headers["x-ach-key"] != "" {
			t.Errorf("%s: %+v", id, s)
		}
	}
}
