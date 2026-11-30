// SPDX-License-Identifier: Apache-2.0

package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ackstorm/ach/internal/litellm"
)

// ChatGPTLogin is one person's stored ChatGPT subscription login. The two
// token fields are keycrypt blobs (sealed with the DEK).
type ChatGPTLogin struct {
	OwnerEmail      string
	AccountID       string
	ChatGPTEmail    string
	Plan            string
	AccessTokenEnc  string
	RefreshTokenEnc string
	AccessExpiresAt time.Time
	LastRefreshAt   time.Time
}

const chatgptLoginColumns = `owner_email, account_id, chatgpt_email, plan, access_token_enc,
	refresh_token_enc, access_expires_at, last_refresh_at`

func scanChatGPTLogin(row pgx.Row) (*ChatGPTLogin, error) {
	var l ChatGPTLogin
	err := row.Scan(&l.OwnerEmail, &l.AccountID, &l.ChatGPTEmail, &l.Plan, &l.AccessTokenEnc,
		&l.RefreshTokenEnc, &l.AccessExpiresAt, &l.LastRefreshAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// GetChatGPTLogin returns owner's login, or nil when there is none.
func GetChatGPTLogin(ctx context.Context, pool *pgxpool.Pool, owner string) (*ChatGPTLogin, error) {
	return scanChatGPTLogin(pool.QueryRow(ctx,
		`SELECT `+chatgptLoginColumns+` FROM chatgpt_logins WHERE owner_email = $1`, litellm.NormalizeEmail(owner)))
}

// PutChatGPTLogin stores l, replacing the owner's previous login.
func PutChatGPTLogin(ctx context.Context, pool *pgxpool.Pool, l ChatGPTLogin) error {
	_, err := pool.Exec(ctx, upsertChatGPTLogin, chatgptLoginArgs(l)...)
	return err
}

const upsertChatGPTLogin = `
	INSERT INTO chatgpt_logins (` + chatgptLoginColumns + `)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	ON CONFLICT (owner_email) DO UPDATE SET
	    account_id = EXCLUDED.account_id, chatgpt_email = EXCLUDED.chatgpt_email,
	    plan = EXCLUDED.plan, access_token_enc = EXCLUDED.access_token_enc,
	    refresh_token_enc = EXCLUDED.refresh_token_enc,
	    access_expires_at = EXCLUDED.access_expires_at, last_refresh_at = EXCLUDED.last_refresh_at`

func chatgptLoginArgs(l ChatGPTLogin) []any {
	return []any{litellm.NormalizeEmail(l.OwnerEmail), l.AccountID, l.ChatGPTEmail, l.Plan,
		l.AccessTokenEnc, l.RefreshTokenEnc, l.AccessExpiresAt, l.LastRefreshAt}
}

// DeleteChatGPTLogin removes owner's login; false when there was none.
func DeleteChatGPTLogin(ctx context.Context, pool *pgxpool.Pool, owner string) (bool, error) {
	tag, err := pool.Exec(ctx, `DELETE FROM chatgpt_logins WHERE owner_email = $1`, litellm.NormalizeEmail(owner))
	return tag.RowsAffected() > 0, err
}

// UpdateChatGPTLogin runs next on owner's row while holding its lock, so
// replicas refreshing the same login take turns and the second one sees
// the first one's tokens. next returns the row to store, nil to delete it,
// or an error to leave it untouched. The result is what was stored (nil:
// no row, or deleted).
func UpdateChatGPTLogin(ctx context.Context, pool *pgxpool.Pool, owner string,
	next func(current ChatGPTLogin) (*ChatGPTLogin, error)) (*ChatGPTLogin, error) {
	var stored *ChatGPTLogin
	err := runInTx(ctx, pool, func(tx pgx.Tx) error {
		cur, err := scanChatGPTLogin(tx.QueryRow(ctx,
			`SELECT `+chatgptLoginColumns+` FROM chatgpt_logins WHERE owner_email = $1 FOR UPDATE`,
			litellm.NormalizeEmail(owner)))
		if err != nil || cur == nil {
			return err
		}
		l, err := next(*cur)
		if err != nil {
			return err
		}
		if l == nil {
			_, err = tx.Exec(ctx, `DELETE FROM chatgpt_logins WHERE owner_email = $1`, cur.OwnerEmail)
			return err
		}
		l.OwnerEmail = cur.OwnerEmail
		if _, err := tx.Exec(ctx, upsertChatGPTLogin, chatgptLoginArgs(*l)...); err != nil {
			return err
		}
		stored = l
		return nil
	})
	return stored, err
}
