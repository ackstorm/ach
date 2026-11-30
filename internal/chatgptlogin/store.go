// SPDX-License-Identifier: Apache-2.0

// Package chatgptlogin stores a person's ChatGPT subscription login
// (platform-api, on login) and hands the forwarder its access token,
// refreshing it when it is about to expire.
package chatgptlogin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keycrypt"
)

var (
	// ErrLoginRequired: the person has no usable login (none stored, or
	// OpenAI refused its refresh token and the row was deleted).
	ErrLoginRequired = errors.New("chatgpt login required")
	// ErrUnreachable: the access token expired and OpenAI could not be
	// reached to refresh it.
	ErrUnreachable = errors.New("chatgpt auth unreachable")
)

const (
	// refreshWindow is Codex's: refresh once the access token has under
	// 5 minutes left (codex-rs CHATGPT_ACCESS_TOKEN_REFRESH_WINDOW_MINUTES).
	refreshWindow = 5 * time.Minute
	// refreshTimeout bounds the refresh call and the row lock held over it.
	refreshTimeout = 15 * time.Second
)

// Store reads and refreshes logins in chatgpt_logins.
type Store struct {
	Pool   *pgxpool.Pool
	DEK    []byte
	Client chatgpt.Client
	Logger *slog.Logger
	Now    func() time.Time // tests
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Token returns owner's access token and ChatGPT account id.
func (s *Store) Token(ctx context.Context, owner string) (string, string, error) {
	l, err := db.GetChatGPTLogin(ctx, s.Pool, owner)
	if err != nil {
		return "", "", err
	}
	if l == nil {
		return "", "", ErrLoginRequired
	}
	if l.AccessExpiresAt.After(s.now().Add(refreshWindow)) {
		return s.open(l)
	}

	// The refresh outlives the caller: once OpenAI has rotated the token,
	// a cancelled request must not roll the new one back.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	refreshed, err := db.UpdateChatGPTLogin(rctx, s.Pool, owner, func(cur db.ChatGPTLogin) (*db.ChatGPTLogin, error) {
		return s.refresh(rctx, cur)
	})
	switch {
	case err == nil && refreshed == nil:
		s.Logger.Info("chatgpt: login dropped, refresh token refused", "owner", owner)
		return "", "", ErrLoginRequired
	case err == nil:
		return s.open(refreshed)
	}
	s.Logger.Warn("chatgpt: refresh failed", "owner", owner, "err", err)
	if l.AccessExpiresAt.After(s.now()) {
		return s.open(l) // still valid for a few minutes
	}
	return "", "", ErrUnreachable
}

// refresh runs under the row lock: another replica may have refreshed
// while this one waited, in which case the row is kept as it is.
func (s *Store) refresh(ctx context.Context, cur db.ChatGPTLogin) (*db.ChatGPTLogin, error) {
	if cur.AccessExpiresAt.After(s.now().Add(refreshWindow)) {
		return &cur, nil
	}
	rt, err := keycrypt.Open(s.DEK, cur.RefreshTokenEnc)
	if err != nil {
		return nil, nil // sealed under another DEK: unusable, the person logs in again
	}
	toks, err := s.Client.Refresh(ctx, string(rt))
	if errors.Is(err, chatgpt.ErrRefreshRejected) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	next, err := Seal(s.DEK, cur.OwnerEmail, toks, s.now())
	if err != nil {
		return nil, err
	}
	return &next, nil
}

func (s *Store) open(l *db.ChatGPTLogin) (string, string, error) {
	at, err := keycrypt.Open(s.DEK, l.AccessTokenEnc)
	if err != nil {
		return "", "", ErrLoginRequired
	}
	return string(at), l.AccountID, nil
}

// Seal turns a token set into the row stored for owner. platform-api uses
// it on login, the forwarder on refresh.
func Seal(dek []byte, owner string, toks chatgpt.Tokens, now time.Time) (db.ChatGPTLogin, error) {
	c, err := chatgpt.ParseAccessToken(toks.AccessToken)
	if err != nil {
		return db.ChatGPTLogin{}, err
	}
	at, err := keycrypt.Seal(dek, []byte(toks.AccessToken))
	if err != nil {
		return db.ChatGPTLogin{}, fmt.Errorf("chatgpt: seal: %w", err)
	}
	rt, err := keycrypt.Seal(dek, []byte(toks.RefreshToken))
	if err != nil {
		return db.ChatGPTLogin{}, fmt.Errorf("chatgpt: seal: %w", err)
	}
	return db.ChatGPTLogin{OwnerEmail: owner, AccountID: c.AccountID, ChatGPTEmail: c.Email, Plan: c.Plan,
		AccessTokenEnc: at, RefreshTokenEnc: rt, AccessExpiresAt: c.ExpiresAt, LastRefreshAt: now.UTC()}, nil
}
