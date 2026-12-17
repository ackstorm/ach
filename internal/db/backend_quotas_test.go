//go:build integration

// SPDX-License-Identifier: Apache-2.0

package db_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ackstorm/ach/internal/db"
)

var aaaLimits = []db.QuotaLimit{
	{Scope: db.ScopePerUser, Calls: 10, Period: "day"},
	{Scope: db.ScopePerTeam, Team: "growth", Calls: 200, Period: "month"},
	{Scope: db.ScopeTotal, Calls: 500, Period: "week"},
}

func TestBackendQuota_RoundTripOrderAndDelete(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, cleanup := setupPostgresForPhase2(t, ctx)
	defer cleanup()

	ns := "ns-" + t.Name()
	rows := []db.BackendQuotaRow{
		{Namespace: ns, Name: "zzz", TargetKind: "MCPServer", TargetName: "ctx7", ResourceVersion: "1"},
		{Namespace: ns, Name: "aaa", TargetKind: "A2AAgent", TargetName: "codex",
			Models: []string{"agent.codex"}, Limits: aaaLimits, ResourceVersion: "1"},
	}
	for _, r := range rows {
		if err := db.WithTxNotify(ctx, pool, "ach_backend_quotas_changed", r.Name, func(tx pgx.Tx) error {
			return db.UpsertBackendQuotaTx(ctx, tx, r)
		}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.ListAllBackendQuotas(ctx, pool, ns)
	if err != nil || len(got) != 2 || got[0].Name != "aaa" || got[1].Name != "zzz" {
		t.Fatalf("list: %+v err %v, want aaa then zzz", got, err)
	}
	if !slices.Equal(got[0].Models, []string{"agent.codex"}) || !slices.Equal(got[0].Limits, aaaLimits) ||
		len(got[1].Limits) != 0 || len(got[1].Models) != 0 {
		t.Fatalf("fields: %+v", got)
	}
	if err := db.WithTxNotify(ctx, pool, "ach_backend_quotas_changed", "aaa", func(tx pgx.Tx) error {
		return db.DeleteBackendQuotaTx(ctx, tx, ns, "aaa")
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListAllBackendQuotas(ctx, pool, ns); len(got) != 1 {
		t.Fatalf("after delete: %+v", got)
	}
}
