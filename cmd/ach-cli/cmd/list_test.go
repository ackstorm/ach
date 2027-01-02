// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/render"
	"github.com/ackstorm/ach/internal/cli/state"
)

// writeListState writes a state file under the per-environment
// <dir>/.ach/<environment>/state-claude-code.json layout (env parsed from the body) and
// returns the workspace dir. body is the raw JSON document.
func writeListState(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	var meta struct {
		Environment string `json:"environment"`
	}
	if err := json.Unmarshal([]byte(body), &meta); err != nil || meta.Environment == "" {
		t.Fatalf("writeListState: body must carry a non-empty environment field: %v", err)
	}
	achDir := filepath.Join(dir, ".ach", meta.Environment)
	if err := os.MkdirAll(achDir, 0o755); err != nil {
		t.Fatalf("mkdir .ach/%s: %v", meta.Environment, err)
	}
	if err := os.WriteFile(filepath.Join(achDir, "state-claude-code.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
	return dir
}

// testHome is the home folder of a status test, under its workspace, so the
// global Environments it sees are the ones the test wrote there.
const testHome = ".home"

// executeList runs newEnvStatusCmd against a fixed workspace cwd (via the
// listWorkspaceCwd seam) and returns stdout, exit code, raw error.
func executeList(t *testing.T, workspaceCwd string, args ...string) (string, exit.Code, error) {
	t.Helper()
	prev := listWorkspaceCwd
	listWorkspaceCwd = func() (string, error) { return workspaceCwd, nil }
	t.Cleanup(func() { listWorkspaceCwd = prev })
	t.Setenv("HOME", filepath.Join(workspaceCwd, testHome))

	cmd := newEnvStatusCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(append([]string{"--offline"}, args...))
	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		return outBuf.String(), exit.OK, nil
	}
	var cErr *exit.CodedError
	if errors.As(err, &cErr) {
		return outBuf.String(), cErr.Code, err
	}
	return outBuf.String(), exit.General, err
}

// TestList_Table asserts a state.json with Plugins + Instructions entries
// renders a table containing each Target and the correct derived KIND.
// Uses --files to get the flat per-file view (the default is grouped).
func TestList_Table(t *testing.T) {
	body := `{
  "schemaVersion": "3",
  "environment": "prod",
  "profile": "default",
  "instructions": [
    {"target": ".claude/instructions/review.md", "hash": "xxh3:1", "sourceHash": "xxh3:1"}
  ],
  "plugins": [
    {"target": ".claude/plugins/lint", "hash": "xxh3:2", "sourceHash": "xxh3:2"}
  ]
}`
	dir := writeListState(t, body)
	out, code, err := executeList(t, dir, "--files")
	if err != nil {
		t.Fatalf("list: unexpected error: %v", err)
	}
	if code != exit.OK {
		t.Fatalf("list: want exit OK, got %d", code)
	}

	for _, want := range []string{
		"KIND", "TARGET", "ENVIRONMENT",
		"instruction", ".claude/instructions/review.md",
		"plugin", ".claude/plugins/lint",
		"prod",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table missing %q; got:\n%s", want, out)
		}
	}
}

// TestList_MissingState asserts a missing state.json prints the stable
// empty-state message and exits 0 (no panic).
func TestList_MissingState(t *testing.T) {
	dir := t.TempDir() // no .ach/state.json
	out, code, err := executeList(t, dir)
	if err != nil {
		t.Fatalf("list (missing state): unexpected error: %v", err)
	}
	if code != exit.OK {
		t.Fatalf("list (missing state): want exit OK, got %d", code)
	}
	if !strings.Contains(out, "No resources installed") {
		t.Fatalf("missing state: want empty-state message, got:\n%s", out)
	}
}

// statusJSON is the shape `environment status -o json` prints.
type statusJSON struct {
	Environments []struct {
		Name    string   `json:"name"`
		Scope   string   `json:"scope"`
		Targets []string `json:"targets"`
		Items   []struct {
			Kind, Name string
			Targets    []string
		} `json:"items"`
		Edited  []string `json:"edited"`
		Context struct{ Tokens, Instructions, Skills int }
		Server  *struct {
			State   string
			Changes []struct{ Op, Kind, Name string }
			Error   string
		} `json:"server"`
		Files []render.StateEntryView `json:"files"`
	} `json:"environments"`
	Context *struct {
		Target          string
		Tokens, Project int
		Global          map[string]int
		MCPServers      statusServers `json:"mcp_servers"`
	} `json:"context"`
}

func decodeStatus(t *testing.T, out string) statusJSON {
	t.Helper()
	var got statusJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	return got
}

// TestList_JSON asserts -o json carries each Environment with its items, and
// its file rows only with --files.
func TestList_JSON(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"stg","adapter":{"id":"claude-code"},
  "plugins":[{"target":".claude/plugins/a","hash":"xxh3:1","sourceHash":"xxh3:1","source":"a"}],
  "artifacts":[{"target":".ach/artifacts/data","hash":"xxh3:3","sourceHash":"xxh3:3","source":"data"}]}`)
	out, code, err := executeList(t, dir, "-o", "json")
	if err != nil || code != exit.OK {
		t.Fatalf("status -o json: code=%d err=%v", code, err)
	}
	got := decodeStatus(t, out)
	if len(got.Environments) != 1 {
		t.Fatalf("want one environment, got:\n%s", out)
	}
	e := got.Environments[0]
	if e.Name != "stg" || e.Scope != "project" || !slices.Equal(e.Targets, []string{"claude-code"}) {
		t.Errorf("environment = %+v", e)
	}
	if len(e.Items) != 2 || e.Items[0].Kind != "plugin" || e.Items[0].Name != "a" ||
		!slices.Equal(e.Items[0].Targets, []string{"claude-code"}) || e.Items[1].Kind != "artifact" {
		t.Errorf("items = %+v", e.Items)
	}
	if e.Server != nil || e.Files != nil {
		t.Errorf("--offline without --files: server = %+v, files = %+v", e.Server, e.Files)
	}
	// Every key is present, also when it holds nothing.
	for _, want := range []string{`"edited":[]`, `"server":null`, `"global":{}`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}

	out, _, err = executeList(t, dir, "-o", "json", "--files")
	if err != nil {
		t.Fatal(err)
	}
	files := decodeStatus(t, out).Environments[0].Files
	want := render.StateEntryView{Kind: "plugin", Target: ".claude/plugins/a", Environment: "stg", Source: "a"}
	if len(files) != 2 || files[0] != want {
		t.Errorf("files = %+v", files)
	}
}

// Nothing hydrated is an empty list, not an error.
func TestStatus_JSONNothingHydrated(t *testing.T) {
	out, _, err := executeList(t, t.TempDir(), "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeStatus(t, out)
	if !strings.Contains(out, `"environments":[]`) || got.Context == nil || got.Context.Tokens != 0 {
		t.Errorf("got:\n%s", out)
	}
}

// TestList_OutToBuffer asserts list writes to cmd.OutOrStdout() (the
// injected buffer), never directly to os.Stdout. Uses --files to verify the
// individual path is present (the default grouped view shows KIND/NAME/FILES
// rather than per-file paths).
func TestList_OutToBuffer(t *testing.T) {
	body := `{
  "schemaVersion": "3",
  "environment": "prod",
  "profile": "default",
  "instructions": [
    {"target": ".claude/instructions/x.md", "hash": "xxh3:1", "sourceHash": "xxh3:1"}
  ]
}`
	dir := writeListState(t, body)

	prev := listWorkspaceCwd
	listWorkspaceCwd = func() (string, error) { return dir, nil }
	t.Cleanup(func() { listWorkspaceCwd = prev })
	t.Setenv("HOME", filepath.Join(dir, testHome))

	cmd := newEnvStatusCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	// --files: use detailed view so the individual path appears.
	cmd.SetArgs([]string{"--files", "--offline"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(outBuf.String(), ".claude/instructions/x.md") {
		t.Fatalf("output did not go to injected buffer; got:\n%s", outBuf.String())
	}
}

// TestStatus_PositionalEnvJSON asserts `environment status demo -o json` reads only
// demo's state (the old `--environment demo --json` output).
func TestStatus_PositionalEnvJSON(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"demo",
  "plugins":[{"target":".claude/plugins/a","hash":"xxh3:1","sourceHash":"xxh3:1"}]}`)
	other := filepath.Join(dir, ".ach", "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherState := filepath.Join(other, "state-claude-code.json")
	if err := os.WriteFile(otherState, []byte(`{"schemaVersion":"3","environment":"other",
  "plugins":[{"target":".claude/plugins/z","hash":"xxh3:9","sourceHash":"xxh3:9"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code, err := executeList(t, dir, "demo", "-o", "json")
	if err != nil || code != exit.OK {
		t.Fatalf("status demo -o json: code=%d err=%v", code, err)
	}
	if got := decodeStatus(t, out).Environments; len(got) != 1 || got[0].Name != "demo" {
		t.Fatalf("want only demo, got:\n%s", out)
	}
}

// TestStatus_GlobalRequiresEnv asserts `environment status -g` without an env exits 1.
func TestStatus_GlobalRequiresEnv(t *testing.T) {
	_, code, err := executeList(t, t.TempDir(), "-g")
	if err == nil || code != exit.General || !strings.Contains(err.Error(), "an environment is required with -g") {
		t.Fatalf("code=%d err=%v; want exit 1 'an environment is required with -g'", code, err)
	}
}

// TestStatus_RemovedFlags asserts --json, --environment and --target are gone.
func TestStatus_RemovedFlags(t *testing.T) {
	c := newEnvStatusCmd()
	for _, name := range []string{"json", "environment", "target"} {
		if c.Flags().Lookup(name) != nil {
			t.Errorf("--%s must be removed from environment status", name)
		}
	}
}

// TestStatus_DefaultView: items grouped by kind, and a projected file whose
// content no longer matches its recorded hash shows as edited.
func TestStatus_DefaultView(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod",
  "adapter":{"id":"claude-code"},
  "plugins":[{"target":"a.md","hash":"xxh3:stale","sourceHash":"x","source":"superpowers"}]}`)
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := executeList(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		" Environment prod (claude-code · project)\n",
		"             ✓ plugin  superpowers\n",
		"             ! edited  a.md\n",
		"        hint ach-cli environment install --force",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func writeUnder(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The context cost counts an instruction in full and a skill by its name and
// description, counts an Environment hydrated for two targets once, and adds
// the global Environments to the folder total.
func TestStatus_ContextCost(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod",
  "adapter":{"id":"claude-code","files":[{"target":".mcp.json","hash":"h","merge":"deep","keys":["mcpServers.crm"]}]},
  "instructions":[{"target":".claude/rules/ach-team.md","hash":"h","source":"team"}],
  "skills":[{"target":".claude/skills/triage/SKILL.md","hash":"h","source":"triage"}]}`)
	write := func(root, rel, body string) { writeUnder(t, root, rel, body) }
	skill := "---\nname: triage\ndescription: " + strings.Repeat("d", 264) + "\n---\n" + strings.Repeat("body ", 5000)
	write(dir, ".claude/rules/ach-team.md", strings.Repeat("i", 5400))
	write(dir, ".claude/skills/triage/SKILL.md", skill)
	// The same Environment for a second target, with the same content.
	write(dir, ".ach/prod/state-opencode.json", `{"schemaVersion":"3","environment":"prod","adapter":{"id":"opencode"},
  "instructions":[{"target":".opencode/ach/team.md","hash":"h","source":"team"}]}`)
	write(dir, ".opencode/ach/team.md", strings.Repeat("i", 5400))

	home := filepath.Join(dir, testHome)
	write(home, ".ach/company/state-claude-code.json", `{"schemaVersion":"3","environment":"company",
  "adapter":{"id":"claude-code","files":[{"target":".claude.json","hash":"h","merge":"deep",
    "keys":["mcpServers.crm","mcpServers.a2a-bot"]}]},
  "instructions":[{"target":".claude/rules/ach-company.md","hash":"h","source":"company"}]}`)
	write(home, ".claude/rules/ach-company.md", strings.Repeat("i", 2700))

	out, _, err := executeList(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"             ◦ context ~2.1k tokens (instructions 2.0k, skill descriptions 100)\n",
		"     Context ~3.1k tokens in every session started here, MCP servers not counted\n",
		"         MCP 2 servers: 1 this folder + 1 global\n",
		"             2.1k this folder + 1.0k global (company 1.0k)\n",
		"* Note: a skill counts by its name and description; its body loads only when used\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	// The JSON carries the same figures, as whole tokens.
	out, _, err = executeList(t, dir, "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeStatus(t, out)
	if c := got.Environments[0].Context; c.Tokens != 2100 || c.Instructions != 2000 || c.Skills != 100 {
		t.Errorf("environment context = %+v", c)
	}
	c := got.Context
	if c.Target != "claude-code" || c.Tokens != 3100 || c.Project != 2100 || c.Global["company"] != 1000 ||
		c.MCPServers != (statusServers{Project: 1, Global: 1}) {
		t.Errorf("context = %+v", c)
	}
}

// The total is what the tool that loads the most loads, each file once: two
// Environments recording one file do not double it, and another tool's files
// are not added to it.
func TestStatus_ContextTotalOneToolEachFileOnce(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"a","adapter":{"id":"claude-code"},
  "instructions":[{"target":".claude/rules/ach-shared.md","hash":"h","source":"shared"}]}`)
	writeUnder(t, dir, ".ach/b/state-claude-code.json", `{"schemaVersion":"3","environment":"b",
  "adapter":{"id":"claude-code"},
  "instructions":[{"target":".claude/rules/ach-shared.md","hash":"h","source":"shared"}]}`)
	writeUnder(t, dir, ".claude/rules/ach-shared.md", strings.Repeat("i", 5400))
	writeUnder(t, dir, ".ach/c/state-codex.json", `{"schemaVersion":"3","environment":"c","adapter":{"id":"codex"},
  "instructions":[{"target":".codex/ach/big.md","hash":"h","source":"big"}]}`)
	writeUnder(t, dir, ".codex/ach/big.md", strings.Repeat("i", 4050))

	out, _, err := executeList(t, dir, "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if c := decodeStatus(t, out).Context; c.Target != "claude-code" || c.Tokens != 2000 || c.Project != 2000 {
		t.Errorf("context = %+v, want claude-code 2000", c)
	}
}

// A plugin's rules load in every Claude Code session, like an instruction.
func TestStatus_ContextCountsPluginRules(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod","adapter":{"id":"claude-code"},
  "plugins":[{"target":".claude/rules/style.md","hash":"h","source":"lint"},
             {"target":".claude/commands/lint/run.md","hash":"h","source":"lint"}]}`)
	writeUnder(t, dir, ".claude/rules/style.md", strings.Repeat("r", 2700))
	writeUnder(t, dir, ".claude/commands/lint/run.md", strings.Repeat("c", 2700))

	out, _, err := executeList(t, dir, "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if c := decodeStatus(t, out).Environments[0].Context; c.Instructions != 1000 || c.Tokens != 1000 {
		t.Errorf("context = %+v, want the rule alone, 1000", c)
	}
}

// In the home folder, however it is spelled, its Environments count once.
func TestStatus_ContextHomeFolderCountsOnce(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, testHome)
	writeUnder(t, home, ".ach/company/state-claude-code.json", `{"schemaVersion":"3","environment":"company",
  "adapter":{"id":"claude-code","files":[{"target":".claude.json","hash":"h","merge":"deep",
    "keys":["mcpServers.crm","mcpServers.a2a-bot"]}]},
  "instructions":[{"target":".claude/rules/ach-company.md","hash":"h","source":"company"}]}`)
	writeUnder(t, home, ".claude/rules/ach-company.md", strings.Repeat("i", 2700))

	out, _, err := executeList(t, dir, "-o", "json", "--dir", home+string(filepath.Separator))
	if err != nil {
		t.Fatal(err)
	}
	if c := decodeStatus(t, out).Context; c.Tokens != 1000 || len(c.Global) != 0 {
		t.Errorf("context = %+v, want 1000 and no global", c)
	}
}

// The line is about the folder's own tool, also when another tool loads more
// from the global Environments.
func TestContextTotal_FolderTool(t *testing.T) {
	file := func(target, server string) *state.File {
		return &state.File{Environment: "e", Adapter: state.AdapterSection{ID: target, Files: []state.FileEntry{
			{Target: ".mcp.json", Keys: []string{"mcpServers." + server}},
		}}}
	}
	global := []*state.File{file("codex", "a"), file("codex", "b"), file("pi", "a")}
	got := contextTotal([]*state.File{file("pi", "c")}, global, t.TempDir(), t.TempDir())
	if got.Target != "pi" || got.MCPServers != (statusServers{Project: 1, Global: 1}) {
		t.Errorf("target %s, servers %+v; want pi, 1 + 1", got.Target, got.MCPServers)
	}
	if got = contextTotal(nil, global, t.TempDir(), t.TempDir()); got.Target != "codex" || got.MCPServers.Global != 2 {
		t.Errorf("without a folder tool: %s, %+v; want codex, 2 global", got.Target, got.MCPServers)
	}
}

// versionServer serves POST /platform/install/version with the given items per
// environment and points the synthetic profile at it.
func versionServer(t *testing.T, items map[string][]map[string]string, calls *int) {
	t.Helper()
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*calls++
		mu.Unlock()
		var req struct {
			Environment string `json:"environment"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"environment": req.Environment, "version": "v", "items": items[req.Environment],
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ACH_URL", srv.URL)
	t.Setenv("ACH_KEY", testEK)
	t.Setenv("ACH_INSECURE", "1")
}

func runStatus(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	prev := listWorkspaceCwd
	listWorkspaceCwd = func() (string, error) { return dir, nil }
	t.Cleanup(func() { listWorkspaceCwd = prev })
	t.Setenv("HOME", filepath.Join(dir, testHome))
	cmd := newEnvStatusCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// A folder Claude Code does not trust gets a warning naming the native
// plugins it drops; a trusted one gets none.
func TestStatus_ClaudeTrustWarning(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod","adapter":{"id":"claude-code"},
  "plugins":[{"target":".ach/prod/native/claude-code/plugins/memory","hash":"h","merge":"native","source":"memory"}]}`)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	trust := func(accepted bool) {
		project := map[string]bool{"hasTrustDialogAccepted": accepted}
		body, _ := json.Marshal(map[string]any{"projects": map[string]any{dir: project}})
		if err := os.WriteFile(filepath.Join(cfg, ".claude.json"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const want = "Claude Code does not trust this folder, so it does not load memory"
	trust(false)
	if out, err := runStatus(t, dir, "--offline"); err != nil || !strings.Contains(out, want) {
		t.Fatalf("untrusted: err %v, out:\n%s", err, out)
	}
	trust(true)
	if out, err := runStatus(t, dir, "--offline"); err != nil || strings.Contains(out, "trust") {
		t.Fatalf("trusted: err %v, out:\n%s", err, out)
	}
}

const recordedState = `{"schemaVersion":"3","environment":"prod","adapter":{"id":"claude-code"},
  "plugins":[{"target":"a.md","hash":"h","sourceHash":"h","source":"keep"}],
  "envVersion":{"version":"old","items":{"plugin/keep":"1","plugin/moved":"1","skill/gone":"x"}}}`

func TestStatus_ListsChangesSinceHydrate(t *testing.T) {
	dir := writeListState(t, recordedState)
	var calls int
	versionServer(t, map[string][]map[string]string{"prod": {
		{"kind": "plugin", "name": "keep", "rev": "1"},
		{"kind": "plugin", "name": "moved", "rev": "2"},
		{"kind": "mcp", "name": "new-mcp"},
	}}, &calls)
	out, err := runStatus(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Checking 1 environment against the server",
		"+ mcp", "new-mcp", "~ plugin", "moved", "- skill", "gone",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "keep") && strings.Contains(out, "~ plugin  keep") {
		t.Errorf("an unchanged item is listed:\n%s", out)
	}
}

func TestStatus_UpToDate(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod","adapter":{"id":"claude-code"},
  "plugins":[{"target":"a.md","hash":"h","sourceHash":"h","source":"keep"}],
  "envVersion":{"version":"v","items":{"plugin/keep":"1"}}}`)
	var calls int
	versionServer(t, map[string][]map[string]string{"prod": {{"kind": "plugin", "name": "keep", "rev": "1"}}}, &calls)
	out, err := runStatus(t, dir)
	if err != nil || !strings.Contains(out, "prod up to date") {
		t.Fatalf("want 'prod up to date', err=%v:\n%s", err, out)
	}
}

// A folder holding picked items (hydrate --only) follows those alone: an item
// of the Environment it never picked is not a pending change.
func TestStatus_PickedItemsOnly(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod","adapter":{"id":"claude-code"},
  "plugins":[{"target":"a.md","hash":"h","sourceHash":"h","source":"keep"}],
  "only":["plugin/keep","mcp/drive"],
  "envVersion":{"version":"old","items":{"plugin/keep":"1"}}}`)
	var calls int
	versionServer(t, map[string][]map[string]string{"prod": {
		{"kind": "plugin", "name": "keep", "rev": "2"},
		{"kind": "plugin", "name": "other", "rev": "1"},
		{"kind": "mcp", "name": "gmail"},
	}}, &calls)
	out, err := runStatus(t, dir)
	if err != nil || !strings.Contains(out, "~ plugin") ||
		strings.Contains(out, "other") || strings.Contains(out, "gmail") {
		t.Fatalf("want only the picked plugin listed, err=%v:\n%s", err, out)
	}
}

func TestStatus_NoRecordedVersion(t *testing.T) {
	dir := writeListState(t, `{"schemaVersion":"3","environment":"prod","adapter":{"id":"claude-code"},
  "plugins":[{"target":"a.md","hash":"h","sourceHash":"h","source":"keep"}]}`)
	var calls int
	versionServer(t, nil, &calls)
	out, err := runStatus(t, dir)
	if err != nil || !strings.Contains(out, "install once to record its version") {
		t.Fatalf("want the unrecorded hint, err=%v:\n%s", err, out)
	}
}

// --offline is the one switch that keeps status off the server, whatever the
// output.
func TestStatus_OfflineNeverCallsServer(t *testing.T) {
	dir := writeListState(t, recordedState)
	var calls int
	versionServer(t, nil, &calls)
	for _, args := range [][]string{{"--offline"}, {"--offline", "-o", "json"}, {"--offline", "--files"}} {
		if _, err := runStatus(t, dir, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if calls != 0 {
		t.Errorf("--offline called the server %d times", calls)
	}
}

// A check that cannot start is an error on every Environment, not the null of
// a server that was not asked.
func TestStatus_JSONServerErrorWithoutCredential(t *testing.T) {
	dir := writeListState(t, recordedState)
	credTestEnv(t)
	out, err := runStatus(t, dir, "-o", "json")
	if err == nil {
		t.Fatalf("want an error without a credential, got:\n%s", out)
	}
	// Outside the root command, cobra prints the usage after the JSON.
	var got statusJSON
	if derr := json.NewDecoder(strings.NewReader(out)).Decode(&got); derr != nil {
		t.Fatalf("not JSON: %v\n%s", derr, out)
	}
	if s := got.Environments[0].Server; s == nil || s.State != "error" || s.Error == "" {
		t.Errorf("server = %+v in:\n%s", s, out)
	}
}

// -o json asks the server like the text does, and carries its answer.
func TestStatus_JSONCarriesServerChanges(t *testing.T) {
	dir := writeListState(t, recordedState)
	var calls int
	versionServer(t, map[string][]map[string]string{"prod": {
		{"kind": "plugin", "name": "keep", "rev": "1"},
		{"kind": "mcp", "name": "new-mcp"},
	}}, &calls)
	out, err := runStatus(t, dir, "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	s := decodeStatus(t, out).Environments[0].Server
	if calls != 1 || s == nil || s.State != "changed" {
		t.Fatalf("calls = %d, server = %+v in:\n%s", calls, s, out)
	}
	got := make([]string, 0, len(s.Changes))
	for _, ch := range s.Changes {
		got = append(got, ch.Op+" "+ch.Kind+"/"+ch.Name)
	}
	if want := []string{"+ mcp/new-mcp", "- plugin/moved", "- skill/gone"}; !slices.Equal(got, want) {
		t.Errorf("changes = %v, want %v", got, want)
	}
}
