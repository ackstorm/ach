// SPDX-License-Identifier: Apache-2.0

package quota

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ackstorm/ach/internal/db"
)

// takeScript increments every key by ARGV[1] only when each stays within its
// limit, so a refused call uses none of them; it returns the 1-based index of
// the first limit the calls would pass, or 0. ARGV after the calls: a limit
// and its expiry (unix time) per key.
var takeScript = redis.NewScript(`
local n = tonumber(ARGV[1])
for i, k in ipairs(KEYS) do
  if tonumber(redis.call('GET', k) or '0') + n > tonumber(ARGV[2*i]) then return i end
end
for i, k in ipairs(KEYS) do
  redis.call('INCRBY', k, n)
  redis.call('EXPIREAT', k, ARGV[2*i+1])
end
return 0
`)

// giveScript takes back calls from the keys that still exist (a key past its
// window is gone).
var giveScript = redis.NewScript(`
for _, k in ipairs(KEYS) do
  if redis.call('EXISTS', k) == 1 then redis.call('DECRBY', k, ARGV[1]) end
end
return 0
`)

// Counter counts calls per quota limit and calendar window in Valkey.
type Counter struct{ rdb redis.Scripter }

func NewCounter(rdb redis.Scripter) *Counter { return &Counter{rdb: rdb} }

// Take counts calls by the person email, whose primary team is team, against
// every limit of q that applies to them: perUser, their team's perTeam entry,
// total. It returns nil when the calls were counted, or the first limit they
// would pass. An error means Valkey could not answer; the caller refuses the
// request.
func (c *Counter) Take(ctx context.Context, q db.BackendQuotaRow, email, team string, calls int64, now time.Time) (*db.QuotaLimit, error) {
	limits, keys := applicable(q, email, team, now)
	if len(limits) == 0 {
		return nil, nil
	}
	args := []any{calls}
	for _, l := range limits {
		_, end := Window(l.Period, now)
		args = append(args, l.Calls, end.Unix())
	}
	res, err := takeScript.Run(ctx, c.rdb, keys, args...).Int()
	if err != nil || res == 0 {
		return nil, err
	}
	return &limits[res-1], nil
}

// GiveBack returns calls a Take with the same arguments counted.
func (c *Counter) GiveBack(ctx context.Context, q db.BackendQuotaRow, email, team string, calls int64, now time.Time) error {
	_, keys := applicable(q, email, team, now)
	if len(keys) == 0 {
		return nil
	}
	return giveScript.Run(ctx, c.rdb, keys, calls).Err()
}

// applicable returns the limits of q that count the caller and their keys.
// The {quota} hash tag keeps every key of a quota in one slot: the scripts
// touch several.
func applicable(q db.BackendQuotaRow, email, team string, now time.Time) ([]db.QuotaLimit, []string) {
	limits := make([]db.QuotaLimit, 0, len(q.Limits))
	keys := make([]string, 0, len(q.Limits))
	for _, l := range q.Limits {
		var who string
		switch {
		case l.Scope == db.ScopePerUser:
			who = "user:" + email
		case l.Scope == db.ScopePerTeam && team != "" && l.Team == team:
			who = "team:" + team
		case l.Scope == db.ScopeTotal:
			who = "total"
		default:
			continue
		}
		start, _ := Window(l.Period, now)
		limits = append(limits, l)
		keys = append(keys, fmt.Sprintf("ach:quota:{%s}:%s:%s:%s", q.Name, l.Period, start.Format(time.DateOnly), who))
	}
	return limits, keys
}

// Window returns the UTC calendar window of period that holds now: the day,
// the week from Monday, or the month.
func Window(period string, now time.Time) (start, end time.Time) {
	y, m, d := now.UTC().Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	switch period {
	case "week":
		start = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		return start, start.AddDate(0, 0, 7)
	case "month":
		start = time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
		return start, start.AddDate(0, 1, 0)
	}
	return day, day.AddDate(0, 0, 1)
}
