// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"os"
	"path/filepath"
	"regexp"

	"github.com/ackstorm/ach/internal/cli/gitignore"
	"github.com/ackstorm/ach/internal/cli/state"
)

// plaintextKey matches an ACH key in a file.
var plaintextKey = regexp.MustCompile(`\b[ep]k-[A-Za-z0-9_-]{64}`)

// UpdateGitignore makes the ach-cli block of root's .gitignore match what the
// state files under root/.ach record: .ach/ and each tool config file that
// holds a key. With no Environment left it removes the block. It reports
// whether the file changed and the files that hold a key.
func UpdateGitignore(root string) (changed bool, keyed []string, err error) {
	envs, err := os.ReadDir(filepath.Join(root, ".ach"))
	if err != nil && !os.IsNotExist(err) {
		return false, nil, err
	}
	var entries []string
	seen := map[string]bool{}
	for _, env := range envs {
		paths, err := state.ListStatePaths(root, env.Name(), false)
		if err != nil {
			continue // not an Environment's folder
		}
		for _, p := range paths {
			if len(entries) == 0 {
				entries = append(entries, ".ach/")
			}
			f, err := state.Load(p)
			if err != nil {
				return false, nil, err
			}
			if f == nil {
				continue
			}
			for _, e := range f.Adapter.Files {
				if seen[e.Target] || filepath.IsAbs(e.Target) {
					continue
				}
				seen[e.Target] = true
				body, err := os.ReadFile(filepath.Join(root, e.Target)) // #nosec G304 — a tool config file ach-cli wrote
				if err == nil && plaintextKey.Match(body) {
					keyed = append(keyed, filepath.ToSlash(e.Target))
				}
			}
		}
	}
	changed, err = gitignore.Set(root, append(entries, keyed...))
	return changed, keyed, err
}
