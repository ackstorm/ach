//go:build integration

// SPDX-License-Identifier: Apache-2.0

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/db/dbtest"
)

func TestUpsertGetListSkills(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, cleanup := setupPostgresForPhase2(t, ctx)
	defer cleanup()

	last := time.Now()
	for _, name := range []string{"bravo", "alpha"} {
		if err := dbtest.UpsertSkill(ctx, pool, db.SkillRow{
			Namespace: "ach", Name: name, StorageLocation: "/var/cache/ach/skill/" + name + ".tar.gz",
			LastSuccessfulRefresh: &last, MaxStalenessSeconds: 600, ResourceVersion: "1",
		}); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	got, err := db.ListSkills(ctx, pool, "ach")
	if err != nil || len(got) != 2 || got[0].Name != "alpha" || got[1].Name != "bravo" {
		t.Fatalf("ListSkills = %+v err=%v, want alpha,bravo", got, err)
	}
	one, err := dbtest.GetSkillByName(ctx, pool, "ach", "alpha")
	if err != nil || one == nil || one.MaxStalenessSeconds != 600 {
		t.Fatalf("GetSkillByName = %+v err=%v", one, err)
	}
	res, err := db.ResolveSkillByName(ctx, pool, "ach", "alpha", "")
	if err != nil || res == nil || res.LastSuccessfulRefresh == nil {
		t.Fatalf("ResolveSkillByName = %+v err=%v", res, err)
	}
	if err := dbtest.DeleteSkill(ctx, pool, "ach", "alpha"); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}
	got, _ = db.ListSkills(ctx, pool, "ach")
	if len(got) != 1 || got[0].Name != "bravo" {
		t.Errorf("after delete want only bravo; got %+v", got)
	}
	if err := dbtest.DeleteSkill(ctx, pool, "ach", "bravo"); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}
}

// Every content kind and marketplace keeps its spec.description; an update
// replaces it and an empty one is not listed.
func TestListDescriptions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, cleanup := setupPostgresForPhase2(t, ctx)
	defer cleanup()

	seed := func(text string) {
		t.Helper()
		for kind, err := range map[string]error{
			"plugin":      dbtest.UpsertPlugin(ctx, pool, db.PluginRow{Namespace: "desc", Name: "a", ResourceVersion: "1", Description: text}),
			"skill":       dbtest.UpsertSkill(ctx, pool, db.SkillRow{Namespace: "desc", Name: "a", ResourceVersion: "1", Description: text}),
			"prompt":      dbtest.UpsertPrompt(ctx, pool, db.PromptRow{Namespace: "desc", Name: "a", ResourceVersion: "1", Description: text}),
			"instruction": dbtest.UpsertInstruction(ctx, pool, db.InstructionRow{Namespace: "desc", Name: "a", ResourceVersion: "1", Description: text}),
			"artifact":    dbtest.UpsertArtifact(ctx, pool, db.ArtifactRow{Namespace: "desc", Name: "a", Scope: "object", ResourceVersion: "1", Description: text}),
			"pluginmarketplace": dbtest.UpsertMarketplace(ctx, pool, db.MarketplaceRow{
				Namespace: "desc", Name: "a", ResourceVersion: "1", Description: text}),
			"skillmarketplace": dbtest.UpsertSkillMarketplace(ctx, pool, db.SkillMarketplaceRow{
				Namespace: "desc", Name: "a", ResourceVersion: "1", Description: text}),
		} {
			if err != nil {
				t.Fatalf("seed %s: %v", kind, err)
			}
		}
	}
	for _, text := range []string{"first", "second", ""} {
		seed(text)
		got, err := db.ListDescriptions(ctx, pool, "desc")
		if err != nil {
			t.Fatal(err)
		}
		want := 7
		if text == "" {
			want = 0
		}
		if len(got) != want {
			t.Errorf("%q: %v, want %d entries", text, got, want)
		}
		for key, v := range got {
			if v != text || key[1] != "a" {
				t.Errorf("%v = %q, want %q", key, v, text)
			}
		}
	}
}
