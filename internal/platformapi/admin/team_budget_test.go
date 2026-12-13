// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ackstorm/ach/internal/litellm"
)

// teamsLiteLLM adds teams, one user and the user updates to budgetLiteLLM.
type teamsLiteLLM struct {
	*budgetLiteLLM
	teams   []litellm.TeamListEntry
	user    *litellm.UserInfo
	updates []*litellm.UserUpdateRequest
}

func (c *teamsLiteLLM) ListTeamsByAlias(context.Context, string) ([]litellm.TeamListEntry, error) {
	return c.teams, nil
}

func (c *teamsLiteLLM) UserInfoByEmail(context.Context, string) (*litellm.UserInfo, error) {
	if c.user == nil {
		return nil, litellm.ErrNotFound
	}
	return c.user, nil
}

func (c *teamsLiteLLM) UserUpdate(_ context.Context, req *litellm.UserUpdateRequest) error {
	c.updates = append(c.updates, req)
	return c.upsertErr
}

func TestAdminTeamBudget(t *testing.T) {
	newLL := func() *teamsLiteLLM {
		// LiteLLM's alias filter also returns teams that only contain the alias.
		return &teamsLiteLLM{budgetLiteLLM: newBudgetLiteLLM(), teams: []litellm.TeamListEntry{
			{TeamID: "t1", TeamAlias: "growth-eu"}, {TeamID: "t2", TeamAlias: "growth"},
		}}
	}
	patch := func(ll *teamsLiteLLM, alias, body, caller string, buf *bytes.Buffer) int {
		return patchAdmin(newBudgetDeps(ll, buf), "/teams/"+alias+"/budget", body, caller).Code
	}

	t.Run("writes the team tag and audits it", func(t *testing.T) {
		ll, buf := newLL(), &bytes.Buffer{}
		if code := patch(ll, "growth", `{"max_budget":500,"budget_duration":"30d"}`, "admin@x.example", buf); code != http.StatusNoContent {
			t.Fatalf("status = %d", code)
		}
		if got := ll.tags["team:growth"]; got.MaxBudget != 500 || got.BudgetDuration != "30d" {
			t.Fatalf("wrote %v", ll.tags)
		}
		for _, want := range []string{"platform.admin.team.budget", "updated", "growth"} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("audit log missing %q: %s", want, buf.String())
			}
		}
	})
	t.Run("zero is a ceiling", func(t *testing.T) {
		ll := newLL()
		if code := patch(ll, "growth", `{"max_budget":0}`, "admin@x.example", &bytes.Buffer{}); code != http.StatusNoContent {
			t.Fatalf("status = %d", code)
		}
		if _, ok := ll.tags["team:growth"]; !ok {
			t.Fatalf("wrote %v", ll.tags)
		}
	})
	for name, tc := range map[string]struct {
		alias, body, caller string
		want                int
	}{
		"unknown team":        {"grow", `{"max_budget":5}`, "admin@x.example", http.StatusNotFound},
		"missing max_budget":  {"growth", `{}`, "admin@x.example", http.StatusBadRequest},
		"negative max_budget": {"growth", `{"max_budget":-1}`, "admin@x.example", http.StatusBadRequest},
		"non-admin":           {"growth", `{"max_budget":5}`, "bob@x.example", http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			ll := newLL()
			if code := patch(ll, tc.alias, tc.body, tc.caller, &bytes.Buffer{}); code != tc.want {
				t.Fatalf("status = %d, want %d", code, tc.want)
			}
			if len(ll.tags) != 0 {
				t.Fatalf("wrote %v", ll.tags)
			}
		})
	}
	t.Run("LiteLLM down", func(t *testing.T) {
		ll := newLL()
		ll.upsertErr = context.DeadlineExceeded
		if code := patch(ll, "growth", `{"max_budget":5}`, "admin@x.example", &bytes.Buffer{}); code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", code)
		}
	})
}

func TestAdminUserPrimaryTeam(t *testing.T) {
	newLL := func() *teamsLiteLLM {
		return &teamsLiteLLM{budgetLiteLLM: newBudgetLiteLLM(), user: &litellm.UserInfo{
			UserID: "bob@x.example", Teams: []string{"run", "dream"}, Metadata: map[string]any{"other": "x"},
		}}
	}
	patch := func(ll *teamsLiteLLM, body, caller string, buf *bytes.Buffer) int {
		return patchAdmin(newBudgetDeps(ll, buf), "/users/bob%40x.example/primary-team", body, caller).Code
	}

	for name, team := range map[string]string{"fixes the team": "dream", "back to automatic": ""} {
		t.Run(name, func(t *testing.T) {
			ll, buf := newLL(), &bytes.Buffer{}
			if code := patch(ll, `{"team":"`+team+`"}`, "admin@x.example", buf); code != http.StatusNoContent {
				t.Fatalf("status = %d", code)
			}
			if len(ll.updates) != 1 || ll.updates[0].UserID != "bob@x.example" ||
				ll.updates[0].Metadata["other"] != "x" || ll.updates[0].Metadata["ach_primary_team"] != team {
				t.Fatalf("updates = %+v", ll.updates)
			}
			if !strings.Contains(buf.String(), "platform.admin.user.primary_team") {
				t.Errorf("audit log: %s", buf.String())
			}
		})
	}
	for name, tc := range map[string]struct {
		body, caller string
		noUser       bool
		want         int
	}{
		"not a member":   {`{"team":"growth"}`, "admin@x.example", false, http.StatusBadRequest},
		"unknown person": {`{"team":"run"}`, "admin@x.example", true, http.StatusNotFound},
		"missing team":   {`{}`, "admin@x.example", false, http.StatusBadRequest},
		"unknown field":  {`{"team":"run","x":1}`, "admin@x.example", false, http.StatusBadRequest},
		"non-admin":      {`{"team":"run"}`, "bob@x.example", false, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			ll := newLL()
			if tc.noUser {
				ll.user = nil
			}
			if code := patch(ll, tc.body, tc.caller, &bytes.Buffer{}); code != tc.want {
				t.Fatalf("status = %d, want %d", code, tc.want)
			}
			if len(ll.updates) != 0 {
				t.Fatalf("updates = %+v", ll.updates)
			}
		})
	}
}
