// SPDX-License-Identifier: Apache-2.0

package evidence

import (
	"errors"
	"testing"
)

func TestNewUserScopeNormalisesAndRejectsEmpty(t *testing.T) {
	s, err := NewUserScope("  Ana@Corp.COM ")
	if err != nil || s.Email() != "ana@corp.com" {
		t.Fatalf("%v %q", err, s.Email())
	}
	if _, err := NewUserScope(" "); !errors.Is(err, ErrNoScope) {
		t.Fatalf("empty must be ErrNoScope, got %v", err)
	}
}

func TestOrgScopeReadsEveryRowOfTheProjects(t *testing.T) {
	s := NewOrgScope()
	if !s.Valid() || !s.Org() || s.Email() != "" {
		t.Fatalf("org scope: valid=%v org=%v email=%q", s.Valid(), s.Org(), s.Email())
	}
	if (Scope{}).Valid() {
		t.Fatal("the zero Scope must stay invalid")
	}
	params := map[string]string{}
	got := Scoped("__SCOPE__|__UNOWNED_SCOPE__|__KEY_OWNER_SCOPE__", []string{"p1", "p2"}, s, params)
	want := "project_id={project0:String} OR project_id={project1:String}"
	if got != want+"|"+want+"|"+want {
		t.Fatalf("org Scoped = %q", got)
	}
	if params["project0"] != "p1" || params["project1"] != "p2" {
		t.Fatalf("params = %v", params)
	}
}

func TestTeamScopeReadsItsMembersOnly(t *testing.T) {
	s := NewTeamScope([]string{" Ana@X.com ", "", "o'neil@x.com"})
	if m, team := s.Members(); !team || len(m) != 2 || m[0] != "ana@x.com" || !s.Org() || !s.Valid() {
		t.Fatalf("team scope: %v %v", m, team)
	}
	params := map[string]string{}
	got := Scoped("__SCOPE__|__UNOWNED_SCOPE__", []string{"p1"}, s, params)
	if got != "(project_id={project0:String} AND has({members:Array(String)}, user_id))|project_id={project0:String}" {
		t.Fatalf("team Scoped = %q", got)
	}
	if params["members"] != `['ana@x.com','o\'neil@x.com']` {
		t.Fatalf("members param = %s", params["members"])
	}
	if m, team := NewOrgScope().Members(); team || m != nil {
		t.Fatal("the org scope is no team")
	}
}
