// SPDX-License-Identifier: Apache-2.0

package keystore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/ackstorm/ach/internal/litellm"
)

func TestPrimaryTeamResolver(t *testing.T) {
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rc.Close() })

	ll := &fakeLitellmClient{resp: &litellm.UserInfo{
		UserID: "a@example.com", Teams: []string{"default", "run", "dream"},
		Metadata: map[string]any{"ach_primary_team": ""},
	}}
	r, err := NewPrimaryTeamResolver(ll, []string{"dream", "run"}, rc)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	r.now = func() time.Time { return now }
	resolve := func() (string, error) { return r.Resolve(context.Background(), "a@example.com") }

	if got, err := resolve(); err != nil || got != "dream" {
		t.Fatalf("first read = %q, %v", got, err)
	}

	// A fresh read is served from the cache: LiteLLM's new answer is not seen.
	ll.resp = &litellm.UserInfo{UserID: "a@example.com", Teams: []string{"run"}}
	if got, err := resolve(); err != nil || got != "dream" {
		t.Fatalf("fresh cache = %q, %v", got, err)
	}

	// Stale and LiteLLM down: the last read still answers.
	now = now.Add(2 * time.Minute)
	ll.resp, ll.err = nil, errors.New("dial tcp: refused")
	if got, err := resolve(); err != nil || got != "dream" {
		t.Fatalf("stale, LiteLLM down = %q, %v", got, err)
	}

	// Stale and LiteLLM back: re-read.
	ll.resp, ll.err = &litellm.UserInfo{UserID: "a@example.com", Teams: []string{"run"}}, nil
	if got, err := resolve(); err != nil || got != "run" {
		t.Fatalf("stale, LiteLLM up = %q, %v", got, err)
	}

	// An owner LiteLLM does not know has no team.
	ll.resp, ll.err = nil, litellm.ErrNotFound
	if got, err := r.Resolve(context.Background(), "gone@example.com"); err != nil || got != "" {
		t.Fatalf("unknown owner = %q, %v", got, err)
	}

	// LiteLLM down with nothing cached is an error, never "no team".
	ll.err = errors.New("dial tcp: refused")
	if _, err := r.Resolve(context.Background(), "new@example.com"); err == nil {
		t.Fatal("LiteLLM down, nothing cached: want an error")
	}
}
