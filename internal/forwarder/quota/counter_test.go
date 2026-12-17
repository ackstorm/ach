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

func take(t *testing.T, c *Counter, q db.BackendQuotaRow, email string, now time.Time) string {
	t.Helper()
	got, err := c.Take(context.Background(), q, email, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTake_PerUserThenTotal(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	c, _ := newCounter(t, now)
	q := db.BackendQuotaRow{Name: "codex", PerUserCallsPerDay: 2, TotalCallsPerDay: 3}
	for i, want := range []string{Allowed, Allowed, PerUser, PerUser} {
		if got := take(t, c, q, "a@x", now); got != want {
			t.Fatalf("a call %d = %q, want %q", i+1, got, want)
		}
	}
	// a's refused calls did not use the total: b gets the 3rd total call.
	if got := take(t, c, q, "b@x", now); got != Allowed {
		t.Fatalf("b first = %q, want allowed", got)
	}
	if got := take(t, c, q, "b@x", now); got != Total {
		t.Fatalf("b second = %q, want total", got)
	}
}

func TestTake_NewDayResetsAndKeysExpire(t *testing.T) {
	day1 := time.Date(2026, 12, 16, 23, 59, 0, 0, time.UTC)
	c, mr := newCounter(t, day1)
	q := db.BackendQuotaRow{Name: "codex", PerUserCallsPerDay: 1}
	take(t, c, q, "a@x", day1)
	if got := take(t, c, q, "a@x", day1); got != PerUser {
		t.Fatalf("same day = %q, want perUser", got)
	}
	if ttl := mr.TTL("ach:quota:{codex:2026-12-16}:user:a@x"); ttl <= 0 {
		t.Fatalf("day-1 key has no expiry (ttl %v)", ttl)
	}
	day2 := day1.Add(2 * time.Minute)
	mr.SetTime(day2)
	if got := take(t, c, q, "a@x", day2); got != Allowed {
		t.Fatalf("next day = %q, want allowed", got)
	}
}

func TestTake_RedisDownIsAnError(t *testing.T) {
	now := time.Now()
	c, mr := newCounter(t, now)
	mr.Close()
	if _, err := c.Take(context.Background(), db.BackendQuotaRow{Name: "q", TotalCallsPerDay: 1}, "a@x", 1, now); err == nil {
		t.Fatal("want an error with Valkey down")
	}
}

func TestTake_BatchCountsEveryCall(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	c, _ := newCounter(t, now)
	q := db.BackendQuotaRow{Name: "codex", PerUserCallsPerDay: 3}
	takeN := func(n int64) string {
		got, err := c.Take(context.Background(), q, "a@x", n, now)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := takeN(4); got != PerUser {
		t.Fatalf("batch of 4 on a limit of 3 = %q, want perUser", got)
	}
	if got := takeN(2); got != Allowed {
		t.Fatalf("batch of 2 = %q, want allowed (the refused batch used nothing)", got)
	}
	if got := takeN(2); got != PerUser {
		t.Fatalf("batch of 2 past 2 of 3 = %q, want perUser", got)
	}
	if got := takeN(1); got != Allowed {
		t.Fatalf("one more call = %q, want allowed", got)
	}
}

func TestGiveBack_ReturnsTakenCalls(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	c, mr := newCounter(t, now)
	q := db.BackendQuotaRow{Name: "codex", PerUserCallsPerDay: 1, TotalCallsPerDay: 5}
	take(t, c, q, "a@x", now)
	if err := c.GiveBack(context.Background(), q, "a@x", 1, now); err != nil {
		t.Fatal(err)
	}
	if got := take(t, c, q, "a@x", now); got != Allowed {
		t.Fatalf("after give-back = %q, want allowed", got)
	}
	if got, _ := mr.Get("ach:quota:{codex:2026-12-16}:total"); got != "1" {
		t.Fatalf("total = %q, want 1", got)
	}
	// A give-back after its day's key expired creates nothing.
	if err := c.GiveBack(context.Background(), q, "b@x", 1, now); err != nil {
		t.Fatal(err)
	}
	if mr.Exists("ach:quota:{codex:2026-12-16}:user:b@x") {
		t.Fatal("give-back created a key that Take never counted")
	}
}
