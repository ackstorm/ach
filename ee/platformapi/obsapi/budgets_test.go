// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/litellm"
)

func TestCharges(t *testing.T) {
	teams := []litellm.TeamListEntry{
		{TeamID: "t-default", TeamAlias: "default"}, {TeamID: "t-run", TeamAlias: "run"},
		{TeamID: "t-dream", TeamAlias: "dream"}, {TeamID: "t-shell", TeamAlias: "ach-user-ana@x"},
	}
	users := []litellm.UserInfo{
		{UserID: "Zoe@x", Teams: []string{"t-default"}},
		{UserID: "default_user_id", Teams: []string{"t-run"}},
		{UserID: "ana@x", Teams: []string{"t-shell", "t-default", "t-run", "t-dream"}},
		{UserID: "bob@x", Teams: []string{"t-run", "t-dream"}, Metadata: map[string]any{"ach_primary_team": "run"}},
		{UserID: "eve@x", Teams: []string{"t-run"}, Metadata: map[string]any{"ach_primary_team": "dream"}},
	}
	want := []charge{
		{Email: "ana@x", Teams: []string{"default", "run", "dream"}, Primary: "dream"},
		{Email: "bob@x", Teams: []string{"run", "dream"}, Primary: "run", Fixed: true},
		{Email: "eve@x", Teams: []string{"run"}, Primary: "run"}, // fixed to a team she left
		{Email: "zoe@x", Teams: []string{"default"}, Primary: "default"},
	}
	if got := charges(users, teams, []string{"dream", "run"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("charges = %+v\nwant      %+v", got, want)
	}
}

func fakeBudgets(spendReads *int) orgDeps {
	d := orgDeps{Teams: func(context.Context) ([]litellm.TeamListEntry, error) {
		return []litellm.TeamListEntry{
			{TeamID: "t-default", TeamAlias: "default"}, {TeamID: "t-run", TeamAlias: "run"},
			{TeamID: "t-shell", TeamAlias: "ach-env-demo"},
		}, nil
	}}
	d.budgetDeps = budgetDeps{
		Users: func(context.Context) ([]litellm.UserInfo, error) {
			return []litellm.UserInfo{
				{UserID: "ana@x", Teams: []string{"t-default", "t-run"}},
				{UserID: "zoe@x", Teams: []string{"t-default"}},
			}, nil
		},
		Tags: func(context.Context) ([]litellm.TagInfoEntry, error) {
			return []litellm.TagInfoEntry{
				{Name: "team:run", CreatedAt: "2026-01-01T00:00:00Z", Budget: &litellm.TagBudget{MaxBudget: 100, BudgetDuration: "30d"}},
				{Name: "user:ana@x", CreatedAt: "2026-01-01T00:00:00Z", Budget: &litellm.TagBudget{MaxBudget: 0}},
				{Name: "user:zoe@x"}, // LiteLLM's own row for a tag seen in traffic
			}, nil
		},
		TagsSpend: func(_ context.Context, starts map[string]time.Time, _ time.Time) (map[string]float64, error) {
			*spendReads++
			if len(starts) != 4 { // two teams, two people
				return nil, errors.New("want a start for every team and person tag")
			}
			return map[string]float64{"team:run": 12.5, "user:ana@x": 12.5}, nil
		},
		MaxKeys:        func(context.Context) (map[string]int, error) { return map[string]int{"zoe@x": 0}, nil },
		Departments:    []string{"run"},
		DefaultMaxKeys: 5,
		spend:          &spendCache{},
	}
	return d
}

func TestBudgetsReport(t *testing.T) {
	reads := 0
	d := fakeBudgets(&reads)
	if rec := serveRoute(t, d, pathOrganizationBudgets, false); rec.Code != 403 || reads != 0 {
		t.Fatalf("non-admin: code=%d reads=%d", rec.Code, reads)
	}
	rec := serveRoute(t, d, pathOrganizationBudgets, true)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var rep budgetsReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	month := time.Now().UTC().Format("2006-01") + "-01"
	hundred, zero, noKeys := 100.0, 0.0, 0
	budgeted := func(maxBudget *float64, duration string, spend float64) budgetState {
		// A budget with no reset counts from the tag's creation.
		return budgetState{MaxBudget: maxBudget, BudgetDuration: duration, Spend: spend, SpendSince: "2026-01-01"}
	}
	want := budgetsReport{
		GeneratedAt: rep.GeneratedAt, Departments: []string{"run"}, DefaultMaxKeys: 5,
		Teams: []teamBudget{ // the ach-env- shell is not listed
			{Name: "default", People: 1, budgetState: budgetState{SpendSince: month}},
			{Name: "run", People: 1, budgetState: budgeted(&hundred, "30d", 12.5)},
		},
		People: []personBudget{
			{Email: "ana@x", Teams: []string{"default", "run"}, PrimaryTeam: "run", budgetState: budgeted(&zero, "", 12.5)},
			{Email: "zoe@x", Teams: []string{"default"}, PrimaryTeam: "default", MaxKeys: &noKeys, budgetState: budgetState{SpendSince: month}},
		},
	}
	if !reflect.DeepEqual(rep, want) {
		t.Fatalf("report = %+v\nwant     %+v", rep, want)
	}
}

func TestBudgetsSpendIsCachedUntilABudgetChanges(t *testing.T) {
	reads := 0
	d := fakeBudgets(&reads)
	read := func(why string, wantCode, wantReads int) {
		t.Helper()
		if rec := serveRoute(t, d, pathOrganizationBudgets, true); rec.Code != wantCode || reads != wantReads {
			t.Fatalf("%s: code=%d spend reads=%d, want %d and %d", why, rec.Code, reads, wantCode, wantReads)
		}
	}
	read("first read", 200, 1)
	read("within the TTL", 200, 1)
	d.spend.at = time.Now().Add(-spendTTL)
	read("after the TTL", 200, 2)

	tags := d.Tags
	d.Tags = func(ctx context.Context) ([]litellm.TagInfoEntry, error) {
		ts, err := tags(ctx)
		return append(ts, litellm.TagInfoEntry{Name: "team:default", CreatedAt: "2020-01-01T00:00:00Z",
			Budget: &litellm.TagBudget{MaxBudget: 5}}), err
	}
	read("a budget set since the last read", 200, 3)

	d.Tags = func(context.Context) ([]litellm.TagInfoEntry, error) { return nil, errors.New("litellm down") }
	read("a failed source", 503, 3)
	d = orgDeps{}
	read("no LiteLLM", 503, 3)
}
