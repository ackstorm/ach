// SPDX-License-Identifier: Apache-2.0

package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/route"
	"github.com/ackstorm/ach/internal/cli/manifest"
)

func TestOpencode_ID(t *testing.T) {
	a := &Adapter{}
	if got := a.ID(); got != "opencode" {
		t.Fatalf("ID() = %q, want %q", got, "opencode")
	}
}

func TestOpencode_Aliases_Empty(t *testing.T) {
	// Per CLI spec §7.2 row 4 (opencode), Aliases column is `—`. We
	// return an empty slice (length 0). The registry tolerates empty
	// alias lists.
	a := &Adapter{}
	got := a.Aliases()
	if len(got) != 0 {
		t.Errorf("Aliases() returned %d entries, want 0 (spec §7.2 opencode: `—`)", len(got))
	}
}

func TestOpencode_Detect_NoSignals_ZeroMatch(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	// Clobber HOME to a fresh dir so a real ~/.config/opencode/ on the test
	// machine cannot leak a global-mode signal (WR-06).
	t.Setenv("HOME", t.TempDir())
	got, err := a.Detect(tmp)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.ID != "" {
		t.Errorf("Detect(empty root) returned ID=%q, want empty", got.ID)
	}
	if got.Confidence != 0 {
		t.Errorf("Detect(empty root) returned Confidence=%v, want zero", got.Confidence)
	}
}

// TestOpencode_Detect_GlobalOnly_LowConfidence proves WR-06: in --global mode
// the caller passes root=$HOME, and a root-relative .config/opencode/ probe
// finds the XDG global install.
func TestOpencode_Detect_GlobalOnly_LowConfidence(t *testing.T) {
	a := &Adapter{}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	t.Setenv("HOME", home)

	got, err := a.Detect(home) // --global passes root=$HOME
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.ID != "opencode" {
		t.Errorf("global Detect ID=%q, want opencode", got.ID)
	}
	if got.Confidence != adapter.ConfidenceLow {
		t.Errorf("global Detect Confidence=%v, want ConfidenceLow", got.Confidence)
	}
}

func TestOpencode_Detect_ProjectScope_IgnoresHome(t *testing.T) {
	a := &Adapter{}
	project := t.TempDir()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	t.Setenv("HOME", home)

	got, err := a.Detect(project)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.ID != "" || got.Confidence != 0 {
		t.Errorf("project-scope Detect leaked $HOME: got ID=%q Confidence=%v, want zero-match", got.ID, got.Confidence)
	}
}

func TestOpencode_Detect_OneSignal_LowConfidence(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	t.Setenv("HOME", t.TempDir()) // isolate from a real ~/.config/opencode/ (WR-06)
	if err := os.MkdirAll(filepath.Join(tmp, ".opencode"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	got, err := a.Detect(tmp)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if got.ID != "opencode" {
		t.Errorf("Detect returned ID=%q, want %q", got.ID, "opencode")
	}
	if got.Confidence != adapter.ConfidenceLow {
		t.Errorf("Detect with 1 signal returned Confidence=%v, want ConfidenceLow", got.Confidence)
	}
	if len(got.Reasons) != 1 {
		t.Errorf("Detect with 1 signal returned %d Reasons, want 1", len(got.Reasons))
	}
}

func TestOpencode_Detect_TwoSignals_MediumConfidence(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	t.Setenv("HOME", t.TempDir()) // isolate from a real ~/.config/opencode/ (WR-06)
	if err := os.MkdirAll(filepath.Join(tmp, ".opencode"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".opencode", "opencode.json"), []byte("{}"), 0o644); err != nil {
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

func TestOpencode_Detect_AllSignals_HighConfidence(t *testing.T) {
	a := &Adapter{}
	tmp := t.TempDir()
	t.Setenv("HOME", t.TempDir()) // isolate from a real ~/.config/opencode/ (WR-06)
	if err := os.MkdirAll(filepath.Join(tmp, ".opencode", "plugins"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".opencode", "opencode.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "opencode.json"), []byte("{}"), 0o644); err != nil {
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
// A2A agent, each carrying an Endpoint URL. Same shape used by the
// claudecode adapter tests for cross-adapter symmetry.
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

func TestRenderRuntime_ConfigJsonShape(t *testing.T) {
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
	// Per CLI spec §7.2 row 4 + §7.4 opencode: runtime-config file is
	// `.opencode/opencode.json` (NOT `.opencode/config.json` which is
	// what the plan must_haves names — spec is authoritative per the
	// plan's <read_first> + <action> directives).
	if w.Path != ".opencode/opencode.json" {
		t.Errorf("FileWrite.Path = %q, want %q", w.Path, ".opencode/opencode.json")
	}
	if w.Merge != adapter.MergeDeep {
		t.Errorf("FileWrite.Merge = %v, want MergeDeep", w.Merge)
	}
	// The 2 MCP servers and the A2A agent's MCP face.
	if len(w.Keys) != 3 {
		t.Errorf("FileWrite.Keys count = %d, want 3", len(w.Keys))
	}

	// JSON round-trip: top-level `mcp` (NOT `mcpServers`) per spec §7.4
	// opencode row.
	var got struct {
		MCP struct {
			Servers map[string]struct {
				Type    string            `json:"type"`
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
			} `json:"servers"`
		} `json:"mcp"`
		A2AAgents map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"a2aAgents"`
	}
	if err := json.Unmarshal(w.Content, &got); err != nil {
		t.Fatalf("json.Unmarshal Content: %v", err)
	}
	if len(got.MCP.Servers) != 3 {
		t.Errorf("mcp.servers size = %d, want 3", len(got.MCP.Servers))
	}
	if a := got.MCP.Servers["a2a-demo-agent"]; a.Type != "remote" || a.URL != "http://localhost:8080/a2a/demo-agent/mcp" {
		t.Errorf("mcp[a2a-demo-agent] = %+v; want remote entry at /a2a/demo-agent/mcp", a)
	}
	if got.MCP.Servers["demo-mcp-jwt"].URL != "http://localhost:8080/mcp/demo-mcp-jwt" {
		t.Errorf("MCP url = %q, want endpoint from manifest", got.MCP.Servers["demo-mcp-jwt"].URL)
	}
	// OpenCode remote MCP uses type=="remote" (NOT "http").
	if got.MCP.Servers["demo-mcp-jwt"].Type != "remote" {
		t.Errorf("MCP type = %q, want remote", got.MCP.Servers["demo-mcp-jwt"].Type)
	}
	if len(got.A2AAgents) != 0 {
		t.Errorf("a2aAgents written = %v; no tool reads it, so hydrate writes none", got.A2AAgents)
	}

	// Verify contributed Keys are prefixed `mcp.` (NOT `mcpServers.` like
	// claudecode) — this is the inverse-merge path identifier and MUST
	// match the on-disk JSON structure.
	wantPrefixes := map[string]bool{
		"mcp.servers.demo-mcp-jwt":   false,
		"mcp.servers.demo-mcp-nojwt": false,
		"mcp.servers.a2a-demo-agent": false,
	}
	for _, k := range w.Keys {
		if _, ok := wantPrefixes[k]; ok {
			wantPrefixes[k] = true
		} else {
			t.Errorf("FileWrite.Keys[*] = %q, not in expected set", k)
		}
	}
	for k, seen := range wantPrefixes {
		if !seen {
			t.Errorf("FileWrite.Keys missing expected entry %q", k)
		}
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
	if !bytes.Contains(writes[0].Content, []byte(`"x-ach-environment": "demo"`)) {
		t.Errorf("rendered content missing x-ach-environment header; got:\n%s", string(writes[0].Content))
	}
}

func TestRenderRuntime_EmptyRuntime_EmitsEmptyMcp(t *testing.T) {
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
		MCP struct {
			Servers map[string]any `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(writes[0].Content, &got); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if len(got.MCP.Servers) != 0 {
		t.Errorf("empty runtime → mcp.servers should be empty, got %d entries", len(got.MCP.Servers))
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
	// and is itself in the opencode package — so init() has fired by
	// the time this test runs.
	got, ok := adapter.Lookup("opencode")
	if !ok {
		t.Fatal("adapter.Lookup(\"opencode\") returned false; init() did not register")
	}
	if got.ID() != "opencode" {
		t.Errorf("Lookup returned adapter with ID %q, want %q", got.ID(), "opencode")
	}

	// Case-insensitive lookup of the canonical ID.
	if _, ok := adapter.Lookup("OPENCODE"); !ok {
		t.Error("adapter.Lookup(\"OPENCODE\") returned false; case-insensitive lookup missed")
	}

	// ADAPT-01 closed-set assertion: each Go test binary compiles
	// with only its package's transitive imports, so the opencode
	// test binary sees only opencode's init() side-effect — Iter()
	// length is exactly 1 here. The full closed-set
	// assertion belongs to
	// W3-05 cobra wiring, where every adapter is blank-imported under a
	// single compilation unit. From this test we only assert the
	// per-plan invariant: the opencode adapter IS in the registry
	// after import, and Iter() contains it.
	all := adapter.Iter()
	if len(all) < 1 {
		t.Errorf("adapter.Iter() len = %d, want >= 1 (opencode)", len(all))
	}
	seenIDs := make(map[string]bool, len(all))
	for _, a := range all {
		seenIDs[a.ID()] = true
	}
	if !seenIDs["opencode"] {
		t.Error("adapter.Iter() does not include opencode")
	}
}

// TestProjectionRules_RoutesAndDrops exercises the real route.Project engine
// over a plugin tree containing every opencode-routed kind (commands/agents/
// skills/mcp) PLUS the dropped kinds (rules/, AGENTS.md) (ROUTE-04, D-18/D-19).
// It asserts: the three file kinds route to the PLURAL .opencode/<kind>/ dirs,
// mcp/ collapses onto .opencode/opencode.json, and both rules + AGENTS.md land
// in the dropped set exactly once.
func TestProjectionRules_RoutesAndDrops(t *testing.T) {
	src := t.TempDir()
	mustWrite := func(rel, body string) {
		full := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir for %q: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatalf("write %q: %v", rel, err)
		}
	}
	mustWrite("commands/grunt.md", "# grunt\n")
	mustWrite("agents/cave.md", "---\nname: cave\n---\nhello\n")
	mustWrite("skills/fire/skill.md", "# fire\n")
	mustWrite("mcp/servers.json", `{"mcpServers":{"svc":{"type":"http","url":"https://svc"}}}`)
	// Dropped-by-omission kinds.
	mustWrite("rules/no.md", "# rule\n")
	mustWrite("AGENTS.md", "# agents prose\n")

	rules := (&Adapter{}).ProjectionRules()
	pr, err := route.Project(rules, src, "")
	if err != nil {
		t.Fatalf("route.Project returned error: %v", err)
	}

	// rules + AGENTS.md must be dropped (exactly once each).
	wantDropped := map[string]int{"rules": 0, "AGENTS.md": 0}
	for _, d := range pr.Dropped {
		if _, ok := wantDropped[d]; ok {
			wantDropped[d]++
		}
	}
	for kind, n := range wantDropped {
		if n != 1 {
			t.Errorf("dropped count for %q = %d, want 1 (dropped=%v)", kind, n, pr.Dropped)
		}
	}

	// Kept kinds must route to the PLURAL .opencode/<kind>/ dirs (+ the N→1
	// mcp collapse onto opencode.json).
	wantPaths := map[string]bool{
		".opencode/commands/grunt.md":  false,
		".opencode/agents/cave.md":     false,
		".agents/skills/fire/skill.md": false,
		".opencode/opencode.json":      false,
	}
	for _, w := range pr.FileWrites {
		p := filepath.ToSlash(w.Path)
		if strings.HasPrefix(p, ".opencode/prompts/") {
			t.Errorf("FileWrite targets a .opencode/prompts/ path %q; prompts/ has no opencode rule", w.Path)
		}
		if _, ok := wantPaths[p]; ok {
			wantPaths[p] = true
		}
	}
	for p, seen := range wantPaths {
		if !seen {
			t.Errorf("expected a FileWrite for %q, got %d writes: %+v", p, len(pr.FileWrites), pr.FileWrites)
		}
	}
}

// --- Task 2: opencodeAgentTools (FMT-04, D-20) -------------------------------

// TestOpencodeAgentTools_ToolsArrayToObject: a tools array becomes a
// {name: true} object; model is preserved verbatim (NO provider/model rewrite);
// the body is intact; output stays markdown (opens with "---").
func TestOpencodeAgentTools_ToolsArrayToObject(t *testing.T) {
	in := []byte("---\ntools:\n  - read\n  - write\nmodel: anthropic/claude\n---\nB")
	out, keys, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	if keys != nil {
		t.Errorf("keys = %v, want nil (MergeReplace, file-owned)", keys)
	}
	s := string(out)
	if !strings.HasPrefix(s, "---\n") {
		t.Errorf("output does not open with frontmatter fence:\n%s", s)
	}
	// tools must now be a nested mapping read: true / write: true.
	if !strings.Contains(s, "tools:\n") {
		t.Errorf("tools not emitted as a block mapping:\n%s", s)
	}
	if !strings.Contains(s, `"read": true`) || !strings.Contains(s, `"write": true`) {
		t.Errorf("tools array not converted to {name:true} object:\n%s", s)
	}
	if strings.Contains(s, "- read") || strings.Contains(s, "- write") {
		t.Errorf("tools still emitted as a sequence:\n%s", s)
	}
	// model preserved verbatim (no provider/model rewrite).
	if !strings.Contains(s, `model: "anthropic/claude"`) {
		t.Errorf("model not preserved verbatim:\n%s", s)
	}
	// body intact.
	if !strings.HasSuffix(s, "---\nB") {
		t.Errorf("body not preserved (want trailing '---\\nB'):\n%s", s)
	}
}

// TestOpencodeAgentTools_ToolsStringToObject proves the Claude comma-separated
// string form (tools: "Read, Write, Bash") is split + coerced to {name:true},
// the shape upstream feature-dev agents ship (anthropics/claude-plugins-official).
// Tool NAMES are lowercased to match opencode's lowercase tool registry
// (a PascalCase "Read" would not resolve in opencode).
func TestOpencodeAgentTools_ToolsStringToObject(t *testing.T) {
	in := []byte("---\ntools: Read, Write , Bash\nmodel: anthropic/claude\n---\nB")
	out, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	s := string(out)
	for _, want := range []string{`"read": true`, `"write": true`, `"bash": true`} {
		if !strings.Contains(s, want) {
			t.Errorf("string tools not split/lowercased/coerced (missing %s):\n%s", want, s)
		}
	}
	for _, unwanted := range []string{`"Read"`, `"Write"`, `"Bash"`} {
		if strings.Contains(s, unwanted) {
			t.Errorf("tool name not lowercased (found %s):\n%s", unwanted, s)
		}
	}
	if strings.Contains(s, "Read, Write") {
		t.Errorf("tools still emitted as a raw string:\n%s", s)
	}
}

// TestOpencodeAgentTools_ToolNameNormalization pins the opencode tool-name
// rules: lowercase, the three renames (AskUserQuestion→question,
// NotebookEdit→notebook, ExitPlanMode→exitplan), a "Bash(git *)" restriction
// stripped to its base tool, and an mcp__ id left untouched.
func TestOpencodeAgentTools_ToolNameNormalization(t *testing.T) {
	in := []byte("---\ntools:\n" +
		"  - AskUserQuestion\n" +
		"  - NotebookEdit\n" +
		"  - ExitPlanMode\n" +
		"  - Bash(git *)\n" +
		"  - mcp__linear__create_issue\n" +
		"---\nbody\n")
	out, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	s := string(out)
	for _, want := range []string{
		`"question": true`,
		`"notebook": true`,
		`"exitplan": true`,
		`"bash": true`,
		`"mcp__linear__create_issue": true`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing normalized tool %s:\n%s", want, s)
		}
	}
	for _, unwanted := range []string{"AskUserQuestion", "NotebookEdit", "ExitPlanMode", `"bash(git`} {
		if strings.Contains(s, unwanted) {
			t.Errorf("un-normalized tool name leaked (%s):\n%s", unwanted, s)
		}
	}
}

// TestOpencodeAgentTools_ToolsStringIsIdempotent proves a second pass over the
// converted output (now an object) stays byte-identical (FMT-05).
func TestOpencodeAgentTools_ToolsStringIsIdempotent(t *testing.T) {
	in := []byte("---\ntools: Read, Write\n---\nB")
	first, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("first pass: %v", err)
	}
	second, _, err := opencodeAgentTools("agents/x.md", first)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if string(first) != string(second) {
		t.Errorf("not idempotent:\nfirst=%q\nsecond=%q", first, second)
	}
}

// TestOpencodeAgentTools_PreservesClaudeExtras: claude-only frontmatter keys
// (skills, hooks, disallowedTools) survive the re-encode.
func TestOpencodeAgentTools_PreservesClaudeExtras(t *testing.T) {
	in := []byte("---\n" +
		"tools:\n  - read\n" +
		"skills:\n  - alpha\n" +
		"hooks:\n  - preflight\n" +
		"disallowedTools:\n  - delete\n" +
		"---\nbody\n")
	out, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	s := string(out)
	for _, k := range []string{"skills:", "hooks:", "disallowedTools:"} {
		if !strings.Contains(s, k) {
			t.Errorf("claude-extra key %q dropped:\n%s", k, s)
		}
	}
	for _, v := range []string{`"alpha"`, `"preflight"`, `"delete"`} {
		if !strings.Contains(s, v) {
			t.Errorf("claude-extra value %q dropped:\n%s", v, s)
		}
	}
}

// TestOpencodeAgentTools_NoToolsKey: when tools is absent the doc is re-encoded
// (sorted) but no tools field is invented.
func TestOpencodeAgentTools_NoToolsKey(t *testing.T) {
	in := []byte("---\nmodel: anthropic/claude\nname: cave\n---\nbody\n")
	out, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	s := string(out)
	if strings.Contains(s, "tools") {
		t.Errorf("tools field invented when source had none:\n%s", s)
	}
	if !strings.Contains(s, `model: "anthropic/claude"`) || !strings.Contains(s, `name: "cave"`) {
		t.Errorf("non-tools keys not preserved:\n%s", s)
	}
}

// TestOpencodeAgentTools_NoFrontmatter: a body with no frontmatter passes
// through unharmed (no fence invented).
func TestOpencodeAgentTools_NoFrontmatter(t *testing.T) {
	in := []byte("# just a heading\nno frontmatter here\n")
	out, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Errorf("no-frontmatter input mutated:\ngot:  %q\nwant: %q", out, in)
	}
}

// TestOpencodeAgentTools_Idempotent (FMT-05): a second call on the FIRST call's
// output yields byte-identical output.
func TestOpencodeAgentTools_Idempotent(t *testing.T) {
	in := []byte("---\ntools:\n  - write\n  - read\nmodel: anthropic/claude\n---\nB")
	out1, _, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	out2, _, err := opencodeAgentTools("agents/x.md", out1)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !bytes.Equal(out1, out2) {
		t.Errorf("not byte-identical on re-run (FMT-05):\nfirst:  %q\nsecond: %q", out1, out2)
	}
}

// --- Task 2: opencodeMCPConvert (D-21) ---------------------------------------
//
// opencode validates each MCP entry against a CLOSED local|remote schema and
// aborts the whole config on a mismatch (real ConfigInvalidError, opencode
// 1.16.0). So the transform must CONVERT each entry's shape, not just rename the
// top key. Schema: https://opencode.ai/docs/mcp-servers/.

// TestOpencodeMCPConvert_RemoteShape: a streamable-http/url entry → opencode
// remote {type:"remote", url, headers}. The type is normalized
// (streamable-http is NOT a valid opencode type).
func TestOpencodeMCPConvert_RemoteShape(t *testing.T) {
	in := []byte(`{"mcpServers":{"cal":{"type":"streamable-http","url":"https://mcp/cal",` +
		`"description":"x","headers":{"x-key":"${LITELLM_API_KEY}"}}}}`)
	out, keys, err := opencodeMCPConvert("mcp/servers.json", in)
	if err != nil {
		t.Fatalf("opencodeMCPConvert: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if _, ok := got["mcpServers"]; ok {
		t.Errorf("top key 'mcpServers' must be renamed away:\n%s", out)
	}
	cal, _ := got["mcp"].(map[string]any)["servers"].(map[string]any)["cal"].(map[string]any)
	if cal["type"] != "remote" {
		t.Errorf("type = %v, want \"remote\" (streamable-http is invalid for opencode):\n%s", cal["type"], out)
	}
	if _, has := cal["enabled"]; has {
		t.Errorf("enabled must not be emitted:\n%s", out)
	}
	if cal["url"] != "https://mcp/cal" {
		t.Errorf("url not preserved: %v", cal["url"])
	}
	if _, ok := cal["description"]; ok {
		t.Errorf("non-schema field 'description' must be dropped:\n%s", out)
	}
	// Auth header env-var ref is rewritten to opencode's `{env:VAR}` form —
	// opencode does NOT understand the universal `${VAR}` (verified vs 1.16.0),
	// so a verbatim `${LITELLM_API_KEY}` would reach it un-interpolated and auth
	// would fail. ACH rewrites only the wrapper, never reads the secret.
	if !bytes.Contains(out, []byte(`{env:LITELLM_API_KEY}`)) {
		t.Errorf("auth header ${VAR} not rewritten to {env:VAR}:\n%s", out)
	}
	if bytes.Contains(out, []byte(`${LITELLM_API_KEY}`)) {
		t.Errorf("universal ${VAR} form must not survive for opencode:\n%s", out)
	}
	if !reflect.DeepEqual(keys, []string{"mcp.servers.cal"}) {
		t.Errorf("keys = %v, want [mcp.servers.cal]", keys)
	}
}

// TestConvertEnvVarSyntax: universal `${VAR}` → opencode `{env:VAR}`. opencode
// has no `${VAR}` support, so every ref in an MCP header/environment value is
// rewritten. Multiple refs convert independently; surrounding text is preserved;
// an already-`{env:VAR}` value is untouched (idempotent); `${VAR:-default}` is
// left verbatim (opencode has no default syntax to map it to).
func TestConvertEnvVarSyntax(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Bearer ${LITELLM_API_KEY}", "Bearer {env:LITELLM_API_KEY}"},
		{"${A}", "{env:A}"},
		{"Bearer ${A}${B}", "Bearer {env:A}{env:B}"},   // multiple, independent
		{"plain-literal-token", "plain-literal-token"}, // no placeholder
		{"Bearer {env:A}", "Bearer {env:A}"},           // already converted (idempotent)
		{"${VAR:-default}", "${VAR:-default}"},         // defaults unsupported → verbatim
		{"$NOT_BRACED", "$NOT_BRACED"},                 // non-braced $ untouched
	}
	for _, tc := range cases {
		if got := convertEnvVarSyntax(tc.in); got != tc.want {
			t.Errorf("convertEnvVarSyntax(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
	// idempotent: convert(convert(x)) == convert(x)
	once := convertEnvVarSyntax("Bearer ${A}${B}")
	if twice := convertEnvVarSyntax(once); twice != once {
		t.Errorf("not idempotent: %q -> %q", once, twice)
	}
}

// TestOpencodeMCPConvert_LocalEnvVarRewrite: a stdio entry's `environment`
// values get the same `${VAR}` → `{env:VAR}` rewrite as remote headers.
func TestOpencodeMCPConvert_LocalEnvVarRewrite(t *testing.T) {
	in := []byte(`{"mcpServers":{"x":{"command":"x","env":{"TOK":"${SECRET}"}}}}`)
	out, _, err := opencodeMCPConvert("mcp/x.json", in)
	if err != nil {
		t.Fatalf("opencodeMCPConvert: %v", err)
	}
	if !bytes.Contains(out, []byte(`{env:SECRET}`)) || bytes.Contains(out, []byte(`${SECRET}`)) {
		t.Errorf("environment ${VAR} not rewritten to {env:VAR}:\n%s", out)
	}
}

// TestOpencodeMCPConvert_LocalShape: a stdio {command, args, env} entry →
// opencode local {type:"local", command:[cmd,...args], environment}. command MUST be an array (opencode rejects a bare string).
func TestOpencodeMCPConvert_LocalShape(t *testing.T) {
	in := []byte(`{"mcpServers":{"ccplugin":{"command":"ccplugin","args":["mcp"],` +
		`"env":{"TOK":"abc"}}}}`)
	out, _, err := opencodeMCPConvert("mcp/x.json", in)
	if err != nil {
		t.Fatalf("opencodeMCPConvert: %v", err)
	}
	cc, _ := mustJSON(t, out)["mcp"].(map[string]any)["servers"].(map[string]any)["ccplugin"].(map[string]any)
	if cc["type"] != "local" {
		t.Errorf("type = %v, want \"local\":\n%s", cc["type"], out)
	}
	if _, has := cc["enabled"]; has {
		t.Errorf("enabled must not be emitted:\n%s", out)
	}
	cmd, ok := cc["command"].([]any)
	if !ok || len(cmd) != 2 || cmd[0] != "ccplugin" || cmd[1] != "mcp" {
		t.Errorf("command not merged to array [ccplugin mcp]: %#v\n%s", cc["command"], out)
	}
	env, ok := cc["environment"].(map[string]any)
	if !ok || env["TOK"] != "abc" {
		t.Errorf("env not renamed to 'environment': %#v\n%s", cc["environment"], out)
	}
	if _, ok := cc["args"]; ok {
		t.Errorf("'args' must be folded into command, not emitted:\n%s", out)
	}
}

// TestOpencodeMCPConvert_MultipleServersSortedKeys: keys are sorted mcp.servers.<id>.
func TestOpencodeMCPConvert_MultipleServersSortedKeys(t *testing.T) {
	in := []byte(`{"mcpServers":{"b":{"url":"https://b"},"a":{"url":"https://a"}}}`)
	_, keys, err := opencodeMCPConvert("mcp/x.json", in)
	if err != nil {
		t.Fatalf("opencodeMCPConvert: %v", err)
	}
	if !reflect.DeepEqual(keys, []string{"mcp.servers.a", "mcp.servers.b"}) {
		t.Errorf("keys = %v, want sorted [mcp.servers.a mcp.servers.b]", keys)
	}
}

// TestOpencodeMCPConvert_Idempotent (FMT-05): re-running on converted output
// (already in opencode shape — type:remote/local, command array) is stable.
func TestOpencodeMCPConvert_Idempotent(t *testing.T) {
	in := []byte(`{"mcpServers":{"r":{"url":"https://r"},` +
		`"l":{"command":"x","args":["y"],"env":{"K":"v"}}}}`)
	out1, _, err := opencodeMCPConvert("mcp/x.json", in)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	out2, _, err := opencodeMCPConvert("mcp/x.json", out1)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !bytes.Equal(out1, out2) {
		t.Errorf("not byte-identical on re-run (FMT-05):\nfirst:  %q\nsecond: %q", out1, out2)
	}
}

// TestOpencodeMCPConvert_Malformed: invalid JSON returns a non-nil error so the
// projection aborts that file rather than emitting a half-parsed doc.
func TestOpencodeMCPConvert_Malformed(t *testing.T) {
	in := []byte(`{"mcpServers": this is not json}`)
	out, keys, err := opencodeMCPConvert("mcp/bad.json", in)
	if err == nil {
		t.Fatalf("expected error on malformed JSON, got nil (out=%q keys=%v)", out, keys)
	}
	if out != nil || keys != nil {
		t.Errorf("on error want out==nil keys==nil, got out=%q keys=%v", out, keys)
	}
}

// mustJSON unmarshals out into a map or fails the test.
func mustJSON(t *testing.T, out []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	return m
}

// ----------------------------------------------------------------------------
// VER-01 conformance gap-fill (Phase 06): pin every literal opencode rule from
// the adapter table §opencode 2a/2b in single greppable assertions so the
// spec doc and the opencodeAgentTools / opencodeMCPRename ports cannot drift
// apart. These overlap intentionally with the FMT-04/D-21 cases above (audit,
// not duplication).
// ----------------------------------------------------------------------------

// TestOpencodeAgentTools_Conformance pins the adapter table §opencode 2a:
// tools[] → {name:true} object; model passes through verbatim (NO rewrite);
// claude-extras (skills/hooks/disallowedTools) preserved; output stays markdown.
func TestOpencodeAgentTools_Conformance(t *testing.T) {
	in := []byte("---\n" +
		"tools:\n  - read\n  - write\n" +
		"model: anthropic/claude\n" +
		"permissions:\n  bash: ask\n" +
		"skills:\n  - alpha\n" +
		"hooks:\n  - preflight\n" +
		"disallowedTools:\n  - delete\n" +
		"---\nbody")
	out, keys, err := opencodeAgentTools("agents/x.md", in)
	if err != nil {
		t.Fatalf("opencodeAgentTools: %v", err)
	}
	if keys != nil {
		t.Errorf("keys = %v, want nil (MergeReplace, file-owned)", keys)
	}
	s := string(out)
	// Output stays markdown+frontmatter (NOT JSON).
	if !strings.HasPrefix(s, "---\n") {
		t.Errorf("output does not open with a frontmatter fence:\n%s", s)
	}
	// tools[] → {name:true} object.
	if !strings.Contains(s, `"read": true`) || !strings.Contains(s, `"write": true`) {
		t.Errorf("tools array not converted to {name:true} object:\n%s", s)
	}
	if strings.Contains(s, "- read") || strings.Contains(s, "- write") {
		t.Errorf("tools still emitted as a sequence:\n%s", s)
	}
	// model + permissions pass through as-is (NO provider/model rewrite).
	if !strings.Contains(s, `model: "anthropic/claude"`) {
		t.Errorf("model not preserved verbatim:\n%s", s)
	}
	if !strings.Contains(s, "permissions:") {
		t.Errorf("permissions not preserved:\n%s", s)
	}
	// claude-extras preserved.
	for _, k := range []string{"skills:", "hooks:", "disallowedTools:"} {
		if !strings.Contains(s, k) {
			t.Errorf("claude-extra key %q dropped:\n%s", k, s)
		}
	}
}

// TestOpencodeMCPConvert_NoHeaderSurgery pins the opencode/codex distinction:
// opencode keeps the Bearer ${env:X} header verbatim on the converted remote
// entry (NOT lifted to bearer_token_env_var / env_http_headers like codex).
func TestOpencodeMCPConvert_NoHeaderSurgery(t *testing.T) {
	in := []byte(`{"mcpServers":{"svc":{"type":"http","url":"https://svc",` +
		`"headers":{"Authorization":"Bearer ${env:X}"}}}}`)
	out, keys, err := opencodeMCPConvert("mcp/x.json", in)
	if err != nil {
		t.Fatalf("opencodeMCPConvert: %v", err)
	}
	if !reflect.DeepEqual(keys, []string{"mcp.servers.svc"}) {
		t.Errorf("keys = %v, want [mcp.servers.svc]", keys)
	}
	svc, _ := mustJSON(t, out)["mcp"].(map[string]any)["servers"].(map[string]any)["svc"].(map[string]any)
	if svc["type"] != "remote" {
		t.Errorf("type = %v, want remote:\n%s", svc["type"], out)
	}
	// The Bearer ${env:X} literal survives verbatim (no codex-style surgery).
	if !bytes.Contains(out, []byte(`Bearer ${env:X}`)) {
		t.Errorf("Bearer ${env:X} literal not preserved verbatim:\n%s", out)
	}
	if bytes.Contains(out, []byte("bearer_token_env_var")) || bytes.Contains(out, []byte("env_http_headers")) {
		t.Errorf("codex-style header surgery leaked into opencode output:\n%s", out)
	}
}

// --- opencode command frontmatter transform ---------------------------------

// parseFM is a test helper: split the emitted doc and yaml.Unmarshal its
// frontmatter, failing the test if the frontmatter is not valid YAML. Returns
// the decoded map (nil when the doc carries no frontmatter) and the body.
func parseFM(t *testing.T, out []byte) (map[string]any, string) {
	t.Helper()
	fm, body, found := route.SplitFrontmatter(out)
	if !found {
		return nil, string(out)
	}
	var m map[string]any
	if err := yaml.Unmarshal(fm, &m); err != nil {
		t.Fatalf("emitted frontmatter is not valid YAML: %v\n%s", err, out)
	}
	return m, string(body)
}

// TestOpencodeCommandFrontmatter_DropsClaudeKeys is the core regression for the
// opencode load failure: a real claude command (with the invalid-YAML
// argument-hint value) must come out as VALID YAML carrying only opencode's
// recognized keys, with the prompt body intact.
func TestOpencodeCommandFrontmatter_DropsClaudeKeys(t *testing.T) {
	in := []byte("---\n" +
		"name: ackstorm:git:branch\n" +
		"description: Create a new feature branch following ACKstorm naming conventions\n" +
		"argument-hint: [type] [description]\n" +
		"allowed-tools: Bash(git status:*), Bash(git branch:*)\n" +
		"---\n# Create Feature Branch\n\nUse $ARGUMENTS to name it.\n")

	out, keys, err := opencodeCommandFrontmatter("commands/branch.md", in)
	if err != nil {
		t.Fatalf("opencodeCommandFrontmatter: %v", err)
	}
	if keys != nil {
		t.Errorf("keys = %v, want nil (MergeReplace, file-owned)", keys)
	}

	m, body := parseFM(t, out) // fails if output is not valid YAML — THE fix
	if _, ok := m["description"]; !ok {
		t.Errorf("description dropped; got %v", m)
	}
	for _, drop := range []string{"name", "argument-hint", "allowed-tools"} {
		if _, ok := m[drop]; ok {
			t.Errorf("claude-only key %q leaked into opencode command frontmatter: %v", drop, m)
		}
	}
	if !strings.Contains(body, "$ARGUMENTS") {
		t.Errorf("command body not preserved: %q", body)
	}
}

// TestOpencodeCommandFrontmatter_NoFrontmatter_Passthrough: a body-only command
// passes through byte-for-byte (no fence invented).
func TestOpencodeCommandFrontmatter_NoFrontmatter_Passthrough(t *testing.T) {
	in := []byte("# just a body\nrun $ARGUMENTS\n")
	out, _, err := opencodeCommandFrontmatter("commands/x.md", in)
	if err != nil {
		t.Fatalf("opencodeCommandFrontmatter: %v", err)
	}
	if !bytes.Equal(out, in) {
		t.Errorf("frontmatter-less command not passed through:\n%s", out)
	}
}

// TestOpencodeCommandFrontmatter_OnlyClaudeKeys_DropsFrontmatter: when nothing
// opencode recognizes survives, the frontmatter is dropped and only the body
// remains (a valid opencode command — the body is the template).
func TestOpencodeCommandFrontmatter_OnlyClaudeKeys_DropsFrontmatter(t *testing.T) {
	in := []byte("---\nname: x\nargument-hint: [a] [b]\n---\nbody $1\n")
	out, _, err := opencodeCommandFrontmatter("commands/x.md", in)
	if err != nil {
		t.Fatalf("opencodeCommandFrontmatter: %v", err)
	}
	if strings.Contains(string(out), "---") {
		t.Errorf("expected frontmatter dropped, got:\n%s", out)
	}
	if !strings.Contains(string(out), "body $1") {
		t.Errorf("body lost:\n%s", out)
	}
}

// TestOpencodeCommandFrontmatter_ModelForm: a provider/model is kept; a claude
// shorthand is dropped (opencode cannot resolve it).
func TestOpencodeCommandFrontmatter_ModelForm(t *testing.T) {
	kept, _, err := opencodeCommandFrontmatter("commands/a.md",
		[]byte("---\ndescription: d\nmodel: anthropic/claude-sonnet-4\n---\nB"))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := parseFM(t, kept); m["model"] != "anthropic/claude-sonnet-4" {
		t.Errorf("provider/model not kept; got %v", m["model"])
	}
	dropped, _, err := opencodeCommandFrontmatter("commands/b.md",
		[]byte("---\ndescription: d\nmodel: sonnet\n---\nB"))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := parseFM(t, dropped); m["model"] != nil {
		t.Errorf("claude-shorthand model not dropped; got %v", m["model"])
	}
}

// --- opencode agent color / model normalization -----------------------------

// TestOpencodeAgentTools_ColorNormalized: claude color names map to hex, hex and
// theme values pass through, and an unknown color is dropped (cosmetic).
func TestOpencodeAgentTools_ColorNormalized(t *testing.T) {
	cases := []struct {
		in      string
		wantKey bool
		wantVal string
	}{
		{"purple", true, "#9b59b6"},
		{"#FF5733", true, "#FF5733"},
		{"accent", true, "accent"},
		{"chartreuse", false, ""}, // unknown → dropped
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			in := []byte("---\ncolor: \"" + c.in + "\"\ndescription: d\n---\nbody\n")
			out, _, err := opencodeAgentTools("agents/x.md", in)
			if err != nil {
				t.Fatalf("opencodeAgentTools: %v", err)
			}
			m, _ := parseFM(t, out)
			got, ok := m["color"]
			if ok != c.wantKey {
				t.Fatalf("color present=%v, want %v (color=%v)", ok, c.wantKey, got)
			}
			if c.wantKey && got != c.wantVal {
				t.Errorf("color = %v, want %q", got, c.wantVal)
			}
		})
	}
}

// TestOpencodeAgentTools_ModelShorthandDropped: a claude shorthand model is
// dropped; a provider/model value is preserved.
func TestOpencodeAgentTools_ModelShorthandDropped(t *testing.T) {
	out, _, err := opencodeAgentTools("agents/x.md",
		[]byte("---\nmodel: sonnet\ndescription: d\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := parseFM(t, out); m["model"] != nil {
		t.Errorf("shorthand model not dropped; got %v", m["model"])
	}

	out2, _, err := opencodeAgentTools("agents/y.md",
		[]byte("---\nmodel: anthropic/claude-sonnet-4\ndescription: d\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := parseFM(t, out2); m["model"] != "anthropic/claude-sonnet-4" {
		t.Errorf("provider/model not kept; got %v", m["model"])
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

func TestOpencode_RenderRuntime_V2Shape(t *testing.T) {
	m := &manifest.Manifest{
		Environment: "dev",
		Runtime:     &manifest.RuntimeBlock{MCPServers: []manifest.ContentRef{{ID: "mcp-echo", Endpoint: "https://ach.example/mcp/mcp-echo"}}},
	}
	fws, err := (&Adapter{}).RenderRuntime(adapter.WithCredential(context.Background(), "ek-test"), m, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "mcp": {
    "servers": {
      "mcp-echo": {
        "type": "remote",
        "url": "https://ach.example/mcp/mcp-echo",
        "headers": {
          "x-ach-environment": "dev",
          "x-ach-key": "ek-test"
        }
      }
    }
  }
}
`
	if string(fws[0].Content) != want {
		t.Fatalf("content:\n%s", fws[0].Content)
	}
	if len(fws[0].Keys) != 1 || fws[0].Keys[0] != "mcp.servers.mcp-echo" {
		t.Fatalf("keys: %v", fws[0].Keys)
	}
}

func TestOpencodeMCPConvert_V2Shape(t *testing.T) {
	in := []byte(`{"mcpServers":{
		"remote":{"type":"http","url":"https://x/mcp","headers":{"Authorization":"Bearer ${TOKEN}"}},
		"off":{"url":"https://y/mcp","enabled":false},
		"local":{"command":"npx","args":["-y","srv"],"env":{"K":"${V}"}}}}`)
	out, keys, err := opencodeMCPConvert("mcp/x.json", in)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCP struct {
			Servers map[string]map[string]any `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	s := doc.MCP.Servers
	if s["remote"]["type"] != "remote" || s["remote"]["headers"].(map[string]any)["Authorization"] != "Bearer {env:TOKEN}" {
		t.Fatalf("remote: %v", s["remote"])
	}
	if _, has := s["remote"]["enabled"]; has {
		t.Fatalf("enabled must not be emitted: %v", s["remote"])
	}
	if s["off"]["disabled"] != true {
		t.Fatalf("off: %v", s["off"])
	}
	if s["local"]["type"] != "local" || len(s["local"]["command"].([]any)) != 3 {
		t.Fatalf("local: %v", s["local"])
	}
	want := []string{"mcp.servers.local", "mcp.servers.off", "mcp.servers.remote"}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys: %v", keys)
	}
	out2, _, err := opencodeMCPConvert("mcp/x.json", out)
	if err != nil || !bytes.Equal(out, out2) {
		t.Fatalf("not idempotent: %v\n%s", err, out2)
	}
}

// An OAuth session writes one identity per Environment and names it on every
// server and agent; no token reaches the file.
func TestRenderRuntime_PersonalSessionWritesIdentity(t *testing.T) {
	m := &manifest.Manifest{Environment: "dev", Runtime: &manifest.RuntimeBlock{
		MCPServers: []manifest.ContentRef{{ID: "echo", Endpoint: "https://ach.example/mcp/echo"}}}}
	ctx := adapter.WithMCPToken(adapter.WithCredential(context.Background(), ""), "https://ach.example/")
	fws, err := (&Adapter{}).RenderRuntime(ctx, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "identities": {
    "ach-dev": {
      "type": "command",
      "name": "ACH",
      "command": [
        "ach-cli",
        "token",
        "--url",
        "https://ach.example",
        "-o",
        "json"
      ]
    }
  },
  "mcp": {
    "servers": {
      "echo": {
        "type": "remote",
        "url": "https://ach.example/mcp/echo",
        "headers": {
          "x-ach-environment": "dev"
        },
        "identity": "ach-dev"
      }
    }
  }
}
`
	if string(fws[0].Content) != want {
		t.Fatalf("content:\n%s", fws[0].Content)
	}
	if got := strings.Join(fws[0].Keys, " "); got != "identities.ach-dev mcp.servers.echo" {
		t.Fatalf("keys: %s", got)
	}
	m.Runtime.MCPServers = nil
	if fws, err = (&Adapter{}).RenderRuntime(ctx, m, nil); err != nil || len(fws[0].Keys) != 0 {
		t.Fatalf("no servers: keys %v, error %v", fws[0].Keys, err)
	}
}
