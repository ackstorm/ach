// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/litellm"
)

func teamsFake(existing ...string) *fakeLiteLLM {
	flm := newFakeLiteLLM()
	flm.listTeamsBehaviour = func(alias string) ([]litellm.TeamListEntry, error) {
		for _, e := range existing {
			if e == alias {
				return []litellm.TeamListEntry{{TeamID: "id-" + alias}}, nil
			}
		}
		return nil, nil
	}
	return flm
}

func TestTeamPolicyExtra(t *testing.T) {
	p := TeamPolicy{
		Default:    []string{"default"},
		ByUser:     map[string][]string{"pepe@x.com": {"run", "default"}},
		BySSOGroup: map[string][]string{"ops@x.com": {"run", "ops"}, "dream@x.com": {"dream"}},
	}
	got := p.extra("Pepe@X.com", []string{"OPS@x.com", "other"})
	want := []string{"run", "ops"} // dedup, "default" dropped, unknown group ignored
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extra = %v, want %v", got, want)
	}
}

func TestProvisionUser_ExtraTeams(t *testing.T) {
	deps := func(flm *fakeLiteLLM) Deps {
		d := provisionDeps(flm)
		d.Teams = TeamPolicy{Default: []string{"default"}, BySSOGroup: map[string][]string{"ops@x.com": {"ops"}, "dream@x.com": {"dream"}}}
		return d
	}
	t.Run("existing team joined, missing team skipped, login ok", func(t *testing.T) {
		flm := teamsFake("default", "ops") // "dream" does not exist
		if _, err := provisionUser(context.Background(), deps(flm), "pepe@x.com", "", []string{"ops@x.com", "dream@x.com"}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(flm.rec.teamMemberAdds, []string{"id-default", "id-ops"}) {
			t.Fatalf("adds = %v", flm.rec.teamMemberAdds)
		}
	})
	t.Run("first login creates the user with the resolved team IDs, not aliases", func(t *testing.T) {
		flm := teamsFake("default")
		if _, err := provisionUser(context.Background(), deps(flm), "pepe@x.com", "", nil); err != nil {
			t.Fatal(err)
		}
		if got := flm.rec.lastUserNewReq.Teams; !reflect.DeepEqual(got, []string{"id-default"}) {
			t.Fatalf("UserNew teams = %v, want [id-default]", got)
		}
	})
	t.Run("next login picks the team up once it exists", func(t *testing.T) {
		flm := teamsFake("default", "ops", "dream")
		flm.userInfoBehaviour = func(email string) (*litellm.UserInfo, error) {
			return &litellm.UserInfo{UserID: "u", UserEmail: email}, nil
		}
		if _, err := provisionUser(context.Background(), deps(flm), "pepe@x.com", "", []string{"dream@x.com"}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(flm.rec.teamMemberAdds, []string{"id-default", "id-dream"}) {
			t.Fatalf("adds = %v", flm.rec.teamMemberAdds)
		}
	})
	t.Run("LiteLLM error on an extra team never fails the login", func(t *testing.T) {
		flm := teamsFake("default", "ops")
		base := flm.listTeamsBehaviour
		flm.listTeamsBehaviour = func(a string) ([]litellm.TeamListEntry, error) {
			if a == "ops" {
				return nil, errors.New("litellm down")
			}
			return base(a)
		}
		if _, err := provisionUser(context.Background(), deps(flm), "pepe@x.com", "", []string{"ops@x.com"}); err != nil {
			t.Fatalf("login must survive: %v", err)
		}
	})
	t.Run("missing DEFAULT team still fails the login", func(t *testing.T) {
		flm := teamsFake() // nothing exists
		if _, err := provisionUser(context.Background(), deps(flm), "pepe@x.com", "", nil); err == nil {
			t.Fatal("want default_team_missing")
		}
	})
}

// The operator attaches a person's shell team to their Environments only on
// an Environment reconcile, so the login asks for one exactly when it gave
// them a shell team or a team membership, and only for the Environments
// their teams reach.
func TestLoginSignalsEnvironmentRefresh(t *testing.T) {
	signalled := func(flm *fakeLiteLLM, login func(Deps)) int {
		n := 0
		d := mintDeps(flm, newDBInsertRecord())
		d.Teams = TeamPolicy{Default: []string{"default"}, ByUser: map[string][]string{"pepe@x.com": {"ops"}}}
		d.ListEnvironments = func(context.Context) ([]db.EnvironmentRow, error) {
			return []db.EnvironmentRow{{Name: "mine", AuthorizedTeams: []string{"default"}}, {Name: "theirs", AuthorizedTeams: []string{"other"}}}, nil
		}
		d.RefreshEnvironments = func(_ context.Context, names []string) error {
			if !reflect.DeepEqual(names, []string{"mine"}) {
				t.Errorf("signalled %v, want [mine]", names)
			}
			n++
			return nil
		}
		login(d)
		return n
	}
	// The person belongs to team default once the login is through.
	member := func(flm *fakeLiteLLM) *fakeLiteLLM {
		flm.allTeams = []litellm.TeamListEntry{{TeamID: "id-default", TeamAlias: "default"}}
		flm.userInfoBehaviour = func(email string) (*litellm.UserInfo, error) {
			return &litellm.UserInfo{UserID: "u", UserEmail: email, Teams: []string{"id-default"}}, nil
		}
		return flm
	}
	existing := member
	alreadyMember := func(flm *fakeLiteLLM) *fakeLiteLLM {
		flm.teamMemberAddError = func(string, string, string) error {
			return &litellm.APIError{StatusCode: http.StatusBadRequest, Path: "/team/member_add"}
		}
		return flm
	}
	mint := func(d Deps) {
		if _, _, err := d.MintPK(context.Background(), "pepe@x.com", "u", "oauth"); err != nil {
			t.Fatal(err)
		}
	}
	provision := func(d Deps) {
		if _, err := provisionUser(context.Background(), d, "pepe@x.com", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func(d Deps) { enrollExtraTeams(context.Background(), d, "u", "pepe@x.com", nil) }

	if n := signalled(member(newFakeLiteLLM()), mint); n != 1 {
		t.Errorf("a new shell team: %d signals, want 1", n)
	}
	dup := member(newFakeLiteLLM())
	dup.createTeamBehaviour = func(*litellm.NewTeamRequest) (*litellm.TeamListEntry, error) {
		return nil, &litellm.APIError{StatusCode: http.StatusBadRequest, Path: "/team/new", Body: []byte("Team id = x already exists")}
	}
	if n := signalled(dup, mint); n != 0 {
		t.Errorf("an existing shell team: %d signals, want 0", n)
	}
	if n := signalled(existing(teamsFake("default")), provision); n != 1 {
		t.Errorf("a default team joined: %d signals, want 1", n)
	}
	if n := signalled(member(teamsFake("default", "ops")), refresh); n != 1 {
		t.Errorf("an extra team joined: %d signals, want 1", n)
	}
	if n := signalled(alreadyMember(existing(teamsFake("default", "ops"))), provision); n != 0 {
		t.Errorf("no team joined: %d signals, want 0", n)
	}
}
