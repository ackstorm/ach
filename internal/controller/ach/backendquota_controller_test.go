// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	achdb "github.com/ackstorm/ach/internal/db"
)

func bq(name, kind, target string, models ...string) achv1alpha1.BackendQuota {
	return achv1alpha1.BackendQuota{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: achv1alpha1.BackendQuotaSpec{
			Target: achv1alpha1.BackendTargetRef{Kind: kind, Name: target},
			Models: models,
		},
	}
}

func TestQuotaWinner(t *testing.T) {
	items := []achv1alpha1.BackendQuota{
		bq("aaa", "A2AAgent", "codex", "agent.codex"),
		bq("mmm", "A2AAgent", "other", "agent.codex"), // shares only a model
		bq("zzz", "A2AAgent", "codex"),                // shares the target
		bq("solo", "MCPServer", "codex"),              // same name, other kind
		bq("bbb", "A2AAgent", "codex", "agent.x"),     // loses its target to aaa, so counts nothing
		bq("ccc", "A2AAgent", "third", "agent.x"),     // keeps agent.x: bbb does not hold it
	}
	for _, tc := range []struct{ cr, want string }{
		{"aaa", ""}, {"mmm", "aaa"}, {"zzz", "aaa"}, {"solo", ""}, {"bbb", "aaa"}, {"ccc", ""},
	} {
		var cr *achv1alpha1.BackendQuota
		for i := range items {
			if items[i].Name == tc.cr {
				cr = &items[i]
			}
		}
		if got := quotaWinner(items, cr); got != tc.want {
			t.Errorf("quotaWinner(%s) = %q, want %q", tc.cr, got, tc.want)
		}
	}
}

// A quota shadowed on a model by an earlier name gets the NameConflict
// advisory, the winner none; deleting the winner clears it.
func TestBackendQuota_SharedModelNameConflict(t *testing.T) {
	ctx := context.Background()
	mk := func(name, target string, models ...string) *achv1alpha1.BackendQuota {
		q := bq(name, "A2AAgent", target, models...)
		q.Namespace = WatchNamespace
		q.Spec.Total = &achv1alpha1.CallQuota{Calls: 5, Period: "day"}
		return &q
	}
	aaa := mk("bq-aaa", "codex", "agent.codex")
	zzz := mk("bq-zzz", "other", "agent.codex")
	for _, cr := range []*achv1alpha1.BackendQuota{aaa, zzz} {
		if err := k8sClient.Create(ctx, cr); err != nil {
			t.Fatalf("create %s: %v", cr.Name, err)
		}
		c := cr
		t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), c) })
	}

	synced := func(cr *achv1alpha1.BackendQuota) (*metav1.Condition, []string) {
		var got achv1alpha1.BackendQuota
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), &got); err != nil {
			return nil, nil
		}
		return apimeta.FindStatusCondition(got.Status.Conditions, "Synced"), got.Finalizers
	}

	if !Eventually(func() bool {
		cond, fin := synced(zzz)
		return cond != nil && cond.Status == metav1.ConditionFalse && cond.Reason == ReasonNameConflict &&
			strings.Contains(cond.Message, "BackendQuota/bq-aaa") &&
			controllerutil.ContainsFinalizer(&achv1alpha1.BackendQuota{ObjectMeta: metav1.ObjectMeta{Finalizers: fin}}, backendQuotaFinalizer)
	}, 30*time.Second, 250*time.Millisecond) {
		t.Fatal("bq-zzz never got Synced=False/NameConflict referencing bq-aaa with its finalizer")
	}
	if cond, _ := synced(aaa); cond != nil {
		t.Fatalf("bq-aaa (winner) carries Synced %+v", cond)
	}

	if err := k8sClient.Delete(ctx, aaa); err != nil {
		t.Fatalf("delete bq-aaa: %v", err)
	}
	if !Eventually(func() bool {
		cond, _ := synced(zzz)
		return cond == nil
	}, 30*time.Second, 250*time.Millisecond) {
		t.Fatal("bq-zzz NameConflict not cleared after bq-aaa was deleted")
	}
}

func TestQuotaLimits(t *testing.T) {
	got := quotaLimits(achv1alpha1.BackendQuotaSpec{
		PerUser: &achv1alpha1.CallQuota{Calls: 10, Period: "day"},
		PerTeam: []achv1alpha1.TeamCallQuota{{Team: "growth", CallQuota: achv1alpha1.CallQuota{Calls: 200, Period: "month"}}},
		Total:   &achv1alpha1.CallQuota{Calls: 500, Period: "week"},
	})
	want := []achdb.QuotaLimit{
		{Scope: achdb.ScopePerUser, Calls: 10, Period: "day"},
		{Scope: achdb.ScopePerTeam, Team: "growth", Calls: 200, Period: "month"},
		{Scope: achdb.ScopeTotal, Calls: 500, Period: "week"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("quotaLimits = %+v, want %+v", got, want)
	}
}
