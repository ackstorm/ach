// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	core "github.com/ackstorm/ach/internal/observability/evidence"
)

func TestOrgUsageSplitsPeopleAgentsAndOther(t *testing.T) {
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	midnight := func(d int) int64 { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC).Unix() }
	th, seen := thanosFake(t, func(q string) string {
		if strings.Contains(q, "[1d]") { // daily: two days of people traffic
			return fmt.Sprintf(`{"status":"success","data":{"result":[{"metric":{"team_alias":"ach-user-ana@x"},"values":[[%d,"10"],[%d,"20"]]}]}}`, midnight(9), midnight(10))
		}
		return `{"status":"success","data":{"result":[
			{"metric":{"team_alias":"ach-user-ana@x","model":"opus"},"value":[1,"100"]},
			{"metric":{"team_alias":"ach-env-support","model":"opus"},"value":[1,"40"]},
			{"metric":{"team_alias":"ach-env-support","model":"haiku"},"value":[1,"2"]},
			{"metric":{"model":"opus"},"value":[1,"7"]}]}}`
	})
	rep, err := th.OrgUsage(context.Background(), core.NewOrgScope(), core.Window{Start: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.State != stateDerived || rep.Start != "2026-12-08" || rep.End != "2026-12-09" || len(rep.Daily) != 2 {
		t.Fatalf("window = %s..%s state %s days %d; want the two complete days before today", rep.Start, rep.End, rep.State, len(rep.Daily))
	}
	// every metric answers the same series, so each total carries the same figure
	if rep.People.InputTokens != 100 || rep.People.Cost != 100 || rep.Agents.InputTokens != 42 || rep.Other.Requests != 7 {
		t.Errorf("totals people=%+v agents=%+v other=%+v", rep.People, rep.Agents, rep.Other)
	}
	if len(rep.Environments) != 1 || rep.Environments[0].Environment != "support" || rep.Environments[0].OutputTokens != 42 {
		t.Errorf("environments = %+v", rep.Environments)
	}
	if len(rep.Models) != 2 || rep.Models[0].Model != "opus" || rep.Models[0].Cost != 147 {
		t.Errorf("models = %+v; ranked by cost, all traffic", rep.Models)
	}
	if rep.Daily[0].Date != "2026-12-08" || rep.Daily[0].People.InputTokens != 10 || rep.Daily[1].People.CacheReadTokens != 20 {
		t.Errorf("daily = %+v; the point at a midnight is the day before it", rep.Daily)
	}
	for _, q := range *seen {
		if strings.Contains(q, "user=") || strings.Contains(q, "user_email=") {
			t.Errorf("an organization query names no person: %s", q)
		}
		if !strings.Contains(q, `{model!~"MCP: .*"}`) {
			t.Errorf("MCP tool calls are not model traffic: %s", q)
		}
	}
	if !strings.Contains(strings.Join(*seen, " "), "[172800s]") {
		t.Errorf("totals must span the window: %v", *seen)
	}
}

func TestOrgUsageGuards(t *testing.T) {
	th, seen := thanosFake(t, func(string) string { return `{"status":"success","data":{"result":[]}}` })
	win := func(days int) core.Window {
		end := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1)
		return core.Window{Start: end.AddDate(0, 0, -days), End: end}
	}
	if _, err := th.OrgUsage(context.Background(), scope(t, "a@x"), win(30), time.Now()); !errors.Is(err, core.ErrNoScope) || len(*seen) != 0 {
		t.Fatalf("a user scope must not read: %v", err)
	}
	if _, err := th.OrgUsage(context.Background(), core.NewOrgScope(), win(OrgUsageMaxDays+1), time.Now()); !errors.Is(err, core.ErrInvalidArgument) {
		t.Fatalf("past retention must be refused: %v", err)
	}
	rep, err := (*Thanos)(nil).OrgUsage(context.Background(), core.NewOrgScope(), win(7), time.Now())
	if err != nil || rep.State != "not_instrumented" || len(rep.Daily) != 7 {
		t.Fatalf("no Thanos: %v %+v", err, rep)
	}
	down, _ := thanosFake(t, func(string) string { return `not json` })
	if rep, _ := down.OrgUsage(context.Background(), core.NewOrgScope(), win(7), time.Now()); rep.State != core.StatePartial || rep.Reason == nil {
		t.Fatalf("a failed read is partial with a reason: %+v", rep)
	}
}

func TestOrgUsageTeamMatchesKeyOwners(t *testing.T) {
	th, seen := thanosFake(t, func(string) string { return `{"status":"success","data":{"result":[]}}` })
	w := core.Window{Start: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)}
	if _, err := th.OrgUsage(context.Background(), core.NewTeamScope([]string{"ana@x.com", "bo+1@x.com"}), w, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	for _, q := range *seen {
		if !strings.Contains(q, `user=~"^(?:ana@x\\.com|bo\\+1@x\\.com)$"`) {
			t.Fatalf("a team query must match its members, escaped: %s", q)
		}
	}
	empty, seenEmpty := thanosFake(t, func(string) string { return "" })
	if rep, err := empty.OrgUsage(context.Background(), core.NewTeamScope(nil), w, time.Now()); err != nil || len(*seenEmpty) != 0 || rep.People.Cost != 0 {
		t.Fatalf("a team with no member reads nothing: %v %d", err, len(*seenEmpty))
	}
}
