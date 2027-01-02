// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"os"
	"path/filepath"
	"testing"
)

// With no Environment left the block goes, and a .gitignore ach-cli created
// with it; the user's own lines stay.
func TestUpdateGitignore_LastEnvironmentRemoved(t *testing.T) {
	for name, user := range map[string]string{"own file": "", "user's file": "node_modules/\n"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ".gitignore")
			if user != "" {
				writeFile(t, root, ".gitignore", user)
			}
			st := writeFile(t, root, ".ach/demo/state-codex.json",
				`{"schemaVersion":"3","environment":"demo","adapter":{"id":"codex"}}`)
			if changed, _, err := UpdateGitignore(root); err != nil || !changed {
				t.Fatalf("install: changed=%v err=%v", changed, err)
			}
			if err := os.Remove(st); err != nil {
				t.Fatal(err)
			}
			if changed, _, err := UpdateGitignore(root); err != nil || !changed {
				t.Fatalf("uninstall: changed=%v err=%v", changed, err)
			}
			got, err := os.ReadFile(path)
			if string(got) != user || os.IsNotExist(err) != (user == "") {
				t.Errorf(".gitignore = %q, %v; want %q", got, err, user)
			}
		})
	}
}
