// SPDX-License-Identifier: Apache-2.0

package render

import (
	"encoding/json"
	"slices"
	"testing"
)

// The JSON is the wire shape GET /platform/environments returns, so the test
// also pins CatalogView's json tags.
func TestCatalogItems(t *testing.T) {
	var env CatalogView
	err := json.Unmarshal([]byte(`{"name":"finops","description":"Cloud cost reports",
	   "context":{"plugins":["costs"],"skills":["budgets"],"instructions":["review"],"prompts":["persona"],"artifacts":["kit"]},
	   "descriptions":{"skill":{"budgets":"Sets a budget"}},
	   "runtime":{"mcpServers":["billing"],"models":["smart"],"a2aAgents":["auditor"]}}`), &env)
	want := []CatalogItem{
		{"environment", "finops", "finops", "Cloud cost reports"},
		{"plugin", "costs", "finops", ""}, {"skill", "budgets", "finops", "Sets a budget"},
		{"instruction", "review", "finops", ""}, {"prompt", "persona", "finops", ""},
		{"artifact", "kit", "finops", ""}, {"mcp", "billing", "finops", ""},
		{"model", "smart", "finops", ""}, {"a2a", "auditor", "finops", ""},
	}
	if got := env.Items(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("items = %v, %v; want %v", got, err, want)
	}
}

func TestMatchTerms(t *testing.T) {
	for query, want := range map[string]bool{"WEB 3d": true, "web": true, "web finops": false, "web,3d": false, "  ": false} {
		if got := MatchTerms(query, "design", "Web and 3D work"); got != want {
			t.Errorf("MatchTerms(%q) = %v", query, got)
		}
	}
}
