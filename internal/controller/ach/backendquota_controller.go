// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/go-logr/logr"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"k8s.io/apimachinery/pkg/api/equality"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	achdb "github.com/ackstorm/ach/internal/db"
)

// backendQuotasChannel is the NOTIFY channel the forwarder's quota cache
// LISTENs on.
const backendQuotasChannel = "ach_backend_quotas_changed"

// BackendQuotaReconciler projects BackendQuota CRs into backend_quotas.
// Duplicates coexist: the forwarder applies, per target, the quota with the
// alphabetically first name, and a quota that loses its target counts nothing;
// every quota that another one with an earlier name shadows on its target or a
// model gets the advisory Synced=False/NameConflict.
// Pool is nil-tolerant for envtests that exercise only the status surface.
type BackendQuotaReconciler struct {
	client.Client
	Scheme       *runtime.Scheme
	Namespace    string
	Log          logr.Logger
	Pool         *pgxpool.Pool
	ResyncSource chan event.GenericEvent
}

// +kubebuilder:rbac:groups=ach.ackstorm.ai,resources=backendquotas,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=ach.ackstorm.ai,resources=backendquotas/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ach.ackstorm.ai,resources=backendquotas/finalizers,verbs=update

// Reconcile adds or removes the finalizer, writes or deletes the projection
// row with its NOTIFY, and sets or clears the NameConflict advisory.
func (r *BackendQuotaReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("backendquota", req.NamespacedName)

	var cr achv1alpha1.BackendQuota
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	payload := cr.Namespace + "/" + cr.Name

	if !cr.DeletionTimestamp.IsZero() {
		if !controllerutil.ContainsFinalizer(&cr, backendQuotaFinalizer) {
			return ctrl.Result{}, nil
		}
		if r.Pool != nil {
			if err := achdb.WithTxNotify(ctx, r.Pool, backendQuotasChannel, payload, func(tx pgx.Tx) error {
				return achdb.DeleteBackendQuotaTx(ctx, tx, cr.Namespace, cr.Name)
			}); err != nil {
				return ctrl.Result{}, fmt.Errorf("db delete backend_quotas projection: %w", err)
			}
		}
		controllerutil.RemoveFinalizer(&cr, backendQuotaFinalizer)
		return ctrl.Result{}, r.Update(ctx, &cr)
	}

	if !controllerutil.ContainsFinalizer(&cr, backendQuotaFinalizer) {
		controllerutil.AddFinalizer(&cr, backendQuotaFinalizer)
		return ctrl.Result{}, r.Update(ctx, &cr)
	}

	if r.Pool != nil {
		row := achdb.BackendQuotaRow{
			Namespace:          cr.Namespace,
			Name:               cr.Name,
			TargetKind:         cr.Spec.Target.Kind,
			TargetName:         cr.Spec.Target.Name,
			Models:             cr.Spec.Models,
			ObservedGeneration: cr.Generation,
			Limits:             quotaLimits(cr.Spec),
			ResourceVersion:    cr.ResourceVersion,
		}
		if err := achdb.WithTxNotify(ctx, r.Pool, backendQuotasChannel, payload, func(tx pgx.Tx) error {
			return achdb.UpsertBackendQuotaTx(ctx, tx, row)
		}); err != nil {
			return ctrl.Result{}, fmt.Errorf("db upsert backend_quotas projection: %w", err)
		}
	}

	var list achv1alpha1.BackendQuotaList
	if err := r.List(ctx, &list, client.InNamespace(cr.Namespace)); err != nil {
		return ctrl.Result{}, fmt.Errorf("list BackendQuotas: %w", err)
	}
	desired := cr.Status.DeepCopy()
	desired.ObservedGeneration = cr.Generation
	if winner := quotaWinner(list.Items, &cr); winner != "" {
		setExternalRefCondition(&desired.Conditions, "Synced", metav1.ConditionFalse,
			ReasonNameConflict, "shadowed by BackendQuota/"+winner, cr.Generation)
	} else {
		apimeta.RemoveStatusCondition(&desired.Conditions, "Synced")
	}
	if equality.Semantic.DeepEqual(cr.Status, *desired) {
		return ctrl.Result{}, nil
	}
	if err := retryStatusUpdate(ctx, r.Client, &cr, func(fresh *achv1alpha1.BackendQuota) {
		fresh.Status = *desired
	}); err != nil {
		logger.Error(err, "status update failed")
	}
	return ctrl.Result{}, nil
}

// quotaWinner returns the quota that shadows cr under the forwarder's rule
// (internal/forwarder/quota buildIndex), else "": in name order the first
// quota on a target keeps it, a quota that lost its target counts nothing,
// and among the quotas that kept theirs the first to list a model keeps it.
func quotaWinner(items []achv1alpha1.BackendQuota, cr *achv1alpha1.BackendQuota) string {
	live := make([]*achv1alpha1.BackendQuota, 0, len(items))
	for i := range items {
		if items[i].DeletionTimestamp.IsZero() {
			live = append(live, &items[i])
		}
	}
	slices.SortFunc(live, func(a, b *achv1alpha1.BackendQuota) int { return strings.Compare(a.Name, b.Name) })
	targets := map[achv1alpha1.BackendTargetRef]string{}
	models := map[string]string{}
	for _, q := range live {
		if _, taken := targets[q.Spec.Target]; taken {
			continue
		}
		targets[q.Spec.Target] = q.Name
		for _, m := range q.Spec.Models {
			if _, taken := models[m]; !taken {
				models[m] = q.Name
			}
		}
	}
	if w, ok := targets[cr.Spec.Target]; ok && w != cr.Name {
		return w
	}
	for _, m := range cr.Spec.Models {
		if w, ok := models[m]; ok && w != cr.Name {
			return w
		}
	}
	return ""
}

func sharesKey(a, b *achv1alpha1.BackendQuota) bool {
	if a.Spec.Target == b.Spec.Target {
		return true
	}
	for _, m := range a.Spec.Models {
		if slices.Contains(b.Spec.Models, m) {
			return true
		}
	}
	return false
}

// enqueueSiblings re-reconciles every quota sharing a key with the changed
// one, so a winner's create or delete updates the losers' advisory.
func (r *BackendQuotaReconciler) enqueueSiblings(ctx context.Context, obj client.Object) []reconcile.Request {
	changed, ok := obj.(*achv1alpha1.BackendQuota)
	if !ok {
		return nil
	}
	var list achv1alpha1.BackendQuotaList
	if err := r.List(ctx, &list, client.InNamespace(changed.Namespace)); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		s := &list.Items[i]
		if s.Name != changed.Name && sharesKey(s, changed) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(s)})
		}
	}
	return reqs
}

// SetupWithManager registers the reconciler with controller-runtime.
func (r *BackendQuotaReconciler) SetupWithManager(mgr ctrl.Manager) error {
	b := ctrl.NewControllerManagedBy(mgr).
		For(&achv1alpha1.BackendQuota{}).
		Named("ach-backendquota").
		Watches(&achv1alpha1.BackendQuota{}, handler.EnqueueRequestsFromMapFunc(r.enqueueSiblings))
	if r.ResyncSource != nil {
		b = b.WatchesRawSource(source.Channel(r.ResyncSource, &handler.EnqueueRequestForObject{}))
	}
	return b.Complete(r)
}

// quotaLimits lists the spec's limits in the projection's shape.
func quotaLimits(spec achv1alpha1.BackendQuotaSpec) []achdb.QuotaLimit {
	out := make([]achdb.QuotaLimit, 0, len(spec.PerTeam)+2)
	if q := spec.PerUser; q != nil {
		out = append(out, achdb.QuotaLimit{Scope: achdb.ScopePerUser, Calls: q.Calls, Period: q.Period})
	}
	for _, q := range spec.PerTeam {
		out = append(out, achdb.QuotaLimit{Scope: achdb.ScopePerTeam, Team: q.Team, Calls: q.Calls, Period: q.Period})
	}
	if q := spec.Total; q != nil {
		out = append(out, achdb.QuotaLimit{Scope: achdb.ScopeTotal, Calls: q.Calls, Period: q.Period})
	}
	return out
}
