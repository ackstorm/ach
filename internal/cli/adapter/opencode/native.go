// SPDX-License-Identifier: Apache-2.0

package opencode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/merge"
	"github.com/ackstorm/ach/internal/cli/state"
)

// OpenCode 2 loads a plugin folder listed in the `plugins` array of its config,
// and reloads it when the config or the folder changes.
const nativeArrayKey = "plugins"

// NativeSupports mirrors how OpenCode 2 resolves a local plugin folder: through
// package.json `exports`, else a root `server` or `index` file. `main` alone
// is not used for a folder.
func (a *Adapter) NativeSupports(dir string) bool {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json")) // #nosec G304 — a file of the plugin ach-cli extracted
	if err == nil {
		var pkg struct {
			Exports json.RawMessage `json:"exports"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Exports) > 0 {
			return true
		}
	}
	for _, name := range []string{"server.js", "server.ts", "index.js", "index.ts"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func (a *Adapter) nativeConfig(p adapter.NativePlugin) string {
	rel := configJSONPath
	if p.Global {
		rel = adapter.RemapGlobalPath(a.ID(), p.ToolRoot, rel)
	}
	return adapter.ResolveDest(p.ToolRoot, rel)
}

// nativeCopy is the folder's own plugin directory, which OpenCode scans. Of two
// plugins with one id OpenCode keeps the first: a scanned one comes before the
// user's `plugins` array, and that array before the folder's.
func nativeCopy(p adapter.NativePlugin) (string, error) {
	dest := adapter.ResolveDest(p.ToolRoot, ".opencode/plugins/"+p.Name)
	return dest, state.CheckContained(p.ToolRoot, dest)
}

func (a *Adapter) NativeRegister(_ context.Context, p adapter.NativePlugin) (string, error) {
	if !p.Global {
		dest, err := nativeCopy(p)
		if err != nil {
			return "", err
		}
		return "", p.PlaceCopy(dest)
	}
	return "", adapter.EditDoc(a.nativeConfig(p), func(doc map[string]any) (bool, error) {
		return merge.EnsureArrayEntry(doc, nativeArrayKey, p.Dir())
	})
}

func (a *Adapter) NativeUnregister(_ context.Context, p adapter.NativePlugin) error {
	if !p.Global {
		dest, err := nativeCopy(p)
		if err != nil {
			return err
		}
		if err := p.RemoveCopy(dest); err != nil {
			return err
		}
	}
	return adapter.EditDoc(a.nativeConfig(p), func(doc map[string]any) (bool, error) {
		return merge.RemoveArrayEntry(doc, nativeArrayKey, p.Dir())
	})
}
