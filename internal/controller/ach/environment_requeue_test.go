// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	"github.com/ackstorm/ach/internal/snapshot"
)

// TestEnvUnresolvedModelRequeuesSoon: a model missing from the LiteLLM
// snapshot is re-checked on the unresolved cadence, not the 5-minute tick,
// since nothing enqueues the Environment when the model appears.
func TestEnvUnresolvedModelRequeuesSoon(t *testing.T) {
	ctx := context.Background()
	accessGroupFake.Reset()
	accessGroupFake.SeedTeam("default", "t-uuid-default")
	cr := &achv1alpha1.Environment{
		ObjectMeta: metav1.ObjectMeta{Name: "test-env-unresolved-model", Namespace: WatchNamespace},
		Spec: achv1alpha1.EnvironmentSpec{
			AuthorizedTeams: []string{"default"},
			Runtime:         achv1alpha1.RuntimeBlock{Models: []string{"not-in-litellm"}},
		},
	}
	if err := k8sClient.Create(ctx, cr); err != nil {
		t.Fatalf("create Environment: %v", err)
	}
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), cr) })
	if !Eventually(func() bool {
		var got achv1alpha1.Environment
		return k8sClient.Get(ctx, client.ObjectKeyFromObject(cr), &got) == nil &&
			len(got.Finalizers) > 0
	}, 10*time.Second, 250*time.Millisecond) {
		t.Fatal("finalizer never added within 10s")
	}

	r := buildPluginTestReconciler(t, WatchNamespace, nil)
	res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cr)})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter != unresolvedRequeueAfter {
		t.Fatalf("RequeueAfter = %s, want %s", res.RequeueAfter, unresolvedRequeueAfter)
	}
}

// A runtime name missing from the snapshot asks LiteLLM again ahead of the
// 5-minute refresh, while the Environment turned unresolved less than
// demandRefreshWindow ago. Past it, a name that never appears costs LiteLLM
// nothing more than the steady refresh.
func TestEnvUnresolvedModelAsksForARefresh(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	accessGroupFake.Reset()
	accessGroupFake.SeedTeam("default", "t-uuid-default")
	cr := &achv1alpha1.Environment{
		ObjectMeta: metav1.ObjectMeta{Name: "test-env-demand-refresh", Namespace: WatchNamespace},
		Spec: achv1alpha1.EnvironmentSpec{
			AuthorizedTeams: []string{"default"},
			Runtime:         achv1alpha1.RuntimeBlock{Models: []string{"not-in-litellm"}},
		},
	}
	if err := k8sClient.Create(ctx, cr); err != nil {
		t.Fatalf("create Environment: %v", err)
	}
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), cr) })
	key := client.ObjectKeyFromObject(cr)
	if !Eventually(func() bool {
		var got achv1alpha1.Environment
		return k8sClient.Get(ctx, key, &got) == nil && len(got.Finalizers) > 0
	}, 10*time.Second, 250*time.Millisecond) {
		t.Fatal("finalizer never added within 10s")
	}

	// reconcileThenStart reconciles against a Snapshotter that has not run
	// yet, then starts it and returns LiteLLM's list calls: Start's own first
	// refresh, plus one when the reconcile asked.
	reconcileThenStart := func() int64 {
		t.Helper()
		fake := &wiringFakeLiteLLM{}
		r := buildPluginTestReconciler(t, WatchNamespace, nil)
		r.Snapshotter = snapshot.NewSnapshotter(fake, logr.Discard())
		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if res.RequeueAfter != unresolvedRequeueAfter {
			t.Fatalf("RequeueAfter = %s, want %s", res.RequeueAfter, unresolvedRequeueAfter)
		}
		go func() { _ = r.Snapshotter.Start(ctx) }()
		Eventually(func() bool { return fake.listCalls.Load() >= 2 }, time.Second, 10*time.Millisecond)
		return fake.listCalls.Load()
	}
	if got := reconcileThenStart(); got != 2 {
		t.Fatalf("LiteLLM list calls = %d, want 2: the unresolved Environment asks for a refresh", got)
	}

	var got achv1alpha1.Environment
	if err := k8sClient.Get(ctx, key, &got); err != nil {
		t.Fatal(err)
	}
	for i := range got.Status.Conditions {
		if got.Status.Conditions[i].Type == "ExecutionResourcesResolved" {
			got.Status.Conditions[i].LastTransitionTime = metav1.NewTime(time.Now().Add(-demandRefreshWindow - time.Minute))
		}
	}
	if err := k8sClient.Status().Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if got := reconcileThenStart(); got != 1 {
		t.Fatalf("LiteLLM list calls = %d, want 1: past the window nothing asks", got)
	}
}
