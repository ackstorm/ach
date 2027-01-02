// SPDX-License-Identifier: Apache-2.0

package pi_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/pi"
)

func TestNative_RegistersTheFolderAsAPackage(t *testing.T) {
	a := &pi.Adapter{}
	t.Setenv("HOME", t.TempDir())
	ws := t.TempDir()
	p := adapter.NativePlugin{Name: "memory", ToolRoot: ws,
		Root: adapter.NativeRoot(filepath.Join(ws, ".ach"), "pi")}
	if err := os.MkdirAll(p.Dir(), 0o750); err != nil {
		t.Fatal(err)
	}
	if a.NativeSupports(p.Dir()) {
		t.Fatal("NativeSupports = true without package.json")
	}
	if err := os.WriteFile(filepath.Join(p.Dir(), "package.json"), []byte(`{"name":"memory","pi":{"extensions":["./x.js"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !a.NativeSupports(p.Dir()) {
		t.Fatal("NativeSupports = false for a package.json with a pi key")
	}

	if _, err := a.NativeRegister(context.Background(), p); err != nil {
		t.Fatalf("NativeRegister: %v", err)
	}
	settings := filepath.Join(ws, ".pi", "settings.json")
	g, _ := p.GlobalCopy()
	for range 2 { // a second register adds nothing
		raw, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ Packages []any }
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Packages) != 2 || doc.Packages[0] != p.Dir() {
			t.Fatalf("packages = %v; want %s and the global copy filtered out", doc.Packages, p.Dir())
		}
		off, _ := doc.Packages[1].(map[string]any)
		if ext, ok := off["extensions"].([]any); off["source"] != g.Dir() || !ok || len(ext) != 0 {
			t.Fatalf("second entry = %v; want %s with no resources", off, g.Dir())
		}
		if _, err := a.NativeRegister(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.NativeUnregister(context.Background(), p); err != nil {
		t.Fatalf("NativeUnregister: %v", err)
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Error("settings.json was left behind holding nothing")
	}
}
