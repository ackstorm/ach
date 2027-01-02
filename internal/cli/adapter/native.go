// SPDX-License-Identifier: Apache-2.0

package adapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ackstorm/ach/internal/cli/merge"
	"github.com/ackstorm/ach/internal/cli/state"
)

// NativeTarget is implemented by adapters whose tool loads a whole plugin
// from a folder through its own plugin system. The plugin tree is never
// transformed: the tool reads the manifest the plugin ships for it.
type NativeTarget interface {
	// NativeSupports reports whether the plugin tree at dir carries this
	// tool's own plugin manifest.
	NativeSupports(dir string) bool
	// NativeRegister makes the tool load the plugin and returns what the
	// user still has to do, if anything. It is idempotent and runs once the
	// tree is in place.
	NativeRegister(ctx context.Context, p NativePlugin) (note string, err error)
	// NativeUnregister undoes NativeRegister. It is idempotent and runs
	// before the tree is removed.
	NativeUnregister(ctx context.Context, p NativePlugin) error
}

// NativePlugin locates one natively delivered plugin. Root holds every native
// plugin of one scope (a folder, or the user under --global) for one tool, as
// Root/plugins/<Name>: the Environments of a scope share one copy per name.
type NativePlugin struct {
	// Env is set only for a plugin stored under its Environment's own folder,
	// .ach/<env>/native, which is read to remove it.
	Env, Name string
	Root      string // absolute
	ToolRoot  string // absolute: the workspace, or the home directory under --global
	Global    bool
	// Changed is false when the tool already holds this exact tree.
	Changed bool
}

// NativeRoot is the Root of a tool's native plugins in the scope whose state
// lives under achRoot (<folder>/.ach or ~/.ach). No Environment name starts
// with a dot.
func NativeRoot(achRoot, tool string) string { return filepath.Join(achRoot, ".native", tool) }

// GlobalCopy locates the copy a --global hydrate makes of this plugin, present
// or not, so a folder can turn it off. ok is false for that copy itself.
func (p NativePlugin) GlobalCopy() (g NativePlugin, ok bool) {
	home, err := os.UserHomeDir()
	if err != nil || p.Global || p.Env != "" {
		return NativePlugin{}, false
	}
	g = NativePlugin{Name: p.Name, ToolRoot: home, Global: true,
		Root: NativeRoot(filepath.Join(home, ".ach"), filepath.Base(p.Root))}
	return g, g.Root != p.Root
}

// Dir is the plugin's own folder.
func (p NativePlugin) Dir() string { return filepath.Join(p.Root, "plugins", p.Name) }

var notMarketplaceChar = regexp.MustCompile(`[^a-z0-9-]+`)

// Marketplace names Root for the tools that load plugins through a
// marketplace. Claude Code and Codex key a marketplace by name for the whole
// user, so the hash keeps two folders holding the same plugin apart.
func (p NativePlugin) Marketplace() string {
	sum := sha256.Sum256([]byte(p.Root))
	name := "ach-"
	if p.Env != "" {
		name += notMarketplaceChar.ReplaceAllString(strings.ToLower(p.Env), "-") + "-"
	}
	return name + hex.EncodeToString(sum[:4])
}

// Names lists the plugins present under Root, sorted.
func (p NativePlugin) Names() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(p.Root, "plugins"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Others lists the plugins under Root other than this one, sorted.
func (p NativePlugin) Others() ([]string, error) {
	names, err := p.Names()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(names, func(n string) bool { return n == p.Name }), nil
}

// EditDoc applies edit to the JSON or TOML (.toml) document stored at path and
// removes the file when it ends up empty. A missing file is an empty document.
func EditDoc(path string, edit func(doc map[string]any) (changed bool, err error)) error {
	empty, isTOML := false, filepath.Ext(path) == ".toml"
	err := state.RewriteFile(path, 0o600, func(cur []byte) ([]byte, bool, error) {
		doc, err := merge.ParseDoc(cur, isTOML)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		changed, err := edit(doc)
		if err != nil || !changed {
			return nil, false, err
		}
		empty = len(doc) == 0
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return nil, false, err
		}
		out, err := merge.EncodeDoc(doc, isTOML)
		return out, true, err
	})
	if err == nil && empty {
		if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return rerr
		}
	}
	return err
}

// JSONObject returns the object at doc[key], creating it when absent. A value
// of another type is an error, never replaced.
func JSONObject(doc map[string]any, key string) (map[string]any, error) {
	switch v := doc[key].(type) {
	case nil:
		obj := map[string]any{}
		doc[key] = obj
		return obj, nil
	case map[string]any:
		return v, nil
	default:
		return nil, fmt.Errorf("%q is not an object", key)
	}
}

// ErrToolMissing reports that a tool's own command is not on PATH.
var ErrToolMissing = errors.New("not found on PATH")

// ErrToolTooOld reports that the installed tool cannot load a plugin for one
// folder only.
var ErrToolTooOld = errors.New("too old")

// RunTool runs a tool's own command with env added to the environment and
// returns its output; the error carries the last output line. Tests replace it.
var RunTool = func(ctx context.Context, env []string, bin string, args ...string) (string, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%s: %w", bin, ErrToolMissing)
	}
	cmd := exec.CommandContext(ctx, path, args...) // #nosec G204 — a fixed tool name and arguments ach-cli builds
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
		return "", fmt.Errorf("%s %s: %w: %s", bin, strings.Join(args, " "), err, lines[len(lines)-1])
	}
	return string(out), nil
}

// nativeMarker tells a copy ach-cli placed from a folder the user made. It
// holds the path of the plugin it is a copy of.
const nativeMarker = ".ach-native"

// PlaceCopy puts a copy of the plugin at dest, for a tool that loads every
// folder of a plugin directory. A folder ach-cli did not put there is refused.
func (p NativePlugin) PlaceCopy(dest string) error {
	if _, err := os.Stat(dest); err == nil {
		if _, err := os.Stat(filepath.Join(dest, nativeMarker)); err != nil {
			return fmt.Errorf("%s exists and ach-cli did not put it there: remove it or rename the plugin", dest)
		}
		if !p.Changed {
			return nil
		}
	}
	// A copy without its marker would be refused as the user's on every later run.
	err := CopyTree(p.Dir(), dest)
	if err == nil {
		err = os.WriteFile(filepath.Join(dest, nativeMarker), []byte(p.Dir()+"\n"), 0o600)
	}
	if err != nil {
		_ = os.RemoveAll(dest)
	}
	return err
}

// RemoveCopy removes what PlaceCopy put at dest and the folders that leaves
// empty. A copy of another plugin folder that still exists stays.
func (p NativePlugin) RemoveCopy(dest string) error {
	raw, err := os.ReadFile(filepath.Join(dest, nativeMarker)) // #nosec G304 — ach-cli's own marker
	if err != nil {
		return nil
	}
	if src := strings.TrimSpace(string(raw)); src != p.Dir() {
		if _, err := os.Stat(src); err == nil {
			return nil
		}
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	// os.Remove refuses a folder that still holds something.
	parent := filepath.Dir(dest)
	_ = os.Remove(parent)
	_ = os.Remove(filepath.Dir(parent))
	return nil
}

// CopyTree makes dst an exact copy of src: files, permission bits and
// symlinks, with nothing left from a previous copy.
func CopyTree(src, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		info, err := e.Info()
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			return os.MkdirAll(out, 0o750)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, out)
		case !info.Mode().IsRegular():
			return nil
		}
		in, err := os.Open(path) // #nosec G304 — a file of the plugin ach-cli extracted
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		w, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm()) // #nosec G304 — inside a folder ach-cli owns
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, in); err != nil {
			_ = w.Close()
			return err
		}
		return w.Close()
	})
}
