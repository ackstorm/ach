// SPDX-License-Identifier: Apache-2.0

package opencode_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/opencode"
)

func TestNative_GlobalRegistersTheFolderAsAPlugin(t *testing.T) {
	a := &opencode.Adapter{}
	t.Setenv("XDG_CONFIG_HOME", "")
	ws := t.TempDir()
	p := adapter.NativePlugin{Name: "memory", ToolRoot: ws, Global: true,
		Root: adapter.NativeRoot(filepath.Join(ws, ".ach"), "opencode")}
	if err := os.MkdirAll(p.Dir(), 0o750); err != nil {
		t.Fatal(err)
	}
	// `main` alone is not how OpenCode 2 resolves a local plugin folder.
	if err := os.WriteFile(filepath.Join(p.Dir(), "package.json"), []byte(`{"name":"memory","main":"x.js"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.NativeSupports(p.Dir()) {
		t.Fatal("NativeSupports = true for a package.json without exports")
	}
	if err := os.WriteFile(filepath.Join(p.Dir(), "package.json"), []byte(`{"name":"memory","exports":{".":"./x.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !a.NativeSupports(p.Dir()) {
		t.Fatal("NativeSupports = false for a package.json with exports")
	}

	config := filepath.Join(ws, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"plugins":["someone-elses-plugin"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := a.NativeRegister(context.Background(), p)
	if err != nil {
		t.Fatalf("NativeRegister: %v", err)
	}
	read := func() []string {
		raw, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ Plugins []string }
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Plugins
	}
	if got := read(); len(got) != 2 || got[1] != p.Dir() {
		t.Fatalf("plugins = %v; want the user's entry then %s", got, p.Dir())
	}
	if err := a.NativeUnregister(context.Background(), p); err != nil {
		t.Fatalf("NativeUnregister: %v", err)
	}
	if got := read(); len(got) != 1 || got[0] != "someone-elses-plugin" {
		t.Fatalf("after unregister plugins = %v; want only the user's entry", got)
	}
}

func TestNative_SupportsARootEntryFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.ts"), []byte("export default {}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !(&opencode.Adapter{}).NativeSupports(dir) {
		t.Fatal("NativeSupports = false for a folder with index.ts")
	}
}

// A folder's plugin goes where OpenCode scans, which wins over the user's
// `plugins` array; removing a per-Environment one drops its array entry only.
func TestNative_FolderPlacesACopy(t *testing.T) {
	a := &opencode.Adapter{}
	ws := t.TempDir()
	p := adapter.NativePlugin{Name: "memory", ToolRoot: ws, Changed: true,
		Root: adapter.NativeRoot(filepath.Join(ws, ".ach"), "opencode")}
	old := adapter.NativePlugin{Env: "dev", Name: "memory", ToolRoot: ws,
		Root: filepath.Join(ws, ".ach", "dev", "native", "opencode")}
	if err := os.MkdirAll(p.Dir(), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Dir(), "index.js"), []byte("export default {}"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(ws, ".opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"plugins":["`+old.Dir()+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.NativeRegister(context.Background(), p); err != nil {
		t.Fatalf("NativeRegister: %v", err)
	}
	if err := a.NativeUnregister(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Error("the per-Environment entry was left in opencode.json")
	}
	copied := filepath.Join(ws, ".opencode", "plugins", "memory", "index.js")
	if _, err := os.Stat(copied); err != nil {
		t.Fatalf("no copy where OpenCode scans: %v", err)
	}
	if err := a.NativeUnregister(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws, ".opencode")); !os.IsNotExist(err) {
		t.Error(".opencode was left behind although it held only this plugin")
	}
}
