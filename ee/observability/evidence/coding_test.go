// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestCodingSumsDeltasForTheCallerOnly(t *testing.T) {
	th, seen := thanosFake(t, func(q string) string {
		if strings.Contains(q, "sum by") {
			return `{"status":"success","data":{"result":[
				{"metric":{"tool_name":"Edit","decision":"accept","language":"Go"},"value":[1,"3"]},
				{"metric":{"tool_name":"Write","decision":"reject","language":"Go"},"value":[1,"7"]},
				{"metric":{"tool_name":"Edit","decision":"reject","language":"Go"},"value":[1,"0"]}]}}`
		}
		return strings.Replace(oneSeries, "%s", "4", 1)
	})
	rep, err := th.Coding(context.Background(), scope(t, "Ana@Corp.com"), testWindow())
	if err != nil {
		t.Fatal(err)
	}
	if len(*seen) != len(codingQueries)+len(codingBreakdowns) {
		t.Fatalf("queries = %d", len(*seen))
	}
	for _, q := range *seen {
		// Raw deltas: rate or increase would read them as cumulative counters.
		if !strings.Contains(q, "sum_over_time(") || strings.Contains(q, "increase(") || strings.Contains(q, "rate(") {
			t.Errorf("query does not sum deltas: %s", q)
		}
		if !strings.Contains(q, `user_email="ana@corp.com"`) || strings.Count(q, "{") != 1 {
			t.Errorf("query not scoped to the caller alone: %s", q)
		}
		if !strings.Contains(q, "["+rep.Commits.Window+"]") {
			t.Errorf("query %s does not cover the window %s", q, rep.Commits.Window)
		}
	}
	if rep.Commits.Value == nil || *rep.Commits.Value != 4 || rep.Commits.State != "derived" || rep.Cost.Unit != "usd" {
		t.Errorf("commits = %+v cost unit %q", rep.Commits, rep.Cost.Unit)
	}
	// Largest first; a zero row is dropped, not shown as activity.
	if len(rep.Edits.Rows) != 2 || rep.Edits.Rows[0].Value != 7 || rep.Edits.Rows[0].Labels["decision"] != "reject" {
		t.Errorf("edits = %+v", rep.Edits)
	}
}

func TestCodingMissingDataIsNotZero(t *testing.T) {
	th, _ := thanosFake(t, func(q string) string {
		if strings.Contains(q, "commit") {
			return "not json" // source failure
		}
		return `{"status":"success","data":{"result":[]}}`
	})
	rep, err := th.Coding(context.Background(), scope(t, "a@x"), testWindow())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Commits.Value != nil || rep.Commits.State != "partial" || *rep.Commits.Reason != "source_unavailable" {
		t.Errorf("commits = %+v", rep.Commits)
	}
	if rep.Sessions.Value != nil || *rep.Sessions.Reason != "no_series" {
		t.Errorf("sessions = %+v", rep.Sessions)
	}
	if rep.Edits.State != "partial" || *rep.Edits.Reason != "no_series" {
		t.Errorf("edits = %+v", rep.Edits)
	}
}

func TestCodingMatchesWireContract(t *testing.T) {
	th, _ := thanosFake(t, func(q string) string {
		if strings.Contains(q, "sum by") {
			return `{"status":"success","data":{"result":[{"metric":{"model":"m"},"value":[1,"2"]}]}}`
		}
		return strings.Replace(oneSeries, "%s", "3", 1)
	})
	s, err := jsonschema.NewCompiler().Compile("testdata/contracts/coding.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var nilTh *Thanos
	for name, th := range map[string]*Thanos{"available": th, "unconfigured": nilTh} {
		rep, err := th.Coding(context.Background(), scope(t, "a@x"), testWindow())
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(rep)
		var v any
		_ = json.Unmarshal(b, &v)
		if err := s.Validate(v); err != nil {
			t.Errorf("%s: coding does not match the contract: %v\n%s", name, err, b)
		}
	}
}
