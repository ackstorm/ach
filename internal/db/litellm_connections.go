// SPDX-License-Identifier: Apache-2.0

// Package db helpers for the litellm_connections projection table (issue #34).
//
// The operator's LiteLLMConnection reconciler projects the CR spec here. No
// service reads it today: platform-api, the forwarder and content-service take
// LiteLLM from env. Steady state: a single row named 'default' in the
// operator's namespace.
//
// SQL discipline mirrors environments.go: origin-gated UPSERT via ON CONFLICT
// WHERE existing.origin = 'cr' so a UI-managed row (future) cannot be
// clobbered by the operator. ErrOriginConflict is returned on the filter
// miss; transient pgconn 08/57 errors propagate raw for controller-runtime
// backoff.

package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// LiteLLMConnectionRow mirrors the litellm_connections row schema after
// migration 000006. (Namespace, Name) form the PRIMARY KEY; the operator
// always writes Name='default'.
type LiteLLMConnectionRow struct {
	Namespace                string
	Name                     string
	Endpoint                 string
	MasterKeySecretNamespace string
	MasterKeySecretName      string
	MasterKeySecretKey       string
	ResourceVersion          string
	UpdatedAt                time.Time
	Origin                   string // "cr" | "ui"
	Locked                   bool
}

const upsertLiteLLMConnectionSQL = `
	INSERT INTO litellm_connections
	    (namespace, name, endpoint,
	     master_key_secret_namespace, master_key_secret_name, master_key_secret_key,
	     resource_version, updated_at, origin, locked)
	VALUES ($1, $2, $3, $4, $5, $6, $7, now(), 'cr', TRUE)
	ON CONFLICT (namespace, name) DO UPDATE SET
	    endpoint                    = EXCLUDED.endpoint,
	    master_key_secret_namespace = EXCLUDED.master_key_secret_namespace,
	    master_key_secret_name      = EXCLUDED.master_key_secret_name,
	    master_key_secret_key       = EXCLUDED.master_key_secret_key,
	    resource_version            = EXCLUDED.resource_version,
	    updated_at                  = now(),
	    locked                      = TRUE
	WHERE litellm_connections.origin = 'cr'
	RETURNING namespace
`

// UpsertLiteLLMConnectionTx exposes the tx-form upsert for callers inside
// db.WithTxNotify.
func UpsertLiteLLMConnectionTx(ctx context.Context, tx pgx.Tx, row LiteLLMConnectionRow) error {
	var ns string
	err := tx.QueryRow(ctx, upsertLiteLLMConnectionSQL,
		row.Namespace, row.Name, row.Endpoint,
		row.MasterKeySecretNamespace, row.MasterKeySecretName, row.MasterKeySecretKey,
		row.ResourceVersion,
	).Scan(&ns)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOriginConflict
		}
		if isTransientPgErr(err) {
			return err
		}
		return fmt.Errorf("db: UpsertLiteLLMConnection(%s/%s): %w", row.Namespace, row.Name, err)
	}
	return nil
}

const deleteLiteLLMConnectionSQL = `DELETE FROM litellm_connections WHERE namespace = $1 AND name = $2`

// DeleteLiteLLMConnectionTx removes the row keyed by (namespace, name) inside an outer
// transaction (db.WithTxNotify). Absence is not an error.
func DeleteLiteLLMConnectionTx(ctx context.Context, tx pgx.Tx, ns, name string) error {
	if _, err := tx.Exec(ctx, deleteLiteLLMConnectionSQL, ns, name); err != nil {
		if isTransientPgErr(err) {
			return err
		}
		return fmt.Errorf("db: DeleteLiteLLMConnection(%s/%s): %w", ns, name, err)
	}
	return nil
}
