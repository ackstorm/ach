// SPDX-License-Identifier: Apache-2.0

package quota

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/ackstorm/ach/internal/db"
)

// newCounter pins miniredis's clock to now: EXPIREAT is checked against it.
func newCounter(t *testing.T, now time.Time) (*Counter, *miniredis.Miniredis) {
	mr := miniredis.RunT(t)
	mr.SetTime(now)
	return NewCounter(redis.NewClient(&redis.Options{Addr: mr.Addr()})), mr
}

// hit takes calls for email in team and returns the passed limit's scope
// (with its team), or "" when counted.
func hit(t *testing.T, c *Counter, q db.BackendQuotaRow, email, team string, calls int64, now time.Time) string {
	t.Helper()
	l, err := c.Take(context.Background(), q, email, team, calls, now)
	if err != nil {
		t.Fatal(err)
	}
	if l == nil {
		return ""
	}
	return l.Scope + l.Team
}

func quota(limits ...db.QuotaLimit) db.BackendQuotaRow {
	return db.BackendQuotaRow{Name: "codex", Limits: limits}
}

var wed = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC) // a Wednesday

func TestTake_EveryApplicableLimitIsChecked(t *testing.T) {
	c, _ := newCounter(t, wed)
	q := quota(
		db.QuotaLimit{Scope: db.ScopePerUser, Calls: 2, Period: "day"},
		db.QuotaLimit{Scope: db.ScopePerTeam, Team: "growth", Calls: 3, Period: "month"},
		db.QuotaLimit{Scope: db.ScopeTotal, Calls: 4, Period: "week"},
	)
	for i, want := range []string{"", "", "perUser"} {
		if got := hit(t, c, q, "a@x", "growth", 1, wed); got != want {
			t.Fatalf("a call %d = %q, want %q", i+1, got, want)
		}
	}
	if got := hit(t, c, q, "b@x", "growth", 1, wed); got != "" {
		t.Fatalf("b = %q, want counted (growth pool at 3 of 3)", got)
	}
	if got := hit(t, c, q, "c@x", "growth", 1, wed); got != "perTeamgrowth" {
		t.Fatalf("c in growth = %q, want the growth pool", got)
	}
	// run is not listed: only perUser and total count d; the refused calls
	// above used none of the total, so d takes its 4th call.
	if got := hit(t, c, q, "d@x", "run", 1, wed); got != "" {
		t.Fatalf("d in run = %q, want counted", got)
	}
	if got := hit(t, c, q, "e@x", "", 1, wed); got != "total" {
		t.Fatalf("e = %q, want total", got)
	}
}

func TestTake_BatchCountsEveryCall(t *testing.T) {
	c, _ := newCounter(t, wed)
	q := quota(db.QuotaLimit{Scope: db.ScopePerUser, Calls: 3, Period: "day"})
	for i, tc := range []struct {
		calls int64
		want  string
	}{{4, "perUser"}, {2, ""}, {2, "perUser"}, {1, ""}} {
		if got := hit(t, c, q, "a@x", "", tc.calls, wed); got != tc.want {
			t.Fatalf("step %d: batch of %d = %q, want %q", i+1, tc.calls, got, tc.want)
		}
	}
}

func TestTake_EachLimitResetsWithItsWindow(t *testing.T) {
	sun := time.Date(2026, 12, 20, 23, 59, 0, 0, time.UTC)
	c, mr := newCounter(t, sun)
	daily := quota(db.QuotaLimit{Scope: db.ScopePerUser, Calls: 1, Period: "day"})
	weekly := db.BackendQuotaRow{Name: "w", Limits: []db.QuotaLimit{{Scope: db.ScopeTotal, Calls: 1, Period: "week"}}}
	monthly := db.BackendQuotaRow{Name: "m", Limits: []db.QuotaLimit{{Scope: db.ScopeTotal, Calls: 1, Period: "month"}}}
	for _, q := range []db.BackendQuotaRow{daily, weekly, monthly} {
		hit(t, c, q, "a@x", "", 1, sun)
		if got := hit(t, c, q, "a@x", "", 1, sun); got == "" {
			t.Fatalf("%s: second call in the window was counted", q.Name)
		}
	}
	if ttl := mr.TTL("ach:quota:{codex}:day:2026-12-20:user:a@x"); ttl <= 0 || ttl > time.Minute {
		t.Fatalf("day key ttl = %v, want up to 00:00 UTC", ttl)
	}
	mon := sun.Add(2 * time.Minute) // Monday 2026-12-21, same month
	mr.SetTime(mon)
	for q, want := range map[string]string{"codex": "", "w": "", "m": "total"} {
		row := map[string]db.BackendQuotaRow{"codex": daily, "w": weekly, "m": monthly}[q]
		if got := hit(t, c, row, "a@x", "", 1, mon); got != want {
			t.Fatalf("%s on Monday = %q, want %q", q, got, want)
		}
	}
}

func TestWindow(t *testing.T) {
	for _, tc := range []struct {
		period     string
		start, end string
	}{
		{"day", "2026-12-16", "2026-12-17"},
		{"week", "2026-12-14", "2026-12-21"},
		{"month", "2026-12-01", "2027-01-01"},
	} {
		s, e := Window(tc.period, wed)
		if s.Format(time.DateOnly) != tc.start || e.Format(time.DateOnly) != tc.end {
			t.Errorf("%s: %s..%s, want %s..%s", tc.period, s.Format(time.DateOnly), e.Format(time.DateOnly), tc.start, tc.end)
		}
	}
	if s, _ := Window("week", time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)); s.Format(time.DateOnly) != "2026-12-14" {
		t.Errorf("Sunday's week starts %s, want Monday 2026-12-14", s.Format(time.DateOnly))
	}
}

func TestTake_RedisDownIsAnError(t *testing.T) {
	c, mr := newCounter(t, wed)
	mr.Close()
	if _, err := c.Take(context.Background(), quota(db.QuotaLimit{Scope: db.ScopeTotal, Calls: 1, Period: "day"}), "a@x", "", 1, wed); err == nil {
		t.Fatal("want an error with Valkey down")
	}
}

func TestGiveBack_ReturnsTakenCalls(t *testing.T) {
	c, mr := newCounter(t, wed)
	q := quota(
		db.QuotaLimit{Scope: db.ScopePerUser, Calls: 1, Period: "day"},
		db.QuotaLimit{Scope: db.ScopePerTeam, Team: "growth", Calls: 5, Period: "month"},
	)
	hit(t, c, q, "a@x", "growth", 1, wed)
	if err := c.GiveBack(context.Background(), q, "a@x", "growth", 1, wed); err != nil {
		t.Fatal(err)
	}
	if got := hit(t, c, q, "a@x", "growth", 1, wed); got != "" {
		t.Fatalf("after give-back = %q, want counted", got)
	}
	if got, _ := mr.Get("ach:quota:{codex}:month:2026-12-01:team:growth"); got != "1" {
		t.Fatalf("growth pool = %q, want 1", got)
	}
	// A give-back for keys Take never counted (or that expired) creates nothing.
	if err := c.GiveBack(context.Background(), q, "b@x", "growth", 1, wed); err != nil {
		t.Fatal(err)
	}
	if mr.Exists("ach:quota:{codex}:day:2026-12-16:user:b@x") {
		t.Fatal("give-back created a key that Take never counted")
	}
}
