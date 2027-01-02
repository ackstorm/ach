// SPDX-License-Identifier: Apache-2.0

// Package gitignore maintains a marker-bounded block in a project's .gitignore
// with the paths ach-cli keeps out of git: its own .ach/ and every tool config
// file that holds an ACH key in plaintext. Mode 0600 guards such a file against
// other local users; only a .gitignore entry guards against a `git add`.
//
// Every line outside the markers is preserved verbatim. Each entry is anchored
// at the folder that holds the .gitignore: a bare ".mcp.json" would also ignore
// that name in every subfolder.
package gitignore

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ackstorm/ach/internal/cli/state"
)

// The marker lines that bound the ach-cli managed block. They are matched by
// exact (trimmed) line equality, so they MUST stay byte-stable forever —
// changing them would orphan blocks written by older binaries.
const (
	beginMarker = "# BEGIN ach-cli — agent config with embedded credentials, do not commit"
	endMarker   = "# END ach-cli"
)

// Set makes the ach-cli block of <dir>/.gitignore hold exactly entries. With
// none it removes the block, and the file when nothing else is in it. It
// reports whether the file changed.
func Set(dir string, entries []string) (bool, error) {
	path := filepath.Join(dir, ".gitignore")
	changed, empty := false, false
	err := state.RewriteFile(path, 0o644, func(orig []byte) ([]byte, bool, error) {
		next := render(string(orig), entries)
		changed = next != string(orig)
		empty = changed && next == ""
		return []byte(next), changed && !empty, nil
	})
	if err != nil || !empty {
		return changed, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}

// Add puts entry in the ach-cli block of <dir>/.gitignore, keeping the others.
func Add(dir, entry string) error {
	return state.RewriteFile(filepath.Join(dir, ".gitignore"), 0o644, func(orig []byte) ([]byte, bool, error) {
		lines := splitLines(string(orig))
		entries := []string{entry}
		if before, after, ok := cutBlock(lines); ok {
			entries = append(entries, lines[len(before)+1:len(lines)-len(after)-1]...)
		}
		next := render(string(orig), entries)
		return []byte(next), next != string(orig), nil
	})
}

// render returns orig with the managed block holding exactly entries.
func render(orig string, entries []string) string {
	before, after, hadBlock := cutBlock(splitLines(orig))
	if len(entries) == 0 {
		if !hadBlock {
			return orig
		}
		before = trimBlank(before)
		if len(before)+len(after) == 0 {
			return ""
		}
		return strings.Join(append(before, after...), "\n") + "\n"
	}
	anchored := make([]string, len(entries))
	for i, e := range entries {
		anchored[i] = "/" + strings.TrimPrefix(e, "/")
	}
	slices.Sort(anchored)

	out := before
	if !hadBlock {
		if out = trimBlank(out); len(out) > 0 {
			out = append(out, "")
		}
	}
	out = append(out, beginMarker)
	out = append(out, slices.Compact(anchored)...)
	out = append(out, endMarker)
	return strings.Join(append(out, after...), "\n") + "\n"
}

// trimBlank drops trailing blank lines.
func trimBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// splitLines splits s into lines, dropping exactly one trailing newline so a
// normal "a\nb\n" yields ["a","b"] (not a trailing ""). An empty string yields
// a nil slice.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// cutBlock splits lines around the FIRST complete ach-managed marker block,
// returning the lines before the begin marker, the lines after the end marker,
// and whether a complete block was found. A begin marker with no matching end
// marker is no block: the rebuild then appends a fresh one rather than eating
// the rest of the file.
func cutBlock(lines []string) (before, after []string, ok bool) {
	is := func(marker string) func(string) bool {
		return func(l string) bool { return strings.TrimSpace(l) == marker }
	}
	begin := slices.IndexFunc(lines, is(beginMarker))
	if begin < 0 {
		return lines, nil, false
	}
	n := slices.IndexFunc(lines[begin:], is(endMarker))
	if n < 0 {
		return lines, nil, false
	}
	return slices.Clone(lines[:begin]), lines[begin+n+1:], true
}
