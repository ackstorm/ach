// SPDX-License-Identifier: Apache-2.0

package gitignore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSet(t *testing.T) {
	block := func(entries ...string) string {
		out := beginMarker + "\n"
		for _, e := range entries {
			out += e + "\n"
		}
		return out + endMarker + "\n"
	}
	const user = "# my stuff\nnode_modules/\n"
	for name, tc := range map[string]struct {
		before, after string // "" is no file
		entries       []string
	}{
		"creates the file":             {"", block("/.ach/", "/.mcp.json"), []string{".mcp.json", ".ach/"}},
		"appends to the user's file":   {user, user + "\n" + block("/.ach/"), []string{".ach/"}},
		"replaces the old entries":     {"top\n" + block("/.ach/", "/.claude/", ".mcp.json") + "end\n", "top\n" + block("/.ach/") + "end\n", []string{".ach/"}},
		"is idempotent":                {user + "\n" + block("/.ach/"), user + "\n" + block("/.ach/"), []string{".ach/"}},
		"none removes the block":       {user + "\n" + block("/.ach/"), user, nil},
		"none keeps what follows":      {"top\n" + block("/.ach/") + "end\n", "top\nend\n", nil},
		"none removes a file it owned": {block("/.ach/"), "", nil},
		"none leaves the user's file":  {user, user, nil},
		"none creates nothing":         {"", "", nil},
		"a block with no end is text":  {beginMarker + "\nx\n", beginMarker + "\nx\n\n" + block("/.ach/"), []string{".ach/"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".gitignore")
			if tc.before != "" {
				if err := os.WriteFile(path, []byte(tc.before), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			changed, err := Set(dir, tc.entries)
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.before != tc.after; changed != want {
				t.Errorf("changed = %v, want %v", changed, want)
			}
			got, err := os.ReadFile(path)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if string(got) != tc.after || (tc.after == "") != os.IsNotExist(err) {
				t.Errorf("file = %q, want %q", got, tc.after)
			}
		})
	}
}
