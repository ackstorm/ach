// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	core "github.com/ackstorm/ach/internal/observability/evidence"
)

func TestOrgActivityRefusesAUserScope(t *testing.T) {
	ch, calls := scriptedCH(t)
	_, err := NewReader(core.NewReader(ch, []string{"p1"})).OrgActivity(context.Background(), scope(t, "a@x"), time.Now(), testWindow())
	if !errors.Is(err, core.ErrNoScope) || len(*calls) != 0 {
		t.Fatalf("err=%v calls=%d; a user scope must never reach the organization queries", err, len(*calls))
	}
}

func TestOrgActivityReadsEveryPersonOfTheProjects(t *testing.T) {
	ch, calls := scriptedCH(t,
		page(`{"bucket":0,"user_id":"ana@x","sessions":2,"requests":9,"last_seen":"2026-12-09T10:00:00Z"}`),
		page(`{"user_id":"ana@x","key_id":"","last_seen":"2026-12-09T10:00:00Z","active_dates":["2026-12-09"],"sessions":2,"requests":9,"zero_cost_requests":1,"input_tokens":900,"cached_tokens":800,"output_tokens":20,"cost":0.5}`))
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	act, err := NewReader(core.NewReader(ch, []string{"p1"})).OrgActivity(context.Background(), core.NewOrgScope(), now, core.Window{Start: time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(act.Weeks) != 1 || act.Weeks[0].Requests != 9 || len(act.Usage) != 1 || act.Usage[0].CachedTokens != 800 || act.Usage[0].ActiveDates[0] != "2026-12-09" {
		t.Fatalf("act = %+v", act)
	}
	weeks, usage := (*calls)[0], (*calls)[1]
	for _, c := range []call{weeks, usage} {
		if strings.Contains(c.Body, "subject") || !strings.Contains(c.Body, "project_id={project0:String}") || !strings.Contains(c.Body, "FINAL") {
			t.Errorf("org sql must filter on the project only:\n%s", c.Body)
		}
	}
	if got := weeks.Q.Get("param_start"); !strings.HasPrefix(got, "2026-09-17T09:30") {
		t.Errorf("weeks start = %s; want twelve weeks before now", got)
	}
	if !strings.Contains(usage.Body, "user_api_key_alias") || strings.Contains(weeks.Body, "metadata_values") {
		t.Error("only the 30-day read may pay for the metadata arrays")
	}
	if usage.Q.Get("param_start") != "2026-11-11T00:00:00Z" || usage.Q.Get("param_end") != "2026-12-11T00:00:00Z" {
		t.Errorf("usage window = %s..%s; want the requested window", usage.Q.Get("param_start"), usage.Q.Get("param_end"))
	}
}

// orgFixture is six members over twelve weeks, Environment keys and two teams, seen at now.
func orgFixture() (now time.Time, usage core.Window, members []OrgMember, keys map[string]OrgEnvironmentKey, teams []OrgTeam, act OrgActivity) {
	now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	members = []OrgMember{
		{Email: "Ana@x", Joined: now.Add(-100 * day), EnvironmentKeys: 1},
		{Email: "bo@x", Joined: now.Add(-20 * day)},
		{Email: "cy@x", Joined: now.Add(-60 * day)},
		{Email: "di@x", Joined: now.Add(-3 * day)},
		{Email: "ed@x", Joined: now.Add(-50 * day)},
		{Email: "fy@x", Joined: now.Add(-50 * day)},
	}
	act = OrgActivity{
		Weeks: []OrgWeekRow{
			{Bucket: 0, UserID: "ana@x", Sessions: 3, Requests: 30, LastSeen: "2026-12-10T11:30:00Z"},
			{Bucket: 0, UserID: "ed@x", Sessions: 1, Requests: 1, LastSeen: "2026-12-09T20:00:00Z"},
			{Bucket: 0, UserID: "fy@x", Sessions: 1, Requests: 1, LastSeen: "2026-12-05T20:00:00Z"},
			{Bucket: 2, UserID: "ana@x", Sessions: 1, Requests: 5, LastSeen: "2026-11-25T08:00:00Z"},
			{Bucket: 2, UserID: "bo@x", Sessions: 2, Requests: 7, LastSeen: "2026-11-24T08:00:00Z"},
			{Bucket: 7, UserID: "cy@x", Sessions: 1, Requests: 1, LastSeen: "2026-10-20T08:00:00Z"},
			{Bucket: 0, UserID: "stranger@x", Sessions: 9, Requests: 99, LastSeen: "2026-12-09T08:00:00Z"},
		},
		Usage: []OrgUsageRow{
			{UserID: "ana@x", KeyID: "", LastSeen: "2026-12-09T08:00:00Z", ActiveDates: []string{"2026-12-08", "2026-12-09"}, Sessions: 4, Requests: 35, InputTokens: 1000, CachedTokens: 900, OutputTokens: 10, Cost: 2},
			{UserID: "ana@x", KeyID: "ekid_1", LastSeen: "2026-12-10T08:00:00Z", Requests: 50, InputTokens: 5000, Cost: 1},
			{UserID: "bo@x", KeyID: "ekid_2", LastSeen: "2026-12-01T08:00:00Z", Requests: 5, InputTokens: 50},
			{UserID: "ana@x", KeyID: "ekid_gone", LastSeen: "2026-12-02T08:00:00Z", Requests: 1, InputTokens: 1},
			{UserID: "stranger@x", KeyID: "", Requests: 99},
		},
	}
	keys = map[string]OrgEnvironmentKey{"ekid_1": {Environment: "support", Owner: "ana@x"}, "ekid_2": {Environment: "support", Owner: "bo@x"}}
	teams = []OrgTeam{{Name: "data", Members: []string{"ANA@x", "bo@x", "nobody@x"}}, {Name: "empty", Members: []string{"nobody@x"}}}
	usage = core.Window{Start: now.AddDate(0, 0, -30), End: now, Timezone: "UTC"}
	return now, usage, members, keys, teams, act
}

func TestBuildOrganizationSummaryAndWeeks(t *testing.T) {
	now, usage, members, keys, teams, act := orgFixture()
	rep := BuildOrganization(now, now, usage, members, keys, teams, "", act)
	if rep.Summary != (OrgSummary{Members: 6, NewMembers: 5, Hour: 1, Day: 1, Week: 1, Month: 1, Older: 1, Inactive: 1}) {
		t.Errorf("summary = %+v", rep.Summary)
	}
	if rep.OtherUsers != 1 {
		t.Errorf("other users = %d; the stranger never signed in", rep.OtherUsers)
	}
	if len(rep.Weeks) != OrgWeeks {
		t.Fatalf("weeks = %d", len(rep.Weeks))
	}
	last, third := rep.Weeks[OrgWeeks-1], rep.Weeks[OrgWeeks-3]
	if last.Active != 3 || last.Requests != 32 || last.Members != 6 || last.End != "2026-12-10T12:00:00Z" {
		t.Errorf("this week = %+v; the stranger must not count", last)
	}
	if third.Active != 2 || third.Sessions != 3 || third.Members != 5 {
		t.Errorf("two weeks ago = %+v; di had not joined", third)
	}
}

func TestBuildOrganizationPeopleAndAgents(t *testing.T) {
	now, usage, members, keys, teams, act := orgFixture()
	rep := BuildOrganization(now, now, usage, members, keys, teams, "", act)
	ana, di := rep.People[0], rep.People[3]
	if ana.Email != "ana@x" || ana.State != StateHour || ana.Requests != 35 || ana.CachedTokens != 900 || len(ana.ActiveDates) != 2 || ana.EnvironmentKeys != 1 {
		t.Errorf("ana = %+v; her own traffic only, agent traffic apart", ana)
	}
	if di.State != StateInactive || di.LastActive != nil || di.Requests != 0 {
		t.Errorf("di = %+v", di)
	}
	if rep.People[1].State != StateMonth || rep.People[2].State != StateOlder || rep.People[4].State != StateDay || rep.People[5].State != StateWeek {
		t.Errorf("states = %s, %s, %s, %s", rep.People[1].State, rep.People[2].State, rep.People[4].State, rep.People[5].State)
	}
	if len(rep.Agents) != 2 || rep.Agents[0].Environment != "support" || rep.Agents[0].Keys != 2 || rep.Agents[0].Requests != 55 ||
		len(rep.Agents[0].Owners) != 2 || rep.Agents[0].LastActive != "2026-12-10T08:00:00Z" || rep.Agents[1].Environment != "" {
		t.Errorf("agents = %+v; one row per Environment, unknown keys apart", rep.Agents)
	}
}

func TestBuildOrganizationTeams(t *testing.T) {
	now, usage, members, keys, teams, act := orgFixture()
	rep := BuildOrganization(now, now, usage, members, keys, teams, "", act)
	ana := rep.People[0]
	if len(rep.Teams) != 1 || rep.Teams[0] != (OrgTeamSummary{Name: "data", Members: 2, Active: 1}) || rep.TeamsReason != nil {
		t.Errorf("teams = %+v", rep.Teams)
	}
	if len(ana.Teams) != 1 || ana.Teams[0] != "data" {
		t.Errorf("ana teams = %v", ana.Teams)
	}

	failed := BuildOrganization(now, now, usage, members, keys, nil, "unavailable", act)
	if failed.Teams != nil || failed.TeamsReason == nil || *failed.TeamsReason != "unavailable" {
		t.Errorf("a failed team read must null the teams with its reason: %+v %v", failed.Teams, failed.TeamsReason)
	}
}
