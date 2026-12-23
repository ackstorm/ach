// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/cli/adapter"
	"github.com/ackstorm/ach/internal/cli/manifest"
	"github.com/ackstorm/ach/internal/cli/state"
)

// A folder that changes from a personal session to a key, and back, keeps only
// the credential of the last hydrate in each entry. The second run of the same
// hydrate changes nothing.
func TestPublishFile_ChangesCredentialKind(t *testing.T) {
	m := &manifest.Manifest{Environment: "dev", Runtime: &manifest.RuntimeBlock{
		MCPServers: []manifest.ContentRef{{ID: "echo", Endpoint: "https://ach.example/mcp/echo"}}}}
	const key = "ek-test"
	for platform, command := range map[string]string{
		"opencode": `"identity"`, "claude-code": `"headersHelper"`, "codex": "http_headers_helper", "pi": "", "antigravity": "",
	} {
		t.Run(platform, func(t *testing.T) {
			a, ok := adapter.Lookup(platform)
			if !ok {
				t.Fatal("no adapter")
			}
			d, root := &adapterDispatcherImpl{platformID: platform}, t.TempDir()
			hydrate := func(ctx context.Context) string {
				t.Helper()
				fws, err := a.RenderRuntime(ctx, m, nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := d.publishFile(fws[0], &state.FileEntry{}, root); err != nil {
					t.Fatal(err)
				}
				if _, current, err := deepHash(fws[0], filepath.Join(root, fws[0].Path), platform == "codex"); err != nil || !current {
					t.Fatalf("current %v, error %v", current, err)
				}
				body, err := os.ReadFile(filepath.Join(root, fws[0].Path))
				if err != nil {
					t.Fatal(err)
				}
				return string(body)
			}
			personal := adapter.WithMCPToken(context.Background(), "https://ach.example")
			withKey := adapter.WithCredential(context.Background(), key)

			hydrate(personal)
			got := hydrate(withKey)
			if !strings.Contains(got, key) || command != "" && strings.Contains(got, command) {
				t.Errorf("personal, then key:\n%s", got)
			}
			got = hydrate(personal)
			if strings.Contains(got, key) || command != "" && !strings.Contains(got, command) {
				t.Errorf("key, then personal:\n%s", got)
			}
		})
	}
}

// Two Environments share a tool's file: removing one leaves the other's servers
// with the identity they name.
func TestSync_KeepsTheOtherEnvironmentsIdentity(t *testing.T) {
	root := t.TempDir()
	a, _ := adapter.Lookup("opencode")
	d := &adapterDispatcherImpl{platformID: "opencode"}
	ctx := adapter.WithMCPToken(context.Background(), "https://ach.example")
	states := map[string]*state.File{}
	for _, env := range []string{"one", "two"} {
		fws, err := a.RenderRuntime(ctx, &manifest.Manifest{Environment: env, Runtime: &manifest.RuntimeBlock{
			MCPServers: []manifest.ContentRef{{ID: "mcp-" + env, Endpoint: "https://ach.example/mcp/" + env}}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.publishFile(fws[0], nil, root); err != nil {
			t.Fatal(err)
		}
		states[env] = &state.File{Adapter: state.AdapterSection{ID: "opencode", Files: []state.FileEntry{
			{Target: fws[0].Path, Merge: mergeStrDeep, Keys: fws[0].Keys}}}}
	}
	if _, err := Sync(states["one"], &state.File{}, filepath.Join(root, ".ach", "one"), root, SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(root, ".opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(body)
	if strings.Contains(got, "ach-one") || strings.Contains(got, "mcp-one") ||
		!strings.Contains(got, `"identity": "ach-two"`) || !strings.Contains(got, `"ach-two": {`) {
		t.Fatalf("after removing one:\n%s", got)
	}
}
