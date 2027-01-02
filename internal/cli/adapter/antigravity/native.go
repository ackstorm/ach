// SPDX-License-Identifier: Apache-2.0

package antigravity

import (
	"context"
	"os"
	"path/filepath"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/state"
)

// Antigravity loads every plugin folder under .agents/plugins (workspace) or
// its per-user plugin directory, so installing is placing a copy there. A
// symlink is not used: Antigravity did not load one reliably.
const nativeDirPrefix = ".agents/plugins/"

// NativeSupports reports an Antigravity plugin manifest.
func (a *Adapter) NativeSupports(dir string) bool {
	for _, rel := range []string{filepath.Join(".antigravity-plugin", "plugin.json"), "plugin.json"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
			return true
		}
	}
	return false
}

func (a *Adapter) nativeDest(p adapter.NativePlugin) (string, error) {
	rel := nativeDirPrefix + p.Name
	if p.Global {
		return adapter.ResolveDest(p.ToolRoot, adapter.RemapGlobalPath(a.ID(), p.ToolRoot, rel)), nil
	}
	dest := adapter.ResolveDest(p.ToolRoot, rel)
	return dest, state.CheckContained(p.ToolRoot, dest)
}

func (a *Adapter) NativeRegister(_ context.Context, p adapter.NativePlugin) (string, error) {
	dest, err := a.nativeDest(p)
	if err != nil {
		return "", err
	}
	return "", p.PlaceCopy(dest)
}

func (a *Adapter) NativeUnregister(_ context.Context, p adapter.NativePlugin) error {
	dest, err := a.nativeDest(p)
	if err != nil {
		return err
	}
	return p.RemoveCopy(dest)
}
