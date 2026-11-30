//go:build integration

// SPDX-License-Identifier: Apache-2.0

package db_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/db"
)

func TestChatGPTLogins_PutGetDelete(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool, cleanup := setupPostgresForPhase2(t, ctx)
	defer cleanup()

	exp := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	in := db.ChatGPTLogin{OwnerEmail: "Ana@Corp.example", AccountID: "acc", ChatGPTEmail: "ana@personal.example",
		Plan: "pro", AccessTokenEnc: "at", RefreshTokenEnc: "rt", AccessExpiresAt: exp, LastRefreshAt: exp.Add(-time.Hour)}
	if err := db.PutChatGPTLogin(ctx, pool, in); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetChatGPTLogin(ctx, pool, "ana@corp.example")
	if err != nil || got == nil {
		t.Fatalf("get: %v %v", got, err)
	}
	in.OwnerEmail = "ana@corp.example"
	if !got.AccessExpiresAt.Equal(exp) || got.OwnerEmail != in.OwnerEmail || got.RefreshTokenEnc != "rt" {
		t.Fatalf("got %+v", got)
	}

	in.Plan, in.RefreshTokenEnc = "plus", "rt2"
	if err := db.PutChatGPTLogin(ctx, pool, in); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetChatGPTLogin(ctx, pool, "ana@corp.example"); got.Plan != "plus" || got.RefreshTokenEnc != "rt2" {
		t.Fatalf("a second login did not replace the first: %+v", got)
	}

	if ok, err := db.DeleteChatGPTLogin(ctx, pool, "ANA@corp.example"); !ok || err != nil {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if ok, err := db.DeleteChatGPTLogin(ctx, pool, "ana@corp.example"); ok || err != nil {
		t.Fatalf("second delete: %v %v", ok, err)
	}
	if got, err := db.GetChatGPTLogin(ctx, pool, "ana@corp.example"); got != nil || err != nil {
		t.Fatalf("after delete: %v %v", got, err)
	}
}

// Two concurrent refreshes of one login run one after the other: the
// second sees the first one's rotated token and does not refresh again.
func TestChatGPTLogins_UpdateTakesTurns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool, cleanup := setupPostgresForPhase2(t, ctx)
	defer cleanup()

	old := time.Now().Add(-time.Minute).UTC()
	if err := db.PutChatGPTLogin(ctx, pool, db.ChatGPTLogin{OwnerEmail: "bo@corp.example", AccountID: "acc",
		Plan: "pro", AccessTokenEnc: "at1", RefreshTokenEnc: "rt1", AccessExpiresAt: old, LastRefreshAt: old}); err != nil {
		t.Fatal(err)
	}

	var refreshes atomic.Int32
	refresh := func(cur db.ChatGPTLogin) (*db.ChatGPTLogin, error) {
		if cur.AccessExpiresAt.After(time.Now()) {
			return &cur, nil // the other replica already refreshed
		}
		refreshes.Add(1)
		time.Sleep(200 * time.Millisecond) // the upstream call, while the row is locked
		next := cur
		next.AccessTokenEnc, next.RefreshTokenEnc = "at2", "rt2"
		next.AccessExpiresAt = time.Now().Add(240 * time.Hour).UTC()
		return &next, nil
	}
	var wg sync.WaitGroup
	results := make([]*db.ChatGPTLogin, 2)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := db.UpdateChatGPTLogin(ctx, pool, "bo@corp.example", refresh)
			if err != nil {
				t.Error(err)
			}
			results[i] = l
		}()
	}
	wg.Wait()
	if n := refreshes.Load(); n != 1 {
		t.Fatalf("refreshes = %d, want 1", n)
	}
	for _, l := range results {
		if l == nil || l.RefreshTokenEnc != "rt2" {
			t.Fatalf("result %+v, want the rotated token", l)
		}
	}

	// An error leaves the row as it was; nil deletes it.
	boom := errors.New("upstream down")
	if _, err := db.UpdateChatGPTLogin(ctx, pool, "bo@corp.example",
		func(db.ChatGPTLogin) (*db.ChatGPTLogin, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got, _ := db.GetChatGPTLogin(ctx, pool, "bo@corp.example"); got == nil || got.RefreshTokenEnc != "rt2" {
		t.Fatalf("row after a failed update: %+v", got)
	}
	l, err := db.UpdateChatGPTLogin(ctx, pool, "bo@corp.example",
		func(db.ChatGPTLogin) (*db.ChatGPTLogin, error) { return nil, nil })
	if l != nil || err != nil {
		t.Fatalf("delete: %v %v", l, err)
	}
	if got, _ := db.GetChatGPTLogin(ctx, pool, "bo@corp.example"); got != nil {
		t.Fatalf("row survived: %+v", got)
	}
	if l, err := db.UpdateChatGPTLogin(ctx, pool, "nobody@corp.example", refresh); l != nil || err != nil {
		t.Fatalf("no row: %v %v", l, err)
	}
}
