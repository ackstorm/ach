// SPDX-License-Identifier: Apache-2.0

package hydrate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The manifest request names what the run does with it, so the server's audit
// can tell a dry run from an install.
func TestCommit_FetcherSendsIntent(t *testing.T) {
	for _, tc := range []struct {
		dryRun bool
		want   string
	}{{false, "install"}, {true, "preview"}} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.URL.Query().Get("intent")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"schemaVersion":"v1alpha1","environment":"demo","runtime":{"models":[],"mcpServers":[],"a2aAgents":[]},"context":{"prompts":[],"plugins":[],"artifacts":[]}}`))
		}))
		c, err := newCommit(Opts{Output: t.TempDir(), Environment: "demo", BaseURL: srv.URL, Bearer: "pk_test", DryRun: tc.dryRun})
		if err != nil {
			t.Fatalf("newCommit: %v", err)
		}
		if _, err := c.fetcher(context.Background(), "demo"); err != nil {
			t.Fatalf("fetcher: %v", err)
		}
		srv.Close()
		if got != tc.want {
			t.Errorf("dryRun=%v: intent = %q, want %q", tc.dryRun, got, tc.want)
		}
	}
}
