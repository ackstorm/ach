// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ackstorm/ach/internal/cli/manifest"
	"github.com/ackstorm/ach/internal/cli/state"
)

// TestRefreshSharedRows: after one target records a shared skill file, the
// Environment's other target holds the same hash for it, so its next hydrate
// or uninstall does not take the new content for a local edit. Deep rows and
// rows for other paths are left alone.
func TestRefreshSharedRows(t *testing.T) {
	achDir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(achDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const shared = ".agents/skills/plug-sk/SKILL.md"
	codex := filepath.Join(achDir, "state-codex.json")
	if err := state.Save(codex, &state.File{SchemaVersion: "3", Environment: "demo", Plugins: []state.FileEntry{
		{Target: shared, Hash: "v1", SourceHash: "v1", Merge: mergeStrReplace},
		{Target: ".codex/prompts/plug-x.md", Hash: "p1", Merge: mergeStrReplace},
		{Target: ".codex/config.toml", Hash: "d1", Merge: mergeStrDeep, Keys: []string{"mcp_servers.x"}},
	}}); err != nil {
		t.Fatal(err)
	}

	c := &commit{stateStore: defaultStateStore{}, statePath: filepath.Join(achDir, "state-opencode.json"),
		toolRoot: t.TempDir()}
	next := &state.File{SchemaVersion: "3", Environment: "demo", Plugins: []state.FileEntry{
		{Target: shared, Hash: "v2", SourceHash: "v2", Merge: mergeStrReplace},
	}}
	if err := c.refreshSharedRows(next); err != nil {
		t.Fatal(err)
	}

	got, err := state.Load(codex)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{shared: "v2", ".codex/prompts/plug-x.md": "p1", ".codex/config.toml": "d1"}
	for _, e := range got.Plugins {
		if e.Hash != want[e.Target] {
			t.Errorf("%s hash = %q, want %q", e.Target, e.Hash, want[e.Target])
		}
	}
}

// A shared skill file gone from disk is written again, although the
// Environment's other target still records it: nothing is there to protect.
func TestCommit_MissingSharedFileIsRestored(t *testing.T) {
	for _, sync := range []bool{false, true} {
		c, _, _ := newTestCommit(t)
		c.stateStore = defaultStateStore{}
		c.toolRoot = t.TempDir()
		c.extractor = skillBodyExtractor{body: "v1\n"}
		plugins := &manifest.ContextBlock{Plugins: []manifest.ContentRef{
			{Name: "plug", DownloadURL: "https://x/content/plugin/plug"}}}
		hydrateBoth := func() {
			t.Helper()
			for _, target := range []string{"codex", "opencode"} {
				if err := runTarget(t, c, target, plugins); err != nil {
					t.Fatalf("sync=%v %s: %v", sync, target, err)
				}
			}
		}
		hydrateBoth()
		abs := filepath.Join(c.toolRoot, ".agents/skills/plug-sk/SKILL.md")
		if err := os.Remove(abs); err != nil {
			t.Fatal(err)
		}
		c.opts.Sync = sync
		hydrateBoth()
		if !exists(abs) {
			t.Errorf("sync=%v: the missing file was not restored", sync)
		}
	}
}

// hydrate --sync keeps the files of a plugin that left this Environment while
// a sibling Environment still records them.
func TestCommit_SyncKeepsFilesASiblingUses(t *testing.T) {
	c, _, _ := newTestCommit(t)
	c.stateStore = defaultStateStore{}
	c.toolRoot = t.TempDir()
	c.extractor = skillBodyExtractor{body: "v1\n"}
	plugins := &manifest.ContextBlock{Plugins: []manifest.ContentRef{
		{Name: "plug", DownloadURL: "https://x/content/plugin/plug"}}}
	envDir := func(env string) {
		c.opts.Environment, c.achDir = env, filepath.Join(c.toolRoot, ".ach", env)
	}
	envDir("a")
	if err := runTarget(t, c, "codex", plugins); err != nil {
		t.Fatal(err)
	}
	envDir("b")
	if err := runTarget(t, c, "opencode", plugins); err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(c.toolRoot, ".agents/skills/plug-sk/SKILL.md")
	c.opts.Sync = true
	if err := runTarget(t, c, "opencode", &manifest.ContextBlock{}); err != nil {
		t.Fatal(err)
	}
	if !exists(abs) {
		t.Fatal("--sync deleted a file the sibling Environment uses")
	}
	envDir("a")
	if err := runTarget(t, c, "codex", &manifest.ContextBlock{}); err != nil {
		t.Fatal(err)
	}
	if exists(abs) {
		t.Fatal("--sync kept a file no Environment uses")
	}
}
