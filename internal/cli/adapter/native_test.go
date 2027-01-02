// SPDX-License-Identifier: Apache-2.0

package adapter_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
)

func TestNativePlugin_MarketplaceIsUniquePerRoot(t *testing.T) {
	a := adapter.NativePlugin{Name: "p", Root: adapter.NativeRoot("/w1/.ach", "codex")}
	b := adapter.NativePlugin{Name: "p", Root: adapter.NativeRoot("/w2/.ach", "codex")}
	if a.Marketplace() == b.Marketplace() {
		t.Fatalf("two roots share the marketplace name %q", a.Marketplace())
	}
	// The name registered for a per-Environment folder, needed to remove it.
	old := adapter.NativePlugin{Env: "team.dev", Name: "p", Root: "/w1/.ach/team.dev/native/codex"}
	if !strings.HasPrefix(old.Marketplace(), "ach-team-dev-") {
		t.Errorf("Marketplace() = %q; want prefix ach-team-dev-", old.Marketplace())
	}
	again := a
	if a.Marketplace() != again.Marketplace() {
		t.Error("Marketplace() is not stable")
	}
}

func TestNativePlugin_OthersSkipsItself(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"zeta", "alpha", "mid"} {
		if err := os.MkdirAll(filepath.Join(root, "plugins", n), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	got, err := adapter.NativePlugin{Root: root, Name: "mid"}.Others()
	if err != nil || strings.Join(got, ",") != "alpha,zeta" {
		t.Fatalf("Others() = %v, %v; want [alpha zeta]", got, err)
	}
}

func TestNativePlugin_NamesListsPluginFolders(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"zeta", "alpha"} {
		if err := os.MkdirAll(filepath.Join(root, "plugins", n), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	got, err := adapter.NativePlugin{Root: root}.Names()
	if err != nil || strings.Join(got, ",") != "alpha,zeta" {
		t.Fatalf("Names() = %v, %v; want [alpha zeta]", got, err)
	}
	none, err := adapter.NativePlugin{Root: filepath.Join(root, "missing")}.Names()
	if err != nil || len(none) != 0 {
		t.Fatalf("Names() on a missing root = %v, %v; want none", none, err)
	}
}

func TestEditDoc_WritesOnlyOnChangeAndDropsAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	set := func(doc map[string]any) (bool, error) {
		if doc["k"] == "v" {
			return false, nil
		}
		doc["k"] = "v"
		return true, nil
	}
	if err := adapter.EditDoc(path, set); err != nil {
		t.Fatalf("first EditDoc: %v", err)
	}
	before, _ := os.Stat(path)
	if err := adapter.EditDoc(path, set); err != nil {
		t.Fatalf("second EditDoc: %v", err)
	}
	after, _ := os.Stat(path)
	if !before.ModTime().Equal(after.ModTime()) {
		t.Error("an unchanged document was rewritten")
	}
	del := func(doc map[string]any) (bool, error) { delete(doc, "k"); return true, nil }
	if err := adapter.EditDoc(path, del); err != nil {
		t.Fatalf("delete EditDoc: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("an empty document was left on disk (stat err = %v)", err)
	}
	// Nothing to change in a file that does not exist: no folder is created.
	absent := filepath.Join(t.TempDir(), "nodir", "settings.json")
	if err := adapter.EditDoc(absent, func(map[string]any) (bool, error) { return false, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(absent)); !os.IsNotExist(err) {
		t.Error("EditDoc created a folder for a no-op")
	}
}

func TestCopyTree_MakesAnExactCopy(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	if err := os.MkdirAll(filepath.Join(src, "hooks"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "hooks", "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "stale.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := adapter.CopyTree(src, dst); err != nil {
		t.Fatalf("CopyTree: %v", err)
	}
	info, err := os.Stat(filepath.Join(dst, "hooks", "run.sh"))
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh = %v, %v; want it copied with its executable bit", info, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale.txt")); !os.IsNotExist(err) {
		t.Error("a file of the previous copy survived")
	}
}

func TestJSONObject_RefusesANonObject(t *testing.T) {
	doc := map[string]any{"enabledPlugins": "oops"}
	if _, err := adapter.JSONObject(doc, "enabledPlugins"); err == nil {
		t.Fatal("JSONObject accepted a string where an object is expected")
	}
	obj, err := adapter.JSONObject(doc, "other")
	if err != nil || obj == nil {
		t.Fatalf("JSONObject on an absent key = %v, %v", obj, err)
	}
	obj["x"] = true
	if doc["other"].(map[string]any)["x"] != true {
		t.Error("JSONObject did not attach the new object to the document")
	}
}

func TestNativePlugin_GlobalCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	folder := adapter.NativePlugin{Name: "p", Root: adapter.NativeRoot("/w1/.ach", "codex")}
	want := filepath.Join(home, ".ach", ".native", "codex", "plugins", "p")
	g, ok := folder.GlobalCopy()
	if !ok || g.Dir() != want || !g.Global {
		t.Fatalf("GlobalCopy() = %+v, %v; want the copy at %s", g, ok, want)
	}
	if _, ok := g.GlobalCopy(); ok {
		t.Error("the global copy has a global copy")
	}
	inHome := adapter.NativePlugin{Name: "p", Root: g.Root}
	if _, ok := inHome.GlobalCopy(); ok {
		t.Error("a hydrate into the home folder turns itself off")
	}
	perEnv := adapter.NativePlugin{Env: "dev", Name: "p", Root: "/w1/.ach/dev/native/codex"}
	if _, ok := perEnv.GlobalCopy(); ok {
		t.Error("removing a per-Environment plugin would turn the global copy back on")
	}
}

func TestPlaceCopy_RemoveCopyKeepsAnotherFoldersCopy(t *testing.T) {
	ws := t.TempDir()
	dest := filepath.Join(ws, ".agents", "plugins", "p")
	old := adapter.NativePlugin{Env: "dev", Name: "p", Changed: true, Root: filepath.Join(ws, ".ach", "dev", "native", "x")}
	cur := adapter.NativePlugin{Name: "p", Changed: true, Root: adapter.NativeRoot(filepath.Join(ws, ".ach"), "x")}
	for _, p := range []adapter.NativePlugin{old, cur} {
		if err := os.MkdirAll(p.Dir(), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := p.PlaceCopy(dest); err != nil {
			t.Fatalf("PlaceCopy: %v", err)
		}
	}
	if err := old.RemoveCopy(dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("removing the old plugin took the new copy: %v", err)
	}
	// The workspace was moved: the recorded path is gone, the copy is ours.
	if err := os.RemoveAll(cur.Dir()); err != nil {
		t.Fatal(err)
	}
	if err := old.RemoveCopy(dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, ".agents")); !os.IsNotExist(err) {
		t.Error("the copy or its empty folders were left behind")
	}
}

func TestEditDoc_TOML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := adapter.EditDoc(path, func(doc map[string]any) (bool, error) { doc["k"] = true; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "k = true") || !strings.Contains(string(got), `model = "x"`) {
		t.Errorf("config.toml = %q", got)
	}
}
