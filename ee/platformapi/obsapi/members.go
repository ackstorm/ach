// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The organization view reads ACH's own key tables for who has signed in.

// Member is one person who has signed in to ACH: every owner of a personal key,
// joined at their first one, with the Environment keys they hold now.
type Member struct {
	Email           string
	Joined          time.Time
	EnvironmentKeys int // active environment_keys owned
}

// ListMembers returns every personal-key owner (any key status), emails lowercased.
func ListMembers(ctx context.Context, pool *pgxpool.Pool) ([]Member, error) {
	rows, err := pool.Query(ctx, `
		SELECT m.email, m.joined, count(e.key_id) FILTER (WHERE e.status = 'active')
		FROM (SELECT lower(owner_email) AS email, min(created_at) AS joined FROM personal_keys GROUP BY 1) m
		LEFT JOIN environment_keys e ON lower(e.owner_email) = m.email
		GROUP BY m.email, m.joined
		ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.Email, &m.Joined, &m.EnvironmentKeys); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// EnvironmentKeyRef names the Environment an environment key (ekid_) belongs to.
type EnvironmentKeyRef struct {
	KeyID, Environment, Name, Owner string
}

// ListEnvironmentKeyRefs returns every environment key, revoked ones included:
// traffic in a reporting window may come from a key revoked since.
func ListEnvironmentKeyRefs(ctx context.Context, pool *pgxpool.Pool) ([]EnvironmentKeyRef, error) {
	rows, err := pool.Query(ctx, `SELECT key_id, environment, name, lower(owner_email) FROM environment_keys ORDER BY key_id`)
	if err != nil {
		return nil, fmt.Errorf("list environment keys: %w", err)
	}
	defer rows.Close()
	var out []EnvironmentKeyRef
	for rows.Next() {
		var r EnvironmentKeyRef
		if err := rows.Scan(&r.KeyID, &r.Environment, &r.Name, &r.Owner); err != nil {
			return nil, fmt.Errorf("scan environment key: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
