// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// OAuthStore keeps the authorization server's transient state in Redis,
// namespaced "ach:oauth:<kind>:<id>". Kinds: client (DCR registration),
// pending (an /authorize or device confirmation waiting on Dex), code
// (single use), refresh (valid until the one it was rotated to is used),
// rotating (a refresh a grant took, then the pair it was rotated to),
// device + device_user (RFC 8628), session_gen (see SessionGen), idp_check (see Claim),
// dex_replay (the Dex replay lock, see replayDexTokenLocked). A Redis flush
// logs every OAuth client out — they re-run the browser flow. Accepted for v1.
type OAuthStore struct {
	RDB *redis.Client
}

// Claim sets the record only when absent (SET NX); true when this caller
// took it. Replicas share a periodic job per id through it.
func (s *OAuthStore) Claim(ctx context.Context, kind, id string, ttl time.Duration) (bool, error) {
	return s.RDB.SetNX(ctx, oauthKey(kind, id), 1, ttl).Result()
}

func oauthKey(kind, id string) string { return "ach:oauth:" + kind + ":" + id }

func (s *OAuthStore) Put(ctx context.Context, kind, id string, v any, ttl time.Duration) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.RDB.Set(ctx, oauthKey(kind, id), b, ttl).Err()
}

// PutIfExists overwrites a record only while it still exists (SET XX); false
// when it is gone. A rotation that must not resurrect a record deleted
// meanwhile (EndSessions) uses it.
func (s *OAuthStore) PutIfExists(ctx context.Context, kind, id string, v any, ttl time.Duration) (bool, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	return s.RDB.SetXX(ctx, oauthKey(kind, id), b, ttl).Result()
}

// Get decodes into out; false when absent.
func (s *OAuthStore) Get(ctx context.Context, kind, id string, out any) (bool, error) {
	b, err := s.RDB.Get(ctx, oauthKey(kind, id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, out)
}

// Take is Get + delete, atomically (GETDEL): codes and refresh tokens are
// consumed exactly once whatever the outcome of what follows.
func (s *OAuthStore) Take(ctx context.Context, kind, id string, out any) (bool, error) {
	b, err := s.RDB.GetDel(ctx, oauthKey(kind, id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, out)
}

// Swap replaces a record only while it still holds old; false when it holds
// anything else or is gone. The user's Dex token goes through it: a login
// may replace the token while a replay of the old one runs.
func (s *OAuthStore) Swap(ctx context.Context, kind, id string, old, v any, ttl time.Duration) (bool, error) {
	ob, err := json.Marshal(old)
	if err != nil {
		return false, err
	}
	nb, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	return swapScript.Run(ctx, s.RDB, []string{oauthKey(kind, id)}, ob, nb, ttl.Milliseconds()).Bool()
}

var swapScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
return 1`)

// DelIf deletes a record only while it still holds old.
func (s *OAuthStore) DelIf(ctx context.Context, kind, id string, old any) (bool, error) {
	ob, err := json.Marshal(old)
	if err != nil {
		return false, err
	}
	return delIfScript.Run(ctx, s.RDB, []string{oauthKey(kind, id)}, ob).Bool()
}

var delIfScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('DEL', KEYS[1])
return 1`)

// claimRefresh starts a refresh grant on a token without spending it: it
// sets the token's rotating marker and returns the record. The record
// changes only together with storing the new pair (rotateRefresh), so a
// replica killed mid-grant leaves a marker that expires and a token that
// still works. claimed false: rot holds the rotating record when there is
// one (a grant running, or the pair it issued); found false when neither.
func (s *OAuthStore) claimRefresh(ctx context.Context, token string, rf *oauthRefresh, rot *rotation) (claimed, found bool, err error) {
	marker, err := json.Marshal(rotation{})
	if err != nil {
		return false, false, err
	}
	res, err := claimRefreshScript.Run(ctx, s.RDB,
		[]string{oauthKey("refresh", token), oauthKey(rotatingKind, token)}, marker, rotatingTTL.Milliseconds()).StringSlice()
	if err != nil {
		return false, false, err
	}
	switch res[0] {
	case "claimed":
		return true, true, json.Unmarshal([]byte(res[1]), rf)
	case "rotating":
		return false, true, json.Unmarshal([]byte(res[1]), rot)
	}
	return false, false, nil
}

var claimRefreshScript = redis.NewScript(`
local rot = redis.call('GET', KEYS[2])
if rot then return {'rotating', rot} end
local rf = redis.call('GET', KEYS[1])
if not rf then return {'unknown'} end
redis.call('SET', KEYS[2], ARGV[1], 'PX', ARGV[2])
return {'claimed', rf}`)

// rotateRefresh ends a grant that issued a pair, atomically. The spent token
// stays valid, pointing at the new one, until the new one is itself rotated:
// a client that never saved the answer refreshes with it again. was is the
// spent token's record: the pair an earlier grant on it issued and nobody
// used (was.Next) goes, and so does the token before it (was.Prev), whose
// successor has now been used. For rotatingTTL the spent token answers with
// the pair without a grant. False when the spent token is gone: a grant on
// the token before or after it ended first.
func (s *OAuthStore) rotateRefresh(ctx context.Context, spent, fresh string, was, rec oauthRefresh, refreshTTL time.Duration, rot rotation) (bool, error) {
	replaced := []string{was.Prev, was.Next}
	was.Next = fresh
	kb, err := json.Marshal(was)
	if err != nil {
		return false, err
	}
	rb, err := json.Marshal(rec)
	if err != nil {
		return false, err
	}
	ob, err := json.Marshal(rot)
	if err != nil {
		return false, err
	}
	keys := []string{oauthKey("refresh", spent), oauthKey("refresh", fresh), oauthKey(rotatingKind, spent)}
	for _, token := range replaced {
		if token != "" {
			keys = append(keys, oauthKey("refresh", token))
		}
	}
	return rotateRefreshScript.Run(ctx, s.RDB, keys, kb, rb, ob, refreshTTL.Milliseconds(), rotatingTTL.Milliseconds()).Bool()
}

var rotateRefreshScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[4])
redis.call('SET', KEYS[2], ARGV[2], 'PX', ARGV[4])
redis.call('SET', KEYS[3], ARGV[3], 'PX', ARGV[5])
for i = 4, #KEYS do redis.call('DEL', KEYS[i]) end
return 1`)

// sessionGenKind holds a counter per user, keyed by the lower-cased email.
const sessionGenKind = "session_gen"

// SessionGen reads the user's session generation, 0 when absent, and slides
// its TTL. Every record stamped with a generation is written right after a
// read, so the counter outlives them all: if it expired under a live record it
// would restart at 0 and hand the same numbers out again.
func (s *OAuthStore) SessionGen(ctx context.Context, email string, ttl time.Duration) (int64, error) {
	gen, err := s.RDB.GetEx(ctx, oauthKey(sessionGenKind, email), ttl).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return gen, err
}

// BumpSessionGen moves the user's session generation on.
func (s *OAuthStore) BumpSessionGen(ctx context.Context, email string, ttl time.Duration) error {
	key := oauthKey(sessionGenKind, email)
	_, err := s.RDB.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Incr(ctx, key)
		p.Expire(ctx, key, ttl)
		return nil
	})
	return err
}

// Del removes one record; absent is not an error.
func (s *OAuthStore) Del(ctx context.Context, kind, id string) error {
	return s.RDB.Del(ctx, oauthKey(kind, id)).Err()
}
