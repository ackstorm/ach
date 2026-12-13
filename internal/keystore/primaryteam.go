// SPDX-License-Identifier: Apache-2.0

package keystore

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/ackstorm/ach/internal/litellm"
	achteams "github.com/ackstorm/ach/internal/platformapi/teams"
	"github.com/ackstorm/ach/internal/sfdetach"
)

const (
	// primaryTeamCacheKeyPrefix + owner email holds "<unix seconds>:<alias>":
	// when the owner's primary team was read, and the team ("" for none).
	primaryTeamCacheKeyPrefix = "ach:primaryteam:"
	// primaryTeamStaleTTL is how long a read outlives its freshness, to
	// answer while LiteLLM cannot be read.
	primaryTeamStaleTTL = 24 * time.Hour
)

// PrimaryTeamResolver looks up an owner's primary team (teams.Primary over
// the LiteLLM user), cached in Valkey: a read is fresh for 60 s (5 s for an
// owner with no team) and, once stale, still answers when LiteLLM cannot be
// read.
//
// ponytail: a second /user/info per owner per minute beside ach:teams:;
// fold both into one cached user read if LiteLLM load ever shows it.
type PrimaryTeamResolver struct {
	ll          litellm.Client
	departments []string
	rdb         *redis.Client
	sf          singleflight.Group
	now         func() time.Time
}

func NewPrimaryTeamResolver(ll litellm.Client, departments []string, rdb *redis.Client) (*PrimaryTeamResolver, error) {
	if ll == nil {
		return nil, errors.New("keystore: nil litellm client")
	}
	if rdb == nil {
		return nil, errors.New("keystore: nil redis client")
	}
	return &PrimaryTeamResolver{ll: ll, departments: departments, rdb: rdb, now: time.Now}, nil
}

// Resolve returns the owner's primary team, "" when they have none. It
// fails only when LiteLLM cannot be read and no earlier read is cached.
func (r *PrimaryTeamResolver) Resolve(ctx context.Context, email string) (string, error) {
	key := primaryTeamCacheKeyPrefix + email
	stale, haveStale := "", false
	if raw, err := r.rdb.Get(ctx, key).Result(); err == nil {
		if at, team, ok := strings.Cut(raw, ":"); ok {
			if sec, convErr := strconv.ParseInt(at, 10, 64); convErr == nil {
				fresh := defaultTTL
				if team == "" {
					fresh = negativeTeamsTTL
				}
				if r.now().Sub(time.Unix(sec, 0)) < fresh {
					return team, nil
				}
				stale, haveStale = team, true
			}
		}
	}

	team, err := sfdetach.Do(ctx, &r.sf, email, sfLeaderTimeout, func(c context.Context) (string, error) {
		info, err := r.ll.UserInfoByEmail(c, email)
		if errors.Is(err, litellm.ErrNotFound) || (err == nil && info == nil) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return achteams.Primary(info.PrimaryTeam(), r.departments, info.Teams), nil
	})
	if err != nil {
		if haveStale {
			return stale, nil
		}
		return "", err
	}
	_ = r.rdb.Set(ctx, key, strconv.FormatInt(r.now().Unix(), 10)+":"+team, primaryTeamStaleTTL).Err()
	return team, nil
}
