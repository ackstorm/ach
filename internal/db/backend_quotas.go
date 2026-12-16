// SPDX-License-Identifier: Apache-2.0

package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BackendQuotaRow is one backend_quotas row. A limit of 0 means none.
type BackendQuotaRow struct {
	Namespace          string
	Name               string
	TargetKind         string // "MCPServer" | "A2AAgent"
	TargetName         string
	Models             []string
	PerUserCallsPerDay int64
	TotalCallsPerDay   int64
	ObservedGeneration int64
	ResourceVersion    string
	UpdatedAt          time.Time
}

// UpsertBackendQuotaTx writes the row; call it inside WithTxNotify.
func UpsertBackendQuotaTx(ctx context.Context, tx pgx.Tx, r BackendQuotaRow) error {
	models := r.Models
	if models == nil {
		models = []string{}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO backend_quotas
		    (namespace, name, target_kind, target_name, models,
		     per_user_calls_per_day, total_calls_per_day,
		     observed_generation, resource_version, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())
		ON CONFLICT (namespace, name) DO UPDATE SET
		    target_kind            = EXCLUDED.target_kind,
		    target_name            = EXCLUDED.target_name,
		    models                 = EXCLUDED.models,
		    per_user_calls_per_day = EXCLUDED.per_user_calls_per_day,
		    total_calls_per_day    = EXCLUDED.total_calls_per_day,
		    observed_generation    = EXCLUDED.observed_generation,
		    resource_version       = EXCLUDED.resource_version,
		    updated_at             = now()`,
		r.Namespace, r.Name, r.TargetKind, r.TargetName, models,
		r.PerUserCallsPerDay, r.TotalCallsPerDay, r.ObservedGeneration, r.ResourceVersion)
	if err != nil {
		if isTransientPgErr(err) {
			return err
		}
		return fmt.Errorf("db: UpsertBackendQuota(%s/%s): %w", r.Namespace, r.Name, err)
	}
	return nil
}

// DeleteBackendQuotaTx removes the row; call it inside WithTxNotify.
func DeleteBackendQuotaTx(ctx context.Context, tx pgx.Tx, ns, name string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM backend_quotas WHERE namespace = $1 AND name = $2`, ns, name); err != nil {
		if isTransientPgErr(err) {
			return err
		}
		return fmt.Errorf("db: DeleteBackendQuota(%s/%s): %w", ns, name, err)
	}
	return nil
}

// ListAllBackendQuotas returns the namespace's rows ordered by name ASC, the
// order the forwarder's alpha-first resolution relies on.
func ListAllBackendQuotas(ctx context.Context, pool *pgxpool.Pool, ns string) ([]BackendQuotaRow, error) {
	rows, err := pool.Query(ctx, `
		SELECT namespace, name, target_kind, target_name, models,
		       per_user_calls_per_day, total_calls_per_day,
		       observed_generation, resource_version, updated_at
		  FROM backend_quotas
		 WHERE namespace = $1
		 ORDER BY name ASC`, ns)
	if err != nil {
		if isTransientPgErr(err) {
			return nil, err
		}
		return nil, fmt.Errorf("db: ListAllBackendQuotas(%s): %w", ns, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (BackendQuotaRow, error) {
		var r BackendQuotaRow
		err := row.Scan(&r.Namespace, &r.Name, &r.TargetKind, &r.TargetName, &r.Models,
			&r.PerUserCallsPerDay, &r.TotalCallsPerDay,
			&r.ObservedGeneration, &r.ResourceVersion, &r.UpdatedAt)
		return r, err
	})
	if err != nil {
		if isTransientPgErr(err) {
			return nil, err
		}
		return nil, fmt.Errorf("db: ListAllBackendQuotas(%s): %w", ns, err)
	}
	return out, nil
}
