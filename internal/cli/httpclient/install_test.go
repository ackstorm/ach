// SPDX-License-Identifier: Apache-2.0

package httpclient

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// Install falls back to the older route only when the server lacks the route,
// not when it lacks the Environment.
func TestInstallRoute(t *testing.T) {
	for name, tc := range map[string]struct {
		code string // of the 404 /platform/install answers, "" for a 200
		want []string
	}{
		"current server":      {"", []string{"/platform/install/version"}},
		"older server":        {"not_found", []string{"/platform/install/version", "/platform/hydrate/version"}},
		"unknown Environment": {"environment_not_found", []string{"/platform/install/version"}},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.URL.Path)
				if tc.code != "" && r.URL.Path == "/platform/install/version" {
					w.WriteHeader(http.StatusNotFound)
					_, _ = fmt.Fprintf(w, `{"error":{"code":%q}}`, tc.code)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTPClient: srv.Client()}
			resp, err := c.Install(t.Context(), "/version", nil)
			if (err != nil) != (tc.code == "environment_not_found") {
				t.Fatalf("err = %v", err)
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !slices.Equal(asked, tc.want) {
				t.Errorf("asked %v, want %v", asked, tc.want)
			}
		})
	}
}
