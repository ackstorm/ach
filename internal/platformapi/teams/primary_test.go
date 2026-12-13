// SPDX-License-Identifier: Apache-2.0

package teams

import (
	"slices"
	"testing"
)

func TestPrimary(t *testing.T) {
	depts := []string{"growth", "dream", "run"}
	tests := []struct {
		name, fixed string
		depts       []string
		member      []string
		want        string
	}{
		{"fixed wins while the user is in it", "run", depts, []string{"default", "run", "dream"}, "run"},
		{"fixed is ignored once the user left it", "growth", depts, []string{"default", "run", "dream"}, "dream"},
		{"first department in list order, not join order", "", depts, []string{"run", "dream"}, "dream"},
		{"a team outside the list never wins over a department", "", depts, []string{"team-leaders", "run"}, "run"},
		{"no department matches: the first team joined", "", depts, []string{"default", "team-leaders"}, "default"},
		{"no list: the first team joined", "", nil, []string{"default", "run"}, "default"},
		{"shell teams never count", "", nil, []string{"ach-user-a@b.c", "ach-env-x", "run"}, "run"},
		{"a shell team cannot be fixed", "ach-env-x", nil, []string{"ach-env-x", "run"}, "run"},
		{"no team", "", depts, nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Primary(tc.fixed, tc.depts, tc.member); got != tc.want {
				t.Fatalf("Primary = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseDepartments(t *testing.T) {
	if got, err := ParseDepartments(""); err != nil || got != nil {
		t.Fatalf(`"" = %v, %v`, got, err)
	}
	got, err := ParseDepartments(`["growth","run"]`)
	if err != nil || !slices.Equal(got, []string{"growth", "run"}) {
		t.Fatalf("= %v, %v", got, err)
	}
	for _, bad := range []string{`{"a":1}`, `["a",""]`, `["a","a"]`, `not json`} {
		if _, err := ParseDepartments(bad); err == nil {
			t.Errorf("ParseDepartments(%q): no error", bad)
		}
	}
}
