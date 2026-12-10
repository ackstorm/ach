//go:build integration

// SPDX-License-Identifier: Apache-2.0

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/db"
)

func TestListMembersAndEnvironmentKeyRefs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	pool, cleanup := setupPostgresForPhase2(t, ctx)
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

	members, err := db.ListMembers(ctx, pool)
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

	refs, err := db.ListEnvironmentKeyRefs(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[1] != (db.EnvironmentKeyRef{KeyID: "ekid_2", Environment: "support", Name: "old", Owner: "ana@x.example"}) {
		t.Fatalf("refs = %+v", refs)
	}
}
