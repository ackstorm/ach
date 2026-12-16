// SPDX-License-Identifier: Apache-2.0

package quota

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ackstorm/ach/internal/db"
)

// Channel is the NOTIFY channel the operator fires on every backend_quotas write.
const Channel = "ach_backend_quotas_changed"

// refreshInterval bounds staleness when a NOTIFY is missed.
const refreshInterval = 5 * time.Minute

type targetKey struct{ Kind, Name string }

type index struct {
	targets map[targetKey]db.BackendQuotaRow
	models  map[string]db.BackendQuotaRow
}

// Cache is the forwarder's read side of backend_quotas. Until the first
// refresh succeeds it holds no quota.
type Cache struct {
	pool *pgxpool.Pool
	ns   string
	log  logr.Logger
	idx  atomic.Pointer[index]
}

func New(pool *pgxpool.Pool, ns string, log logr.Logger) *Cache {
	c := &Cache{pool: pool, ns: ns, log: log}
	c.idx.Store(buildIndex(nil))
	return c
}

// ForTarget returns the quota that counts /mcp/<name> or /a2a/<name>, or nil.
func (c *Cache) ForTarget(kind, name string) *db.BackendQuotaRow {
	if r, ok := c.idx.Load().targets[targetKey{kind, name}]; ok {
		return &r
	}
	return nil
}

// ForModel returns the quota that counts /v1 calls for model, or nil.
func (c *Cache) ForModel(model string) *db.BackendQuotaRow {
	if r, ok := c.idx.Load().models[model]; ok {
		return &r
	}
	return nil
}

func (c *Cache) Refresh(ctx context.Context) error {
	rows, err := db.ListAllBackendQuotas(ctx, c.pool, c.ns)
	if err != nil {
		return err
	}
	c.idx.Store(buildIndex(rows))
	return nil
}

// Run refreshes once, then on every NOTIFY and every refreshInterval.
func (c *Cache) Run(ctx context.Context) error {
	return db.RunRefreshLoop(ctx, c.pool, Channel, refreshInterval, c.log, c.Refresh)
}

// buildIndex keys rows (name ASC) by target, first claim wins. A quota that
// lost its target counts nothing, its models included; among the winners the
// first to list a model keeps it.
func buildIndex(rows []db.BackendQuotaRow) *index {
	idx := &index{targets: map[targetKey]db.BackendQuotaRow{}, models: map[string]db.BackendQuotaRow{}}
	for _, r := range rows {
		k := targetKey{r.TargetKind, r.TargetName}
		if _, taken := idx.targets[k]; taken {
			continue
		}
		idx.targets[k] = r
		for _, m := range r.Models {
			if _, ok := idx.models[m]; !ok {
				idx.models[m] = r
			}
		}
	}
	return idx
}
