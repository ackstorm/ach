// SPDX-License-Identifier: Apache-2.0

package render

import "strings"

// CatalogView is the slice of one GET /platform/environments row that search
// reads: the Environment's own name + description, the names of what it serves
// and the descriptions of its content, by kind and name.
type CatalogView struct {
	Name         string                       `json:"name"`
	Description  string                       `json:"description,omitempty"`
	Descriptions map[string]map[string]string `json:"descriptions,omitempty"`
	Context      struct {
		Instructions []string `json:"instructions,omitempty"`
		Prompts      []string `json:"prompts,omitempty"`
		Plugins      []string `json:"plugins,omitempty"`
		Artifacts    []string `json:"artifacts,omitempty"`
		Skills       []string `json:"skills,omitempty"`
	} `json:"context"`
	Runtime struct {
		Models     []string `json:"models,omitempty"`
		MCPServers []string `json:"mcpServers,omitempty"`
		A2AAgents  []string `json:"a2aAgents,omitempty"`
	} `json:"runtime"`
}

// CatalogItem is one thing an Environment serves, or the Environment itself.
type CatalogItem struct {
	Kind        string
	Name        string
	Environment string
	Description string
}

// Items lists the Environment and everything it serves.
func (e CatalogView) Items() []CatalogItem {
	items := []CatalogItem{{Kind: "environment", Name: e.Name, Environment: e.Name, Description: e.Description}}
	for _, group := range []struct {
		kind  string
		names []string
	}{
		{"plugin", e.Context.Plugins},
		{"skill", e.Context.Skills},
		{"instruction", e.Context.Instructions},
		{"prompt", e.Context.Prompts},
		{"artifact", e.Context.Artifacts},
		{"mcp", e.Runtime.MCPServers},
		{"model", e.Runtime.Models},
		{"a2a", e.Runtime.A2AAgents},
	} {
		for _, name := range group.names {
			items = append(items, CatalogItem{Kind: group.kind, Name: name, Environment: e.Name,
				Description: e.Descriptions[group.kind][name]})
		}
	}
	return items
}

// MatchTerms reports whether every word in query appears in at least one field.
func MatchTerms(query string, fields ...string) bool {
	terms := strings.Fields(strings.ToLower(query))
	text := strings.ToLower(strings.Join(fields, " "))
	for _, term := range terms {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return len(terms) > 0
}
