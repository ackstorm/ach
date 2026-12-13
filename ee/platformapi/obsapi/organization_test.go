// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	eeevidence "github.com/ackstorm/ach/ee/observability/evidence"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/observability/evidence"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
)

func fakeOrg(reads *atomic.Int32, teamErr, memberErr error) orgDeps {
	return orgDeps{
		Activity: func(_ context.Context, s evidence.Scope, _ time.Time, _ evidence.Window) (eeevidence.OrgActivity, error) {
			reads.Add(1)
			if !s.Org() {
				return eeevidence.OrgActivity{}, errors.New("not the org scope")
			}
			return eeevidence.OrgActivity{Usage: []eeevidence.OrgUsageRow{{UserID: "ana@x", Requests: 4}}}, nil
		},
		Members: func(context.Context) ([]Member, error) {
			reads.Add(1)
			return []Member{{Email: "ana@x", Joined: time.Now().Add(-48 * time.Hour)}}, memberErr
		},
		KeyRefs:      func(context.Context) ([]EnvironmentKeyRef, error) { reads.Add(1); return nil, nil },
		DefaultTeams: []string{"default"},
		Teams: func(context.Context) ([]litellm.TeamListEntry, error) {
			reads.Add(1)
			return []litellm.TeamListEntry{
				{TeamID: "t-data", TeamAlias: "data", MembersWithRoles: []litellm.TeamMemberRole{{UserID: "ana@x"}, {UserID: "default_user_id"}}},
				{TeamAlias: "hr", MembersWithRoles: []litellm.TeamMemberRole{{UserID: "default_user_id"}}},
				{TeamID: "t-default", TeamAlias: "default", MembersWithRoles: []litellm.TeamMemberRole{{UserID: "ana@x"}}},
				{TeamAlias: "ach-user-ana@x", MembersWithRoles: []litellm.TeamMemberRole{{UserID: "ana@x"}}},
				{TeamAlias: "ach-env-support", MembersWithRoles: []litellm.TeamMemberRole{{UserID: "ana@x"}}},
			}, teamErr
		},
		budgetDeps: budgetDeps{
			Users: func(context.Context) ([]litellm.UserInfo, error) {
				return []litellm.UserInfo{{UserID: "ana@x", Teams: []string{"t-default", "t-data"}}}, nil
			},
			Departments: []string{"data"},
		},
	}
}

func serveOrg(t *testing.T, d orgDeps, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	r.Get(pathOrganization, d.organization)
	ctx := middleware.WithKeyContext(context.Background(), &keystore.KeyInfo{KeyID: "id", KeyType: keys.PrefixPk, OwnerEmail: "ana@x"}, admin)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, pathOrganization, nil).WithContext(ctx))
	return rec
}

func TestOrganizationIsForAdminsOnly(t *testing.T) {
	var reads atomic.Int32
	if rec := serveOrg(t, fakeOrg(&reads, nil, nil), false); rec.Code != 403 || code(t, rec) != "not_admin" || reads.Load() != 0 {
		t.Fatalf("non-admin: code=%d %q reads=%d", rec.Code, code(t, rec), reads.Load())
	}
}

func TestOrganizationJoinsMembersActivityAndTeams(t *testing.T) {
	var reads atomic.Int32
	rec := serveOrg(t, fakeOrg(&reads, nil, nil), true)
	if rec.Code != 200 || reads.Load() != 4 {
		t.Fatalf("code=%d reads=%d body=%s", rec.Code, reads.Load(), rec.Body)
	}
	var rep eeevidence.OrganizationReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.People) != 1 || rep.People[0].Requests != 4 || len(rep.Teams) != 1 || rep.Teams[0].Name != "data" {
		t.Fatalf("report = %+v; shell and default teams are not departments", rep)
	}
	if rep.People[0].PrimaryTeam != "data" {
		t.Fatalf("primary_team = %q, want the department over the team joined first", rep.People[0].PrimaryTeam)
	}
}

func TestOrganizationDegradesTeamsOnly(t *testing.T) {
	var reads atomic.Int32
	rec := serveOrg(t, fakeOrg(&reads, errors.New("litellm down"), nil), true)
	var rep eeevidence.OrganizationReport
	_ = json.Unmarshal(rec.Body.Bytes(), &rep)
	if rec.Code != 200 || rep.Teams != nil || rep.TeamsReason == nil || *rep.TeamsReason != "unavailable" || len(rep.People) != 1 {
		t.Fatalf("code=%d teams=%v reason=%v", rec.Code, rep.Teams, rep.TeamsReason)
	}
	if rec := serveOrg(t, fakeOrg(&reads, nil, errors.New("db down")), true); rec.Code != 503 || code(t, rec) != "not_ready" {
		t.Fatalf("a failed member read is 503, got %d %q", rec.Code, code(t, rec))
	}
	unconfigured := fakeOrg(&reads, nil, nil)
	unconfigured.Activity = nil
	if rec := serveOrg(t, unconfigured, true); rec.Code != 503 {
		t.Fatalf("no ClickHouse is 503, got %d", rec.Code)
	}
}

func serveRoute(t *testing.T, d orgDeps, path string, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	d.mount(r)
	ctx := middleware.WithKeyContext(context.Background(), &keystore.KeyInfo{KeyID: "id", KeyType: keys.PrefixPk, OwnerEmail: "ana@x"}, admin)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
	return rec
}

func TestOrganizationRoutesTakeTheWindowAndTheTeam(t *testing.T) {
	var reads atomic.Int32
	d := fakeOrg(&reads, nil, nil)
	var gotScope evidence.Scope
	var gotWin evidence.Window
	d.Patterns = func(_ context.Context, s evidence.Scope, w evidence.Window) (eeevidence.OrgPatternsReport, error) {
		gotScope, gotWin = s, w
		return eeevidence.OrgPatternsReport{}, nil
	}
	if rec := serveRoute(t, d, pathOrganizationPatterns, false); rec.Code != 403 {
		t.Fatalf("non-admin: %d", rec.Code)
	}
	if rec := serveRoute(t, d, pathOrganizationPatterns+"?start=2026-11-01&end=2026-11-07", true); rec.Code != 200 || gotWin.Start.Format(time.DateOnly) != "2026-11-01" || gotWin.End.Format(time.DateOnly) != "2026-11-08" {
		t.Fatalf("window: %d %v", rec.Code, gotWin)
	}
	if _, team := gotScope.Members(); team {
		t.Fatal("no team asked, no team scope")
	}
	if rec := serveRoute(t, d, pathOrganizationPatterns+"?team=data", true); rec.Code != 200 {
		t.Fatalf("team: %d", rec.Code)
	}
	if m, team := gotScope.Members(); !team || len(m) != 1 || m[0] != "ana@x" {
		t.Fatalf("team scope = %v %v", m, team)
	}
	for _, q := range []string{"?team=default", "?team=nope", "?start=2026-01-01&end=2026-03-01"} {
		if rec := serveRoute(t, d, pathOrganizationPatterns+q, true); rec.Code != 400 {
			t.Errorf("%s: %d; the default team is no department, the window is at most 31 days", q, rec.Code)
		}
	}
	if rec := serveRoute(t, d, pathOrganizationTeams, true); rec.Code != 200 || !strings.Contains(rec.Body.String(), `{"name":"data","members":1}`) || strings.Contains(rec.Body.String(), "default") || strings.Contains(rec.Body.String(), "hr") {
		t.Fatalf("teams: %d %s", rec.Code, rec.Body)
	}
}

func TestOrganizationListsOnlyTheTeamsMembers(t *testing.T) {
	var reads atomic.Int32
	d := fakeOrg(&reads, nil, nil)
	d.Members = func(context.Context) ([]Member, error) {
		return []Member{{Email: "ana@x", Joined: time.Now()}, {Email: "bo@x", Joined: time.Now()}}, nil
	}
	var rep eeevidence.OrganizationReport
	rec := serveRoute(t, d, pathOrganization+"?team=data", true)
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil || len(rep.People) != 1 || rep.People[0].Email != "ana@x" {
		t.Fatalf("%d people = %+v", rec.Code, rep.People)
	}
}
