//go:build integration

// SPDX-License-Identifier: Apache-2.0

package chatgptlogin_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/chatgptlogin"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keycrypt"
)

// setupPostgres boots postgres:16-alpine with every migration applied.
// Duplicated from internal/forwarder/bipcache: _test helpers do not link
// across packages.
func setupPostgres(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test requires Docker; -short specified")
	}
	pgC, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("ach_test"), tcpostgres.WithUsername("ach_test"), tcpostgres.WithPassword("ach_test"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(60*time.Second)))
	if err != nil {
		t.Fatalf("docker required for integration tests: %v", err)
	}
	t.Cleanup(func() { _ = pgC.Terminate(context.Background()) })
	connStr, err := pgC.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	migrations, err := filepath.Abs("../../db/migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(connStr, migrations); err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, connStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func accessToken(t *testing.T, exp time.Time) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"exp": exp.Unix(),
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acc-1", "chatgpt_plan_type": "pro"}})
	return "h." + base64.RawURLEncoding.EncodeToString(raw) + ".s"
}

func TestStore_Token(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool := setupPostgres(t, ctx)
	dek := make([]byte, keycrypt.KeySize)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	var calls atomic.Int32
	var status atomic.Int32
	var body atomic.Value
	openai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(int(status.Load()))
		_, _ = io.WriteString(w, body.Load().(string))
	}))
	defer openai.Close()
	answer := func(code int, b string) { status.Store(int32(code)); body.Store(b) }
	answer(http.StatusInternalServerError, "unexpected call")

	s := &chatgptlogin.Store{Pool: pool, DEK: dek, Client: chatgpt.Client{Issuer: openai.URL},
		Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	put := func(exp time.Time) {
		t.Helper()
		row, err := chatgptlogin.Seal(dek, "ana@corp.example", chatgpt.Tokens{AccessToken: accessToken(t, exp), RefreshToken: "rt1"}, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.PutChatGPTLogin(ctx, pool, row); err != nil {
			t.Fatal(err)
		}
	}

	if _, _, err := s.Token(ctx, "ana@corp.example"); !errors.Is(err, chatgptlogin.ErrLoginRequired) {
		t.Fatalf("no login: err = %v", err)
	}

	// Valid for days: served from the row, OpenAI not called.
	put(now.Add(48 * time.Hour))
	tok, acc, err := s.Token(ctx, "Ana@Corp.example")
	if err != nil || tok != accessToken(t, now.Add(48*time.Hour)) || acc != "acc-1" || calls.Load() != 0 {
		t.Fatalf("valid: %q %q %v calls=%d", tok, acc, err, calls.Load())
	}

	// Inside the 5-minute window: refreshed, rotated token stored.
	put(now.Add(2 * time.Minute))
	fresh := accessToken(t, now.Add(240*time.Hour))
	answer(200, `{"access_token":"`+fresh+`","refresh_token":"rt2"}`)
	if tok, _, err := s.Token(ctx, "ana@corp.example"); err != nil || tok != fresh || calls.Load() != 1 {
		t.Fatalf("refresh: %q %v calls=%d", tok, err, calls.Load())
	}
	row, _ := db.GetChatGPTLogin(ctx, pool, "ana@corp.example")
	if rt, _ := keycrypt.Open(dek, row.RefreshTokenEnc); string(rt) != "rt2" || !row.AccessExpiresAt.Equal(now.Add(240*time.Hour)) {
		t.Fatalf("stored after refresh: rt=%q exp=%v", rt, row.AccessExpiresAt)
	}

	// Five concurrent requests while the token is due: OpenAI is called once.
	put(now.Add(time.Minute))
	before := calls.Load()
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tok, _, err := s.Token(ctx, "ana@corp.example"); err != nil || tok != fresh {
				t.Errorf("concurrent: %q %v", tok, err)
			}
		}()
	}
	wg.Wait()
	if n := calls.Load() - before; n != 1 {
		t.Fatalf("concurrent refreshes called OpenAI %d times, want 1", n)
	}

	// OpenAI down, token still valid for 2 minutes: the old token is used.
	put(now.Add(2 * time.Minute))
	answer(502, "down")
	if tok, _, err := s.Token(ctx, "ana@corp.example"); err != nil || tok != accessToken(t, now.Add(2*time.Minute)) {
		t.Fatalf("down, still valid: %q %v", tok, err)
	}
	// OpenAI down, token expired: unreachable, the row is kept.
	put(now.Add(-time.Minute))
	if _, _, err := s.Token(ctx, "ana@corp.example"); !errors.Is(err, chatgptlogin.ErrUnreachable) {
		t.Fatalf("down, expired: err = %v", err)
	}
	if row, _ := db.GetChatGPTLogin(ctx, pool, "ana@corp.example"); row == nil {
		t.Fatal("a transient failure deleted the login")
	}

	// Refresh token refused for good: the login is dropped.
	answer(401, `{"error":{"code":"refresh_token_reused"}}`)
	if _, _, err := s.Token(ctx, "ana@corp.example"); !errors.Is(err, chatgptlogin.ErrLoginRequired) {
		t.Fatalf("refused: err = %v", err)
	}
	if row, _ := db.GetChatGPTLogin(ctx, pool, "ana@corp.example"); row != nil {
		t.Fatal("a refused login was kept")
	}
}
