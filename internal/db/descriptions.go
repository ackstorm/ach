// SPDX-License-Identifier: Apache-2.0

package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ListDescriptions returns the non-empty spec.description of every content
// object and marketplace in ns, by kind (plugin, pluginmarketplace…) and name.
func ListDescriptions(ctx context.Context, pool *pgxpool.Pool, ns string) (map[[2]string]string, error) {
	const sql = `
		SELECT kind, name, description FROM (
		              SELECT 'plugin' AS kind, namespace, name, description FROM plugins
		    UNION ALL SELECT 'skill',             namespace, name, description FROM skills
		    UNION ALL SELECT 'prompt',            namespace, name, description FROM prompts
		    UNION ALL SELECT 'instruction',       namespace, name, description FROM instructions
		    UNION ALL SELECT 'artifact',          namespace, name, description FROM artifacts
		    UNION ALL SELECT 'pluginmarketplace', namespace, name, description FROM marketplaces
		    UNION ALL SELECT 'skillmarketplace',  namespace, name, description FROM skill_marketplaces
		) d
		 WHERE namespace = $1 AND description <> ''
	`
	rows, err := pool.Query(ctx, sql, ns)
	if err != nil {
		if isTransientPgErr(err) {
			return nil, err
		}
		return nil, fmt.Errorf("db: ListDescriptions(%s): %w", ns, err)
	}
	defer rows.Close()
	out := map[[2]string]string{}
	for rows.Next() {
		var key [2]string
		var text string
		if err := rows.Scan(&key[0], &key[1], &text); err != nil {
			return nil, fmt.Errorf("db: ListDescriptions(%s) scan: %w", ns, err)
		}
		out[key] = text
	}
	if err := rows.Err(); err != nil {
		if isTransientPgErr(err) {
			return nil, err
		}
		return nil, fmt.Errorf("db: ListDescriptions(%s) iterate: %w", ns, err)
	}
	return out, nil
}
