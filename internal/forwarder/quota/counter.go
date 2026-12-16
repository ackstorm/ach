// SPDX-License-Identifier: Apache-2.0

package quota

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ackstorm/ach/internal/db"
)

// The limit a refused call reached; Allowed when the call was counted.
const (
	Allowed = ""
	PerUser = "perUser"
	Total   = "total"
)

// takeScript checks both limits and increments only when the calls fit under
// both, so a refused request never uses the total. KEYS: per-user, total.
// ARGV: per-user limit, total limit (0 = none), expiry as a unix time, calls.
var takeScript = redis.NewScript(`
local u = tonumber(ARGV[1])
local t = tonumber(ARGV[2])
local n = tonumber(ARGV[4])
if u > 0 and tonumber(redis.call('GET', KEYS[1]) or '0') + n > u then return 1 end
if t > 0 and tonumber(redis.call('GET', KEYS[2]) or '0') + n > t then return 2 end
if u > 0 then redis.call('INCRBY', KEYS[1], n); redis.call('EXPIREAT', KEYS[1], ARGV[3]) end
if t > 0 then redis.call('INCRBY', KEYS[2], n); redis.call('EXPIREAT', KEYS[2], ARGV[3]) end
return 0
`)

// Counter counts calls per quota and UTC day in Valkey.
type Counter struct{ rdb redis.Scripter }

func NewCounter(rdb redis.Scripter) *Counter { return &Counter{rdb: rdb} }

// Take counts calls by email against q and returns Allowed, or the limit they
// would pass. An error means Valkey could not answer; the caller refuses the
// request.
func (c *Counter) Take(ctx context.Context, q db.BackendQuotaRow, email string, calls int64, now time.Time) (string, error) {
	// The braces keep both keys in one hash slot: the script touches both.
	base := "ach:quota:{" + q.Name + ":" + now.UTC().Format(time.DateOnly) + "}"
	res, err := takeScript.Run(ctx, c.rdb, []string{base + ":user:" + email, base + ":total"},
		q.PerUserCallsPerDay, q.TotalCallsPerDay, NextMidnight(now).Unix(), calls).Int()
	if err != nil {
		return "", err
	}
	switch res {
	case 1:
		return PerUser, nil
	case 2:
		return Total, nil
	}
	return Allowed, nil
}

// NextMidnight is the start of the next UTC day, when the counters reset.
func NextMidnight(now time.Time) time.Time {
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
}
