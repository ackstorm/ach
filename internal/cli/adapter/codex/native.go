// SPDX-License-Identifier: Apache-2.0

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/state"
)

// Codex loads a plugin from its own per-user cache, filled by `codex plugin
// add` from a marketplace, when a config.toml enables it. A trusted folder's
// .codex/config.toml overrides the user's, so a folder enables its own copy
// there and turns the user's off. Codex before 0.151.0 ignores the folder's.
const (
	nativeBin      = "codex"
	nativeListing  = ".agents/plugins/marketplace.json"
	nativeMinMinor = 151
)

var codexVersion = regexp.MustCompile(`codex-cli (\d+)\.(\d+)\.\d+`)

func (a *Adapter) NativeSupports(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".codex-plugin", "plugin.json"))
	return err == nil
}

func (a *Adapter) NativeRegister(ctx context.Context, p adapter.NativePlugin) (string, error) {
	names, err := p.Names()
	if err != nil {
		return "", err
	}
	if err := writeNativeListing(p, names); err != nil {
		return "", err
	}
	if p.Global {
		if !p.Changed {
			return "", nil
		}
		return "Codex may ask you to approve the hooks of " + p.Name, addNative(ctx, nil, p)
	}
	if p.Changed {
		if err := a.fillCache(ctx, p); err != nil {
			return "", err
		}
	}
	err = editFolderConfig(p, func(doc map[string]any) (bool, error) {
		changed, err := setEnabled(doc, p, true)
		if g, ok := p.GlobalCopy(); ok && err == nil {
			var off bool
			off, err = setEnabled(doc, g, false)
			changed = changed || off
		}
		return changed, err
	})
	return "Codex loads " + p.Name + " once you trust this folder, and may ask you to approve its hooks", err
}

func (a *Adapter) NativeUnregister(ctx context.Context, p adapter.NativePlugin) error {
	rest, err := p.Others()
	if err != nil {
		return err
	}
	mkt := p.Marketplace()
	if _, err := adapter.RunTool(ctx, nil, nativeBin, "plugin", "remove", p.Name+"@"+mkt); err != nil {
		return err
	}
	if !p.Global {
		err := editFolderConfig(p, func(doc map[string]any) (bool, error) {
			changed := dropEnabled(doc, p)
			if g, ok := p.GlobalCopy(); ok {
				changed = dropEnabled(doc, g) || changed
			}
			return changed, nil
		})
		if err != nil {
			return err
		}
	}
	if len(rest) > 0 {
		return writeNativeListing(p, rest)
	}
	// `marketplace remove` exits 1 for a name Codex does not have, as after a
	// folder install, so its failure is not an error here.
	_, _ = adapter.RunTool(ctx, nil, nativeBin, "plugin", "marketplace", "remove", mkt)
	return os.RemoveAll(filepath.Join(p.Root, ".agents"))
}

// addNative installs the plugin in the Codex home env selects.
func addNative(ctx context.Context, env []string, p adapter.NativePlugin) error {
	if _, err := adapter.RunTool(ctx, env, nativeBin, "plugin", "marketplace", "add", p.Root); err != nil {
		return err
	}
	_, err := adapter.RunTool(ctx, env, nativeBin, "plugin", "add", p.Name+"@"+p.Marketplace())
	return err
}

// fillCache puts the plugin in the user's plugin cache without enabling it in
// the user's config: `codex plugin add` always does both, so it runs in a
// throwaway Codex home.
func (a *Adapter) fillCache(ctx context.Context, p adapter.NativePlugin) error {
	out, err := adapter.RunTool(ctx, nil, nativeBin, "--version")
	if err != nil {
		return err
	}
	if version, ok := perFolderPlugins(out); !ok {
		return fmt.Errorf("%s: %w: a plugin of one folder needs Codex 0.%d.0 or later; update Codex, or hydrate with -g",
			version, adapter.ErrToolTooOld, nativeMinMinor)
	}
	tmp, err := os.MkdirTemp(p.Root, ".codex-home-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := addNative(ctx, []string{"CODEX_HOME=" + tmp}, p); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	rel := filepath.Join("plugins", "cache", p.Marketplace(), p.Name)
	return adapter.CopyTree(filepath.Join(tmp, rel),
		filepath.Join(adapter.ResolveDest(home, adapter.RemapGlobalPath(a.ID(), home, ".codex/")), rel))
}

// perFolderPlugins reads the output of `codex --version`, which may hold
// warnings too.
func perFolderPlugins(out string) (version string, ok bool) {
	m := codexVersion.FindStringSubmatch(out)
	if m == nil {
		return "codex of unknown version", false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return m[0], major > 0 || minor >= nativeMinMinor
}

func editFolderConfig(p adapter.NativePlugin, edit func(doc map[string]any) (bool, error)) error {
	path := adapter.ResolveDest(p.ToolRoot, configTOMLPath)
	if err := state.CheckContained(p.ToolRoot, path); err != nil {
		return err
	}
	return adapter.EditDoc(path, edit)
}

func setEnabled(doc map[string]any, p adapter.NativePlugin, on bool) (bool, error) {
	plugins, err := adapter.JSONObject(doc, "plugins")
	if err != nil {
		return false, err
	}
	entry, err := adapter.JSONObject(plugins, p.Name+"@"+p.Marketplace())
	if err != nil || entry["enabled"] == on {
		return false, err
	}
	entry["enabled"] = on
	return true, nil
}

// dropEnabled undoes setEnabled and keeps what the user added to the entry.
func dropEnabled(doc map[string]any, p adapter.NativePlugin) bool {
	plugins, _ := doc["plugins"].(map[string]any)
	key := p.Name + "@" + p.Marketplace()
	entry, ok := plugins[key].(map[string]any)
	if !ok {
		return false
	}
	delete(entry, "enabled")
	if len(entry) == 0 {
		delete(plugins, key)
	}
	if len(plugins) == 0 {
		delete(doc, "plugins")
	}
	return true
}

func writeNativeListing(p adapter.NativePlugin, names []string) error {
	type source struct {
		Source string `json:"source"`
		Path   string `json:"path"`
	}
	type entry struct {
		Name     string            `json:"name"`
		Source   source            `json:"source"`
		Policy   map[string]string `json:"policy"`
		Category string            `json:"category"`
	}
	listing := struct {
		Name      string            `json:"name"`
		Interface map[string]string `json:"interface"`
		Plugins   []entry           `json:"plugins"`
	}{Name: p.Marketplace(), Interface: map[string]string{"displayName": "ACH"}}
	for _, n := range names {
		listing.Plugins = append(listing.Plugins, entry{
			Name:     n,
			Source:   source{Source: "local", Path: "./plugins/" + n},
			Policy:   map[string]string{"installation": "AVAILABLE", "authentication": "ON_INSTALL"},
			Category: "Productivity",
		})
	}
	out, err := json.MarshalIndent(listing, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(p.Root, nativeListing)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return state.WriteAtomic(path, append(out, '\n'), 0o644)
}
