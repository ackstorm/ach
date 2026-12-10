// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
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
