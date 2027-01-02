// SPDX-License-Identifier: Apache-2.0

package store

import (
	"reflect"
	"testing"

	"github.com/ackstorm/ach/internal/db"
)

// A marketplace item takes its marketplace's text, and an item with no
// description is absent.
func TestDescribe(t *testing.T) {
	v := RowToView(db.EnvironmentRow{
		ContextSkills:  []string{"pdf", "xlsx@office", "plain"},
		ContextPlugins: []string{"git@tools", "pdf"},
	})
	v.Describe(Descriptions{
		{"skill", "pdf"}:               "Reads PDF files.",
		{"skillmarketplace", "office"}: "Office documents.",
		{"pluginmarketplace", "tools"}: "Developer tools.",
		{"skill", "unused"}:            "Not in this Environment.",
	})
	want := map[string]map[string]string{
		"skill":  {"pdf": "Reads PDF files.", "xlsx@office": "Office documents."},
		"plugin": {"git@tools": "Developer tools."},
	}
	if !reflect.DeepEqual(v.Descriptions, want) {
		t.Errorf("Descriptions = %v, want %v", v.Descriptions, want)
	}
}
