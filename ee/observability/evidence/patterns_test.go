// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/ackstorm/ach/internal/observability/evidence"
)

func TestOrgPatternsReadsPeopleAndOrg(t *testing.T) {
	people := page(`{"user_id":"ana@x","sessions":3,"requests_total":40,"active_days":2,"requests_median":12,"peak_median":90000,"starts":2,"start_mean":12000.5,"input_tokens":1000,"output_tokens":10,"cached_tokens":900,"cache_input_tokens":950,"misses":1,"compactions":2,"resumed":1}`)
	org := page(`{"sessions":3,"r_1_5":1,"r_6_20":2,"miss_hot":4,"c_150_300":2,"resumed":1}`)
	// The two queries run at once: answer each by its SQL, not by arrival order.
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if strings.Contains(string(b), "FROM sessions GROUP BY user_id") {
			_, _ = w.Write([]byte(people))
			return
		}
		_, _ = w.Write([]byte(org))
	}))
	t.Cleanup(srv.Close)
	ch := core.NewClickHouse(core.Config{URL: srv.URL, User: "ro", Password: "pw"}, srv.Client())
	rep, err := NewReader(core.NewReader(ch, []string{"p1"})).OrgPatterns(context.Background(), core.NewOrgScope(), core.Window{Start: time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.People) != 1 || rep.People[0].Requests != 40 || rep.People[0].StartMean == nil || rep.People[0].CacheInputTokens != 950 {
		t.Fatalf("people = %+v", rep.People)
	}
	if rep.Org.Sessions != 3 || rep.Org.MissHot != 4 || rep.Org.C150to300 != 2 || rep.Window.End.Format(time.DateOnly) != "2026-12-11" {
		t.Fatalf("org = %+v window %v", rep.Org, rep.Window)
	}
	if len(bodies) != 2 {
		t.Fatalf("queries = %d", len(bodies))
	}
	for _, b := range bodies {
		for _, frag := range []string{"NOT startsWith(alias, 'ekid_')", "project_id={project0:String}", "FINAL", "ROWS BETWEEN 1 FOLLOWING AND 5 FOLLOWING"} {
			if !strings.Contains(b, frag) {
				t.Errorf("sql missing %q", frag)
			}
		}
		if strings.Contains(b, "subject") {
			t.Error("the organization queries name no person")
		}
	}
}

func TestOrgPatternsRefusesAUserScope(t *testing.T) {
	ch, calls := scriptedCH(t)
	if _, err := NewReader(core.NewReader(ch, []string{"p1"})).OrgPatterns(context.Background(), scope(t, "a@x"), testWindow()); !errors.Is(err, core.ErrNoScope) || len(*calls) != 0 {
		t.Fatalf("err=%v calls=%d", err, len(*calls))
	}
}
