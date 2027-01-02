// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/gitignore"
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

// The entry is there before the file with the key, so a run that fails after
// writing it leaves no key git would add.
func TestPublishRuntimeFile_IgnoresKeyFirst(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".gitignore", "dist/\n")
	if _, err := gitignore.Set(root, []string{".ach/"}); err != nil {
		t.Fatal(err)
	}
	publish := func(d *adapterDispatcherImpl, path, body string) string {
		t.Helper()
		if _, err := d.publishRuntimeFile(adapter.FileWrite{Path: path, Content: []byte(body)}, nil, root); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, ".gitignore"))
		if err != nil {
			t.Fatal(err)
		}
		return string(got)
	}
	key := "ek-" + strings.Repeat("a", 64)
	if got := publish(&adapterDispatcherImpl{}, "plain.json", "{}"); strings.Contains(got, "plain.json") {
		t.Errorf("a file with no key is ignored: %q", got)
	}
	if got := publish(&adapterDispatcherImpl{dryRun: true}, "dry.json", key); strings.Contains(got, "dry.json") {
		t.Errorf("a dry run wrote .gitignore: %q", got)
	}
	got := publish(&adapterDispatcherImpl{}, ".mcp.json", key)
	if !strings.HasPrefix(got, "dist/\n") || !strings.Contains(got, "\n/.ach/\n/.mcp.json\n") {
		t.Errorf(".gitignore = %q", got)
	}
}
