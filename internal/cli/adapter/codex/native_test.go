// SPDX-License-Identifier: Apache-2.0

package codex_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/adapter/codex"
)

// fakeCodex replaces adapter.RunTool with a Codex of the given version and
// returns the commands it saw; `plugin add` fills the cache of its CODEX_HOME.
func fakeCodex(t *testing.T, version string) *[]string {
	t.Helper()
	var calls []string
	prev := adapter.RunTool
	adapter.RunTool = func(_ context.Context, env []string, bin string, args ...string) (string, error) {
		home := ""
		for _, kv := range env {
			home, _ = strings.CutPrefix(kv, "CODEX_HOME=")
		}
		call := bin + " " + strings.Join(args, " ")
		if home != "" {
			call = "[throwaway] " + call
		}
		calls = append(calls, call)
		if args[0] == "--version" {
			return "WARNING: noise\ncodex-cli " + version + "\n", nil
		}
		if home != "" && args[1] == "add" {
			name, mkt, _ := strings.Cut(args[2], "@")
			dir := filepath.Join(home, "plugins", "cache", mkt, name, "1.0.0")
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return "", err
			}
			return "", os.WriteFile(filepath.Join(dir, "x"), nil, 0o600)
		}
		return "", nil
	}
	t.Cleanup(func() { adapter.RunTool = prev })
	return &calls
}

// nativePlugin lays out one plugin in scope and returns it with its home.
func nativePlugin(t *testing.T, global bool) (p adapter.NativePlugin, home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	root := home
	if !global {
		root = t.TempDir()
	}
	p = adapter.NativePlugin{Name: "memory", ToolRoot: root, Global: global, Changed: true,
		Root: adapter.NativeRoot(filepath.Join(root, ".ach"), "codex")}
	if err := os.MkdirAll(filepath.Join(p.Dir(), ".codex-plugin"), 0o750); err != nil {
		t.Fatal(err)
	}
	return p, home
}

func TestNative_FolderEnablesItsCopyAndTurnsTheGlobalOff(t *testing.T) {
	a := &codex.Adapter{}
	calls := fakeCodex(t, "0.151.0")
	p, home := nativePlugin(t, false)
	g, _ := p.GlobalCopy()
	id, gid := "memory@"+p.Marketplace(), "memory@"+g.Marketplace()
	userConfig, config := filepath.Join(home, ".codex", "config.toml"), filepath.Join(p.ToolRoot, ".codex", "config.toml")
	const users = "# mine\nmodel = \"x\"\n"
	const folders = "[plugins]\n  [plugins.\"other@theirs\"]\n    enabled = true\n"
	for path, body := range map[string]string{userConfig: users, config: folders} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := a.NativeRegister(context.Background(), p); err != nil {
		t.Fatalf("NativeRegister: %v", err)
	}
	want := []string{"codex --version", "[throwaway] codex plugin marketplace add " + p.Root, "[throwaway] codex plugin add " + id}
	if !slices.Equal(*calls, want) {
		t.Errorf("commands = %q\nwant %q", *calls, want)
	}
	if got, _ := os.ReadFile(userConfig); string(got) != users {
		t.Errorf("the user's config changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "plugins", "cache", p.Marketplace(), "memory", "1.0.0", "x")); err != nil {
		t.Errorf("the plugin is not in the user's cache: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(p.Root, ".codex-home-*")); len(left) != 0 {
		t.Errorf("the throwaway Codex home was left behind: %v", left)
	}
	got, _ := os.ReadFile(config)
	for _, s := range []string{"[plugins.\"" + id + "\"]\n    enabled = true", "[plugins.\"" + gid + "\"]\n    enabled = false", "other@theirs"} {
		if !strings.Contains(string(got), s) {
			t.Errorf("folder config misses %q:\n%s", s, got)
		}
	}

	// Unchanged: no command, and a removed entry comes back.
	*calls, p.Changed = nil, false
	if err := os.WriteFile(config, []byte(folders), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.NativeRegister(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(config); len(*calls) != 0 || !strings.Contains(string(got), id) {
		t.Errorf("an unchanged plugin ran %q and left\n%s", *calls, got)
	}

	if err := a.NativeUnregister(context.Background(), p); err != nil {
		t.Fatalf("NativeUnregister: %v", err)
	}
	if got, _ := os.ReadFile(config); string(got) != folders {
		t.Errorf("after unregister the folder config = %q; want %q", got, folders)
	}
	if !slices.Contains(*calls, "codex plugin remove "+id) {
		t.Errorf("commands = %q; want the cached copy removed", *calls)
	}
}

func TestNative_FolderNeedsACodexThatReadsItsConfig(t *testing.T) {
	a := &codex.Adapter{}
	for version, ok := range map[string]bool{"0.150.9": false, "0.151.0": true, "1.0.0": true, "dev": false} {
		fakeCodex(t, version)
		p, _ := nativePlugin(t, false)
		_, err := a.NativeRegister(context.Background(), p)
		if ok != (err == nil) || !ok && !errors.Is(err, adapter.ErrToolTooOld) {
			t.Errorf("Codex %s: NativeRegister = %v; want supported = %v", version, err, ok)
		}
		if err != nil && strings.Contains(err.Error(), "noise") {
			t.Errorf("Codex %s: the error repeats the whole output: %v", version, err)
		}
		_, statErr := os.Stat(filepath.Join(p.ToolRoot, ".codex", "config.toml"))
		if ok != (statErr == nil) {
			t.Errorf("Codex %s: folder config stat = %v", version, statErr)
		}
	}
}

func TestNative_GlobalInstallsThroughCodexItself(t *testing.T) {
	a := &codex.Adapter{}
	calls := fakeCodex(t, "0.140.0")
	p, _ := nativePlugin(t, true)
	if a.NativeSupports(p.Dir()) {
		t.Fatal("NativeSupports = true without .codex-plugin/plugin.json")
	}
	if err := os.WriteFile(filepath.Join(p.Dir(), ".codex-plugin", "plugin.json"), []byte(`{"name":"memory"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !a.NativeSupports(p.Dir()) {
		t.Fatal("NativeSupports = false with .codex-plugin/plugin.json")
	}

	if _, err := a.NativeRegister(context.Background(), p); err != nil {
		t.Fatalf("NativeRegister: %v", err)
	}
	mkt := p.Marketplace()
	want := []string{"codex plugin marketplace add " + p.Root, "codex plugin add memory@" + mkt}
	if !slices.Equal(*calls, want) {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
	raw, err := os.ReadFile(filepath.Join(p.Root, ".agents", "plugins", "marketplace.json"))
	if err != nil {
		t.Fatal(err)
	}
	var listing struct {
		Name    string
		Plugins []struct {
			Name   string
			Source struct{ Source, Path string }
		}
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Name != mkt || len(listing.Plugins) != 1 || listing.Plugins[0].Source.Path != "./plugins/memory" || listing.Plugins[0].Source.Source != "local" {
		t.Fatalf("listing = %+v", listing)
	}

	// An unchanged tree costs no command.
	*calls = nil
	p.Changed = false
	if _, err := a.NativeRegister(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 0 {
		t.Errorf("an unchanged plugin ran %v", *calls)
	}

	*calls = nil
	if err := a.NativeUnregister(context.Background(), p); err != nil {
		t.Fatalf("NativeUnregister: %v", err)
	}
	want = []string{"codex plugin remove memory@" + mkt, "codex plugin marketplace remove " + mkt}
	if !slices.Equal(*calls, want) {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
	if _, err := os.Stat(filepath.Join(p.Root, ".agents")); !os.IsNotExist(err) {
		t.Error("the listing of an empty marketplace was left behind")
	}
}
