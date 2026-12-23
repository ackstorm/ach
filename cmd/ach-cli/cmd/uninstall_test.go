// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/hash"
	"github.com/ackstorm/ach/internal/cli/hydrate"
	"github.com/ackstorm/ach/internal/cli/state"
)

// executeUninstall drives newUninstallCmd through the shared
// executeCommand helper.
func executeUninstall(t *testing.T, args ...string) (string, string, exit.Code, error) {
	t.Helper()
	return executeCommand(t, newUninstallCmd(), args...)
}

// swapUninstallSyncFn replaces uninstallSyncFn for the lifetime of t and
// records the (prev, scopedEmpty) inputs the leaf passes through.
type recordedSync struct {
	called      bool
	prev        *state.File
	scopedEmpty *state.File
	achDir      string
	toolRoot    string
	opts        hydrate.SyncOptions
}

func swapUninstallSyncFn(t *testing.T, rec *recordedSync, stats hydrate.SyncStats, err error) {
	t.Helper()
	prevFn := uninstallSyncFn
	uninstallSyncFn = func(
		prev, newFile *state.File, achDir, toolRoot string, opts hydrate.SyncOptions,
	) (hydrate.SyncStats, error) {
		rec.called = true
		rec.prev = prev
		rec.scopedEmpty = newFile
		rec.achDir = achDir
		rec.toolRoot = toolRoot
		rec.opts = opts
		return stats, err
	}
	t.Cleanup(func() { uninstallSyncFn = prevFn })
}

// writeState writes a minimal valid state file into the per-environment
// <dir>/.ach/<f.Environment>/state-claude-code.json layout (env required — namespaced per spec §8.1).
func writeState(t *testing.T, workspace string, f *state.File) string {
	t.Helper()
	if f.Environment == "" {
		t.Fatalf("writeState: state.File needs a non-empty Environment (namespaced layout)")
	}
	achDir := filepath.Join(workspace, ".ach", f.Environment)
	if err := os.MkdirAll(achDir, 0o755); err != nil {
		t.Fatalf("mkdir .ach/%s: %v", f.Environment, err)
	}
	statePath := filepath.Join(achDir, "state-claude-code.json")
	if err := state.Save(statePath, f); err != nil {
		t.Fatalf("save state: %v", err)
	}
	return statePath
}

func TestUninstall_DryRunWritesNothing(t *testing.T) {
	ws := t.TempDir()
	prev := &state.File{
		SchemaVersion: "3",
		Environment:   "prod",
		Plugins: []state.FileEntry{
			{Target: ".claude/rules/foo.md", Hash: "h", SourceHash: "s"},
		},
		RuntimeFiles: []state.FileEntry{
			{Target: ".mcp.json", Hash: "h2", SourceHash: "s2", Merge: "deep", Keys: []string{"mcpServers.x"}},
		},
	}
	statePath := writeState(t, ws, prev)
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state before: %v", err)
	}

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{Pruned: 1, Preserved: 0}, nil)

	stdout, _, code, err := executeUninstall(t, "--dir", ws, "prod", "--dry-run")
	if err != nil || code != exit.OK {
		t.Fatalf("dry-run uninstall: code=%d err=%v", code, err)
	}
	if !rec.called {
		t.Fatal("Sync seam was not invoked")
	}
	// Default scope removes everything hydrate wrote: runtime AND context.
	if n := len(state.WalkEntries(rec.scopedEmpty)); n != 0 {
		t.Fatalf("default scope must empty every bucket, got %d rows", n)
	}
	// prev passed through verbatim.
	if rec.prev == nil || len(rec.prev.Plugins) != 1 {
		t.Fatalf("prev not passed through to Sync: %+v", rec.prev)
	}
	// --dry-run must leave state.json byte-identical.
	after, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("--dry-run mutated state.json\nbefore: %s\nafter:  %s", before, after)
	}
	if !strings.Contains(stdout, "nothing removed (dry run)") {
		t.Fatalf("expected dry-run notice in stdout, got %q", stdout)
	}
}

func TestUninstall_MissingStateExitsZero(t *testing.T) {
	ws := t.TempDir() // no .ach/state.json

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{}, nil)

	stdout, _, code, err := executeUninstall(t, "--dir", ws, "prod")
	if err != nil {
		t.Fatalf("missing-state uninstall returned error: %v", err)
	}
	if code != exit.OK {
		t.Fatalf("missing-state uninstall code=%d, want 0", code)
	}
	if rec.called {
		t.Fatal("Sync must not be invoked when nothing is installed")
	}
	if !strings.Contains(stdout, "nothing installed") {
		t.Fatalf("expected 'nothing installed' message, got %q", stdout)
	}
}

func TestUninstall_RemovedFlags(t *testing.T) {
	c := newUninstallCmd()
	for _, name := range []string{"include-runtime", "target", "output"} {
		if c.Flags().Lookup(name) != nil {
			t.Errorf("--%s must be removed from environment uninstall", name)
		}
	}
	if f := c.Flags().ShorthandLookup("g"); f == nil || f.Name != "global" {
		t.Errorf("-g must be the shorthand for --global, got %v", f)
	}
	if c.Flags().Lookup("dir") == nil {
		t.Error("--dir must be registered")
	}
}

func TestUninstall_FullTeardownRemovesState(t *testing.T) {
	ws := t.TempDir()
	prev := &state.File{
		SchemaVersion: "3",
		Environment:   "prod",
		Plugins:       []state.FileEntry{{Target: "CLAUDE.md", Hash: "h", SourceHash: "s"}},
		RuntimeFiles:  []state.FileEntry{{Target: ".mcp.json", Hash: "h2", SourceHash: "s2"}},
	}
	statePath := writeState(t, ws, prev)
	if err := os.MkdirAll(filepath.Join(filepath.Dir(statePath), "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{Pruned: 2}, nil)

	// Default scope = full teardown (symmetric with hydrate).
	_, _, code, err := executeUninstall(t, "--dir", ws, "prod")
	if err != nil || code != exit.OK {
		t.Fatalf("full teardown: code=%d err=%v", code, err)
	}
	// Full teardown: scopedEmpty has zero entries everywhere.
	if len(state.WalkEntries(rec.scopedEmpty)) != 0 {
		t.Fatalf("full teardown scopedEmpty must be empty, got %+v", rec.scopedEmpty)
	}
	if rec.opts.Force {
		t.Fatal("Force should be false without --force")
	}
	// D-28: state.json removed after full teardown.
	if _, statErr := os.Stat(statePath); !os.IsNotExist(statErr) {
		t.Fatalf("state.json must be removed after full teardown, stat err=%v", statErr)
	}
	// With no state left, the lock, the stage and the empty folders go too.
	if _, statErr := os.Stat(filepath.Join(ws, ".ach")); !os.IsNotExist(statErr) {
		t.Fatalf(".ach must be removed when nothing is left in it, stat err=%v", statErr)
	}
}

func TestUninstall_ScopedRewritesStateRetainingSurvivors(t *testing.T) {
	ws := t.TempDir()
	prev := &state.File{
		SchemaVersion: "3",
		Environment:   "prod",
		Plugins:       []state.FileEntry{{Target: "CLAUDE.md", Hash: "h", SourceHash: "s"}},
		RuntimeFiles:  []state.FileEntry{{Target: ".mcp.json", Hash: "h2", SourceHash: "s2"}},
	}
	statePath := writeState(t, ws, prev)

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{Pruned: 1}, nil)

	// --only-runtime: removes runtime, retains context.
	_, _, code, err := executeUninstall(t, "--dir", ws, "prod", "--only-runtime")
	if err != nil || code != exit.OK {
		t.Fatalf("scoped uninstall: code=%d err=%v", code, err)
	}
	// state.json still present and now holds only the survivor (context) rows.
	got, err := state.Load(statePath)
	if err != nil {
		t.Fatalf("reload state: %v", err)
	}
	if got == nil {
		t.Fatal("scoped uninstall must retain state.json")
	}
	if len(got.Plugins) != 1 {
		t.Fatalf("context survivor rows must be retained in state, got %d", len(got.Plugins))
	}
	if len(got.RuntimeFiles) != 0 {
		t.Fatalf("runtime rows must be dropped from state, got %d", len(got.RuntimeFiles))
	}
}

func TestUninstall_ForceFlagThreadsThrough(t *testing.T) {
	ws := t.TempDir()
	writeState(t, ws, &state.File{
		SchemaVersion: "3",
		Environment:   "prod",
		Plugins:       []state.FileEntry{{Target: "CLAUDE.md", Hash: "h", SourceHash: "s"}},
	})

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{}, nil)

	_, _, code, err := executeUninstall(t, "--dir", ws, "prod", "--force")
	if err != nil || code != exit.OK {
		t.Fatalf("force uninstall: code=%d err=%v", code, err)
	}
	if !rec.opts.Force {
		t.Fatal("--force must set SyncOptions.Force=true")
	}
}

// onlyPrev is a prod state with plugins a, b and skill s.
func onlyPrev() *state.File {
	return &state.File{
		SchemaVersion: "3",
		Environment:   "demo",
		Plugins: []state.FileEntry{
			{Target: ".claude/rules/a.md", Hash: "ha", Source: "a"},
			{Target: ".claude/rules/b.md", Hash: "hb", Source: "b"},
		},
		Skills:       []state.FileEntry{{Target: ".claude/skills/s/SKILL.md", Hash: "hs", Source: "s"}},
		RuntimeFiles: []state.FileEntry{{Target: "runtime/mcp.json", Hash: "hr"}},
	}
}

func TestUninstall_Only_RemovesJustThatItem(t *testing.T) {
	ws := t.TempDir()
	statePath := writeState(t, ws, onlyPrev())

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{Pruned: 1}, nil)

	_, _, code, err := executeUninstall(t, "--dir", ws, "demo", "--only", "plugin/a")
	if err != nil || code != exit.OK {
		t.Fatalf("uninstall --only: code=%d err=%v", code, err)
	}
	want, _ := hydrate.BuildItemRemoved(onlyPrev(), hydrate.Item{Kind: "plugin", Name: "a"})
	if len(rec.scopedEmpty.Plugins) != 1 || rec.scopedEmpty.Plugins[0].Source != "b" ||
		len(rec.scopedEmpty.Skills) != 1 || len(rec.scopedEmpty.RuntimeFiles) != 1 {
		t.Fatalf("Sync survivor = %+v; want prev minus a (%+v)", rec.scopedEmpty, want)
	}
	got, err := state.Load(statePath)
	if err != nil || got == nil {
		t.Fatalf("reload state: %v %v", got, err)
	}
	if len(got.Plugins) != 1 || got.Plugins[0].Source != "b" || len(got.Skills) != 1 || got.Skills[0].Source != "s" {
		t.Fatalf("saved state = plugins %+v skills %+v; want b + s", got.Plugins, got.Skills)
	}
}

// An MCP server is one key of the tool config row; the last item picked with
// hydrate --only takes the Environment's state with it.
func TestUninstall_Only_Server(t *testing.T) {
	ws := t.TempDir()
	prev := onlyPrev()
	prev.Adapter = state.AdapterSection{ID: "claude-code", Files: []state.FileEntry{
		{Target: ".mcp.json", Hash: "hm", Merge: "deep", Keys: []string{"mcpServers.m1", "mcpServers.m2"}}}}
	statePath := writeState(t, ws, prev)
	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{Pruned: 1}, nil)

	_, _, code, err := executeUninstall(t, "--dir", ws, "demo", "--only", "mcp/m1")
	if err != nil || code != exit.OK {
		t.Fatalf("uninstall --only mcp/m1: code=%d err=%v", code, err)
	}
	got, err := state.Load(statePath)
	if err != nil || got == nil || len(got.Adapter.Files) != 1 ||
		len(got.Adapter.Files[0].Keys) != 1 || got.Adapter.Files[0].Keys[0] != "mcpServers.m2" || len(got.Plugins) != 2 {
		t.Fatalf("saved state = %+v (%v); want m2 and both plugins kept", got, err)
	}

	ws = t.TempDir()
	statePath = writeState(t, ws, &state.File{SchemaVersion: "3", Environment: "demo", Only: []string{"mcp/m1"},
		RuntimeFiles: []state.FileEntry{{Target: "runtime/mcp.json", Hash: "hr"}},
		Adapter: state.AdapterSection{ID: "claude-code", Files: []state.FileEntry{
			{Target: ".mcp.json", Hash: "hm", Merge: "deep", Keys: []string{"mcpServers.m1"}}}}})
	if _, _, code, err = executeUninstall(t, "--dir", ws, "demo", "--only", "mcp/m1"); err != nil || code != exit.OK {
		t.Fatalf("uninstall the last picked item: code=%d err=%v", code, err)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("state file still there (%v); the last picked item removes the Environment", err)
	}
}

// A picked list outlives its rows: another picked item that wrote nothing for
// this tool, or a removal scoped to the runtime, must not turn the folder
// into a whole Environment.
func TestUninstall_KeepsThePickedList(t *testing.T) {
	for name, args := range map[string][]string{
		"one of two picked items": {"--only", "mcp/m1"},
		"runtime only":            {"--only-runtime"},
	} {
		ws := t.TempDir()
		statePath := writeState(t, ws, &state.File{SchemaVersion: "3", Environment: "demo",
			Only: []string{"mcp/m1", "plugin/p"},
			Adapter: state.AdapterSection{ID: "claude-code", Files: []state.FileEntry{
				{Target: ".mcp.json", Hash: "hm", Merge: "deep", Keys: []string{"mcpServers.m1"}}}}})
		_, _, code, err := executeUninstall(t, append([]string{"--dir", ws, "demo"}, args...)...)
		if err != nil || code != exit.OK {
			t.Fatalf("%s: code=%d err=%v", name, code, err)
		}
		got, err := state.Load(statePath)
		if err != nil || got == nil || len(got.Only) == 0 || !slices.Contains(got.Only, "plugin/p") {
			t.Fatalf("%s: saved state = %+v (%v); want the picked list kept", name, got, err)
		}
	}
}

func TestUninstall_Only_NotInstalled(t *testing.T) {
	ws := t.TempDir()
	prev := onlyPrev()
	prev.Plugins = prev.Plugins[1:] // only b installed
	writeState(t, ws, prev)

	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{}, nil)

	_, _, code, err := executeUninstall(t, "--dir", ws, "demo", "--only", "plugin/a")
	const want = `plugin "a" is not installed from environment "demo"`
	if err == nil || code != exit.General || !strings.Contains(err.Error(), want) {
		t.Fatalf("code=%d err=%v; want exit 1 not-installed", code, err)
	}
	if rec.called {
		t.Fatal("Sync must not run when the item is not installed")
	}
}

func TestUninstall_Only_RejectsOnlyRuntimeAndBadItem(t *testing.T) {
	ws := t.TempDir()
	writeState(t, ws, onlyPrev())
	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{}, nil)

	for _, args := range [][]string{
		{"--dir", ws, "demo", "--only", "plugin/a", "--only-runtime"},
		{"--dir", ws, "demo", "--only", "instruction/a"},
	} {
		_, _, code, err := executeUninstall(t, args...)
		if err == nil || code != exit.General {
			t.Errorf("%v: code=%d err=%v; want exit 1", args, code, err)
		}
	}
	if rec.called {
		t.Fatal("Sync must not run on a rejected --only")
	}
}

// TestUninstall_ListsItemsPerTarget pins #204: two targets that removed
// different items each get their own labelled block, so an item shared by
// both (noslop) is listed under each instead of being merged away.
func TestUninstall_ListsItemsPerTarget(t *testing.T) {
	ws := t.TempDir()
	rows := func(n int) []state.FileEntry {
		var out []state.FileEntry
		for i := range n {
			out = append(out, state.FileEntry{Target: filepath.Join("bro", strings.Repeat("x", i+1)), Hash: "h", Source: "bro"})
		}
		return append(out, state.FileEntry{Target: "noslop.md", Hash: "h", Source: "noslop"})
	}
	writeState(t, ws, &state.File{SchemaVersion: "3", Environment: "prod", Plugins: rows(2)})
	if err := state.Save(filepath.Join(ws, ".ach", "prod", "state-opencode.json"),
		&state.File{SchemaVersion: "3", Environment: "prod", Plugins: rows(3)}); err != nil {
		t.Fatal(err)
	}
	swapUninstallSyncFn(t, &recordedSync{}, hydrate.SyncStats{}, nil)

	stdout, _, code, err := executeUninstall(t, "--dir", ws, "prod", "--dry-run")
	if err != nil || code != exit.OK {
		t.Fatalf("uninstall: code=%d err=%v", code, err)
	}
	want := []string{
		" claude-code - plugin  bro              2 files",
		"             - plugin  noslop",
		"    opencode - plugin  bro              3 files",
		"             - plugin  noslop",
	}
	if !strings.Contains(stdout, strings.Join(want, "\n")) {
		t.Fatalf("want per-target blocks\n%s\ngot\n%s", strings.Join(want, "\n"), stdout)
	}
}

// A target that removes nothing still gets its own row, so the list of the
// one that did is labelled with its target name.
func TestUninstall_LabelsTargetsWhenOnlyOneRemoves(t *testing.T) {
	ws := t.TempDir()
	writeState(t, ws, &state.File{SchemaVersion: "3", Environment: "prod",
		Plugins: []state.FileEntry{{Target: "bro/x", Hash: "h", Source: "bro"}}})
	if err := state.Save(filepath.Join(ws, ".ach", "prod", "state-opencode.json"),
		&state.File{SchemaVersion: "3", Environment: "prod"}); err != nil {
		t.Fatal(err)
	}
	swapUninstallSyncFn(t, &recordedSync{}, hydrate.SyncStats{}, nil)

	stdout, _, code, err := executeUninstall(t, "--dir", ws, "prod", "--dry-run")
	if err != nil || code != exit.OK {
		t.Fatalf("uninstall: code=%d err=%v", code, err)
	}
	want := []string{
		" claude-code - plugin  bro",
		"    opencode nothing to remove",
	}
	if !strings.Contains(stdout, strings.Join(want, "\n")) {
		t.Fatalf("want labelled rows\n%s\ngot\n%s", strings.Join(want, "\n"), stdout)
	}
}

// A file a sibling Environment still records is not handed to Sync.
func TestUninstall_KeepsSiblingInstructionFile(t *testing.T) {
	ws := t.TempDir()
	rows := []state.FileEntry{{Target: ".claude/rules/ach-a.md", Hash: "h", Source: "a"}}
	writeState(t, ws, &state.File{SchemaVersion: "3", Environment: "a", Instructions: rows})
	writeState(t, ws, &state.File{SchemaVersion: "3", Environment: "b", Instructions: rows})
	var rec recordedSync
	swapUninstallSyncFn(t, &rec, hydrate.SyncStats{}, nil)

	if _, _, code, err := executeUninstall(t, "--dir", ws, "b"); err != nil || code != exit.OK {
		t.Fatalf("uninstall: code=%d err=%v", code, err)
	}
	if !rec.called || len(rec.prev.Instructions) != 0 {
		t.Fatalf("called=%v prev instructions=%+v; want none", rec.called, rec.prev.Instructions)
	}
}

// Two Environments hold one plugin: uninstalling either keeps the plugin's
// files on disk, whichever target the other recorded them for, and removes
// what it alone installed. The second uninstall removes the rest.
func TestUninstall_KeepsFilesASiblingUses(t *testing.T) {
	ws := t.TempDir()
	const shared, own = ".agents/skills/plug-sk/SKILL.md", ".agents/skills/solo-sk/SKILL.md"
	row := func(target, source string) state.FileEntry {
		abs := filepath.Join(ws, target)
		if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		return state.FileEntry{Target: target, Hash: hash.HashBytes([]byte(source)), Merge: "replace", Source: source}
	}
	save := func(env, platform string, rows ...state.FileEntry) {
		dir := filepath.Join(ws, ".ach", env)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := state.Save(filepath.Join(dir, "state-"+platform+".json"),
			&state.File{SchemaVersion: "3", Environment: env, Plugins: rows}); err != nil {
			t.Fatal(err)
		}
	}
	onDisk := func(target string) bool {
		_, err := os.Stat(filepath.Join(ws, target))
		return err == nil
	}
	save("a", "codex", row(shared, "plug"), row(own, "solo"))
	save("b", "opencode", row(shared, "plug"))

	// Removing the other item leaves the shared rows in a's state.
	if _, _, code, err := executeUninstall(t, "--dir", ws, "a", "--only", "plugin/solo"); err != nil || code != exit.OK {
		t.Fatalf("uninstall --only: code=%d err=%v", code, err)
	}
	f, err := state.Load(filepath.Join(ws, ".ach", "a", "state-codex.json"))
	if err != nil || f == nil || len(f.Plugins) != 1 || f.Plugins[0].Target != shared {
		t.Fatalf("state after --only = %+v, %v; want the shared row", f, err)
	}
	if onDisk(own) || !onDisk(shared) {
		t.Fatalf("own on disk=%v shared on disk=%v; want false, true", onDisk(own), onDisk(shared))
	}

	out, _, code, err := executeUninstall(t, "--dir", ws, "a")
	if err != nil || code != exit.OK {
		t.Fatalf("uninstall a: code=%d err=%v", code, err)
	}
	if !onDisk(shared) {
		t.Fatal("uninstalling a deleted a file b still uses")
	}
	if !strings.Contains(out, "0 removed, 1 kept (used by another Environment)") {
		t.Errorf("output does not name the kept file:\n%s", out)
	}

	if _, _, code, err := executeUninstall(t, "--dir", ws, "b"); err != nil || code != exit.OK {
		t.Fatalf("uninstall b: code=%d err=%v", code, err)
	}
	if onDisk(shared) {
		t.Error("the last Environment left its file behind")
	}
}
