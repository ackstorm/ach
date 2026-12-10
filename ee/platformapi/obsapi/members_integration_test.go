//go:build integration

// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/ackstorm/ach/internal/db"
)

// setupPostgres starts a migrated postgres:16-alpine for one test.
func setupPostgres(t *testing.T, ctx context.Context) (*pgxpool.Pool, func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test requires Docker; -short specified")
	}
	pgC, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("ach_org_test"), tcpostgres.WithUsername("ach_org_test"), tcpostgres.WithPassword("ach_org_test"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(60*time.Second)))
	if err != nil {
		t.Fatalf("docker required: %v", err)
	}
	stop := func() { _ = pgC.Terminate(context.Background()) }
	conn, err := pgC.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		stop()
		t.Fatalf("conn string: %v", err)
	}
	migPath, err := filepath.Abs("../../../db/migrations")
	if err != nil {
		stop()
		t.Fatalf("migrations path: %v", err)
	}
	if err := db.Migrate(conn, migPath); err != nil {
		stop()
		t.Fatalf("migrate: %v", err)
	}
	pool, err := db.Open(ctx, conn)
	if err != nil {
		stop()
		t.Fatalf("open: %v", err)
	}
	return pool, func() { pool.Close(); stop() }
}

func mustExec(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql); err != nil {
		t.Fatalf("exec: %v", err)
	}
}

func TestListMembersAndEnvironmentKeyRefs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool, cleanup := setupPostgres(t, ctx)
	defer cleanup()

	mustExec(t, ctx, pool, `
		INSERT INTO personal_keys (key_id, credential_hash, owner_email, status, expires_at, created_at)
		VALUES ('pkid_a1', 'h1', 'Ana@x.example', 'revoked', now() + interval '1 day', now() - interval '10 days'),
		       ('pkid_a2', 'h2', 'ana@x.example', 'active', now() + interval '1 day', now() - interval '2 days'),
		       ('pkid_b1', 'h3', 'bo@x.example', 'active', now() + interval '1 day', now() - interval '1 day')`)
	mustExec(t, ctx, pool, `
		INSERT INTO environment_keys (key_id, credential_hash, environment, owner_email, name, status)
		VALUES ('ekid_1', 'e1', 'support', 'ana@x.example', 'bot', 'active'),
		       ('ekid_2', 'e2', 'support', 'ana@x.example', 'old', 'revoked')`)

	members, err := ListMembers(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 || members[0].Email != "ana@x.example" || members[1].Email != "bo@x.example" {
		t.Fatalf("members = %+v", members)
	}
	if age := time.Since(members[0].Joined); age < 9*24*time.Hour {
		t.Errorf("ana joined %v ago; want her first key (10 days)", age)
	}
	if members[0].EnvironmentKeys != 1 || members[1].EnvironmentKeys != 0 {
		t.Errorf("active environment keys = %d, %d; want 1, 0", members[0].EnvironmentKeys, members[1].EnvironmentKeys)
	}

	refs, err := ListEnvironmentKeyRefs(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[1] != (EnvironmentKeyRef{KeyID: "ekid_2", Environment: "support", Name: "old", Owner: "ana@x.example"}) {
		t.Fatalf("refs = %+v", refs)
	}
}
