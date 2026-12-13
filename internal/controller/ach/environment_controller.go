// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	achdb "github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/litellm"
	achmetrics "github.com/ackstorm/ach/internal/metrics"
	"github.com/ackstorm/ach/internal/refparse"
	"github.com/ackstorm/ach/internal/snapshot"
)

// environmentsChannel is the NOTIFY channel emitted on every Environment
// projection write/delete (issue #34). Consumers waking on this
// channel select the matching row to drive their read-side caches.
const environmentsChannel = "ach_environments_changed"

// reasonResourceUnresolved is the ExecutionResourcesResolved=False reason
// when any spec.runtime.* or context.* entry did not resolve. Named (rather
// than inline) because Task 4's envtest asserts against it directly.
const reasonResourceUnresolved = "ResourceUnresolved"

// ekDrainMaxIterations bounds the §6.5 step-4 drain loop. Phase 1 has
// zero ek_ rows, so the first listing returns 0 and the loop exits on
// iteration 0; the cap exists to document the W3-concrete contract for
// Phase 3+ when ek_ rows start appearing.
const ekDrainMaxIterations = 10

// ekDrainSleep is the pause between drain iterations when active rows
// remain. The value is small because the loop is per-CR-deletion and
// only spins while a concurrent ek_ creation is committing.
const ekDrainSleep = 100 * time.Millisecond

// EnvironmentReconciler reconciles a Environment object per Hub §6.5
// (deletion drain) plus the standard finalizer add/remove lifecycle
// (CRD-06).
//
// Field semantics:
//
//   - client.Client (embedded): K8s API access (Get/Update/Status).
//   - Scheme: runtime scheme — required by controller-runtime.
//   - LiteLLM: the litellm.Client interface; production wires the REST
//     client, tests litellmtest.NoopClient.
//   - Namespace: the WATCH_NAMESPACE the reconciler is scoped to
//     (MULTI-01). cmd/operator/main.go (Plan 06) injects watchNS.
//   - Log: structured logger, scoped with .WithName("Environment").
//   - DB: optional pgxpool.Pool. Nil in Phase 1 envtest/unit tests
//     (the ek_ drain trivially skips); Plan 06 injects the real pool
//     for production. The drain code path is exercised whenever DB is
//     non-nil — Phase 1 cluster smoke runs against a DB-backed pool.
//   - Snapshotter: D-13. Plan 02-09 wires *snapshot.Snapshotter (an
//     atomic.Pointer-backed LiteLLM resource cache refreshed every
//     5 minutes). Reconcile reads via Snapshot() — lock-free. Nil in
//     Phase 1 unit tests; the steady-state branch emits the back-compat
//     AccessGroupSynced=Unknown reason="Initializing" condition in that
//     case so existing envtests stay green.
type EnvironmentReconciler struct {
	client.Client
	Scheme    *runtime.Scheme
	LiteLLM   litellm.Client
	Namespace string
	Log       logr.Logger
	DB        *pgxpool.Pool
	// ListEKsForRevoke is revokeEnvironmentKeys's test seam (see
	// listEKsForRevokeFn's doc comment in environment_shellteam.go);
	// nil in production, where the real achdb helper is used against DB.
	ListEKsForRevoke listEKsForRevokeFn
	// Phase 2 (Plan 02-09 wires from cmd/operator/main.go):
	Snapshotter *snapshot.Snapshotter
	// Issue #34 (A10/A11): external source.Channel feed used by the
	// resync runnable (periodic full re-list) and the refreshsignal
	// listener (NOTIFY ach_refresh). When non-nil the SetupWithManager
	// wires WatchesRawSource on the corresponding builder.
	ResyncSource chan event.GenericEvent

	// Metrics is the operator collector set (G7). Nil-tolerant: unit/
	// envtest leave it unset and skip the ach_environment_available gauge.
	Metrics *achmetrics.OperatorCollectors

	// mirrorUnconverged suppresses repeat mirror repairs for an
	// Environment whose LiteLLM team mirror did NOT converge after the
	// two-PUT sequence. Key "<ns>/<name>" → the generation observed when
	// the repair failed. Without it a LiteLLM that changes the delta
	// semantics would turn every 5-minute resync into two futile writes,
	// forever and silently. Cleared as soon as the mirror is seen healthy
	// or the spec generation changes.
	mirrorUnconverged sync.Map
}

// recordAvailableGauge sets ach_environment_available{name} to 1 when the
// rolled-up Available condition is True, else 0 (G7). Nil-tolerant.
func (r *EnvironmentReconciler) recordAvailableGauge(name string, available metav1.Condition) {
	if r.Metrics == nil {
		return
	}
	v := 0.0
	if available.Status == metav1.ConditionTrue {
		v = 1.0
	}
	r.Metrics.EnvironmentAvailable.WithLabelValues(name).Set(v)
}

// +kubebuilder:rbac:groups=ach.ackstorm.ai,resources=environments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=ach.ackstorm.ai,resources=environments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ach.ackstorm.ai,resources=environments/finalizers,verbs=update

// Reconcile implements the Phase 1 Environment lifecycle:
//
//   - Step 1: fetch the CR. NotFound → no-op.
//   - Step 2a (deletion path, §6.5):
//     i.   Delete LiteLLM access group <name> (§6.5 step 2 — runtime barrier).
//     ii.  Delete LiteLLM tag <name>          (§6.5 step 3).
//     iii. Drain ek_ rows                     (§6.5 step 4 — Phase 1 real code per D-12).
//     iv.  Delete the projection row.
//     v.   RemoveFinalizer                    (§6.5 step 5).
//   - Step 2b (finalizer-add path): controllerutil.AddFinalizer + Update.
//   - Step 3 (steady state, Phase 2 — OP-13 / Hub §6.4):
//     read the LiteLLM snapshot (lock-free via r.Snapshotter.Snapshot),
//     compute spec.runtime.{Models,MCPServers,A2AAgents} \ snapshot
//     (set difference), record unresolved entries in
//     env.Status.UnresolvedRuntime, flip ExecutionResourcesResolved
//     condition per Hub §6.6 closed set (Resolved when empty,
//     ResourceUnresolved when non-empty), prepend "snapshot stale
//     (LiteLLM unreachable); " to the message when the snapshot's
//     Stale flag is set (D-14). Return ctrl.Result{RequeueAfter:
//     5*time.Minute} per Hub §6.4 — event-driven reconciles fire
//     immediately on spec change; the requeue is the fallback for
//     snapshot drift detection. When r.Snapshotter is nil (Phase 1
//     unit-test mode), emit AccessGroupSynced=Unknown reason=
//     "Initializing" for back-compat with existing envtests.
func (r *EnvironmentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx).WithValues("environment", req.NamespacedName)

	// ─── Step 1: Fetch the CR ──────────────────────────────────────
	var env achv1alpha1.Environment
	if err := r.Get(ctx, req.NamespacedName, &env); err != nil {
		if apierrors.IsNotFound(err) {
			// CR already gone; finalizer flow either ran on a previous
			// reconcile or never installed. Nothing to do.
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// ─── Step 2a: Deletion path — §6.5 drain ───────────────────────
	if !env.DeletionTimestamp.IsZero() {
		return r.reconcileDeletion(ctx, &env, logger)
	}

	// ─── Step 2b: Finalizer-add path ───────────────────────────────
	if !controllerutil.ContainsFinalizer(&env, environmentFinalizer) {
		controllerutil.AddFinalizer(&env, environmentFinalizer)
		if err := r.Update(ctx, &env); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// ─── Step 3: Steady state — ExecutionResourcesResolved (OP-13) ──
	//
	// When the Snapshotter is not wired (Phase 1 unit-test mode), emit
	// the back-compat AccessGroupSynced=Unknown reason="Initializing"
	// condition so the existing finalizer envtest stays green. Plan
	// 02-09 will wire r.Snapshotter from cmd/operator/main.go via
	// mgr.Add(snapshotter); production reconciles always take the full
	// branch below.
	if r.Snapshotter == nil {
		// Phase 1 unit-test back-compat: emit AccessGroupSynced=Unknown
		// (J.6 placeholder), then run the §9 rollup over the resulting
		// conditions slice so envtest assertions on Available are
		// stable even without a wired Snapshotter.
		apimeta.SetStatusCondition(&env.Status.Conditions, metav1.Condition{
			Type:               "AccessGroupSynced",
			Status:             metav1.ConditionUnknown,
			Reason:             ReasonInitializing,
			Message:            "snapshotter not wired (unit-test mode)",
			ObservedGeneration: env.Generation,
			LastTransitionTime: metav1.Now(),
		})
		available := computeAvailable(env.Status.Conditions)
		available.ObservedGeneration = env.Generation
		available.LastTransitionTime = metav1.Now()
		apimeta.SetStatusCondition(&env.Status.Conditions, available)
		r.recordAvailableGauge(env.Name, available)
		env.Status.ObservedGeneration = env.Generation
		// Spec v4 §5.2 / D-15: dual-write the projection row BEFORE the
		// best-effort K8s Status update. The back-compat branch ships
		// placeholder Unknown conditions for AccessGroupSynced /
		// ExecutionResourcesResolved — the JSON marshal still works and
		// envtest mode gets the projection row Plan 05-05 will read.
		if err := r.writeEnvironmentProjection(ctx, &env, available); err != nil {
			return ctrl.Result{}, err
		}
		desiredStatus := env.Status
		if err := retryStatusUpdate(ctx, r.Client, &env, func(fresh *achv1alpha1.Environment) {
			fresh.Status = desiredStatus
		}); err != nil {
			logger.Error(err, "status update failed")
		}
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
	}

	// Read the LiteLLM snapshot (lock-free) and compute set difference
	// spec.runtime.X \ snapshot.X for X ∈ {Models, MCPServers, A2AAgents, Guardrails}.
	// Lookup cost is O(n) in spec.runtime size, NOT in snapshot size.
	snap := r.Snapshotter.Snapshot()
	groupMCP, groupAgents, ok := expandRuntimeGroups(&env, snap)
	if !ok {
		logger.Info("runtime groups declared but LiteLLM snapshot not yet refreshed; requeueing")
		return ctrl.Result{RequeueAfter: staleRequeueAfter}, nil
	}
	unresolved := runtimeUnresolved(env.Spec.Runtime, snap)
	runtimeMissing := len(unresolved.Models) + len(unresolved.MCPServers) +
		len(unresolved.A2AAgents) + len(unresolved.Guardrails)
	totalUnresolved := runtimeMissing

	// Context content closed-set (handoff item 4 / Task B9): a listed plugin or
	// skill or instruction must resolve AND have content synced — see
	// contextContentUnresolved.
	unresolvedContent, err := r.contextContentUnresolved(ctx, &env)
	if err != nil {
		return ctrl.Result{}, err
	}
	totalUnresolved += unresolvedContent.total()

	// Hub §6.6 closed set for ExecutionResourcesResolved:
	//   True  + reason=Resolved          — every spec.runtime.* found
	//   False + reason=ResourceUnresolved — at least one name absent
	condStatus := metav1.ConditionTrue
	reason := "Resolved"
	var message string
	if totalUnresolved > 0 {
		condStatus = metav1.ConditionFalse
		reason = reasonResourceUnresolved
		message = fmt.Sprintf("%d unresolved (models=%d, mcp=%d, a2a=%d, guardrails=%d, context_prompts=%d, context_plugins=%d, context_skills=%d, context_instructions=%d)",
			totalUnresolved,
			len(unresolved.Models),
			len(unresolved.MCPServers),
			len(unresolved.A2AAgents),
			len(unresolved.Guardrails),
			len(unresolvedContent.prompts),
			len(unresolvedContent.plugins),
			len(unresolvedContent.skills),
			len(unresolvedContent.instructions),
		)
		message = appendContentUnresolvedMsg(message, unresolvedContent)
	}
	// D-14: prefix stale marker so operators inspecting `kubectl
	// describe environment` see that the condition reflects cached data.
	if snap.Stale {
		if message == "" {
			message = "snapshot stale (LiteLLM unreachable)"
		} else {
			message = "snapshot stale (LiteLLM unreachable); " + message
		}
	}

	// Patch the unresolved fields on env.Status, then emit all three §6.6
	// conditions in memory and issue a SINGLE Status().Update so the
	// conditions slice + the UnresolvedRuntime/UnresolvedContextPlugins
	// fields land atomically.
	//
	// Three conditions are emitted in one Status().Update:
	//
	//   - ExecutionResourcesResolved: computed above from the
	//     Snapshotter set-difference (Resolved / ResourceUnresolved)
	//     PLUS the plugin content-present gate (nil last_successful_refresh
	//     forces False regardless of runtime resolution).
	//   - AccessGroupSynced: §7 reconcileAccessGroup helper produces
	//     the real True/False per Hub §6.6 (Synced / PartialBind /
	//     AccessGroupCreateFailed).
	//   - Available: §9 composite rollup. computeAvailable reads the
	//     two REQUIRED sub-conditions (AccessGroupSynced,
	//     ExecutionResourcesResolved) from the in-memory conditions
	//     slice and produces True/False/Unknown per the documented
	//     precedence. True iff both required sub-conditions are True;
	//     False iff any required sub-condition is False; Unknown if
	//     any required sub-condition is Unknown or missing.
	env.Status.UnresolvedRuntime = &unresolved
	env.Status.UnresolvedContextPrompts = unresolvedContent.prompts
	env.Status.UnresolvedContextPlugins = unresolvedContent.plugins
	env.Status.UnresolvedContextSkills = unresolvedContent.skills
	env.Status.UnresolvedContextInstructions = unresolvedContent.instructions
	apimeta.SetStatusCondition(&env.Status.Conditions, metav1.Condition{
		Type:               "ExecutionResourcesResolved",
		Status:             condStatus,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: env.Generation,
		LastTransitionTime: metav1.Now(),
	})
	// §7: real AccessGroupSynced reconciliation. The helper owns the
	// closed-set Type/Reason mapping per Hub §6.6 and returns the
	// metav1.Condition to publish.
	agCond := r.reconcileAccessGroup(ctx, &env, unresolved.Guardrails, groupMCP, groupAgents)
	// Surface snapshot-stale prefix so operators see when the binding
	// decision was made against cached LiteLLM data (Hub §6.4 / D-14).
	if snap.Stale && agCond.Status == metav1.ConditionTrue {
		agCond.Message = "snapshot stale (LiteLLM unreachable); " + agCond.Message
	}
	apimeta.SetStatusCondition(&env.Status.Conditions, agCond)
	// spec.budget → the "environment:<name>" LiteLLM tag. Published only
	// when the Environment declares a budget; BudgetSynced is NOT one of
	// the §6.6 required sub-conditions, so a failed tag write does not
	// make the Environment unavailable — existing keys and hydrate keep
	// working, and the next reconcile retries.
	if budgetCond, ok := environmentBudgetCondition(ctx, r.LiteLLM, &env); ok {
		apimeta.SetStatusCondition(&env.Status.Conditions, budgetCond)
	}
	// Echo the synced access group name (CRD-02 status field). Only set
	// when AccessGroupSynced is True so a stale Status doesn't lie.
	if agCond.Status == metav1.ConditionTrue {
		env.Status.LitellmAccessGroup = env.Name
	}
	// §9: composite Available rollup. Called AFTER the two writes above
	// (ExecutionResourcesResolved + the AccessGroupSynced reconciler) so
	// the helper reads the freshly-set sub-conditions. The previous J.6
	// placeholder Unknown is now superseded — apimeta.SetStatusCondition
	// replaces the in-memory entry regardless of prior status/reason
	// because the reason changes between calls.
	available := computeAvailable(env.Status.Conditions)
	available.ObservedGeneration = env.Generation
	available.LastTransitionTime = metav1.Now()
	apimeta.SetStatusCondition(&env.Status.Conditions, available)
	r.recordAvailableGauge(env.Name, available)
	env.Status.ObservedGeneration = env.Generation

	// Spec v4 §5.2 / D-15: DB-first, K8s best-effort. Write the
	// projection row BEFORE the K8s Status subresource so a transient
	// DB failure retries the whole reconcile and the row + status land
	// together. writeEnvironmentProjection builds the row (marshalling
	// the three §6.6 closed-set conditions Available, AccessGroupSynced,
	// ExecutionResourcesResolved into jsonb bytes) and calls
	// achdb.UpsertEnvironment under the nil-DB gate.
	if err := r.writeEnvironmentProjection(ctx, &env, available); err != nil {
		return ctrl.Result{}, err
	}
	desiredStatus := env.Status
	if err := retryStatusUpdate(ctx, r.Client, &env, func(fresh *achv1alpha1.Environment) {
		fresh.Status = desiredStatus
	}); err != nil {
		logger.Error(err, "status update failed")
	}

	// D-08: Hub §6.4 requeue cadence — keeps Environments converging
	// on snapshot drift even when no spec change triggers an event-
	// driven reconcile.
	//
	// Issue #30: when the snapshot is stale (LiteLLM unreachable at the
	// moment this reconcile observed it), shorten the requeue so the
	// Environment converges to its terminal state on a timescale matched
	// to the Snapshotter's adaptive-backoff retry (seconds), not the
	// 5min steady-state interval. Otherwise an operator restart would
	// leave Available=False for ~5min even after the Snapshotter has
	// already recovered.
	if snap.Stale {
		return ctrl.Result{RequeueAfter: staleRequeueAfter}, nil
	}
	if totalUnresolved > 0 {
		// Nothing re-enqueues this Environment when what it waits for lands:
		// content writes (plugin, skill, prompt, instruction, marketplace)
		// NOTIFY their own controllers, and a model, MCP server, agent or
		// guardrail added in LiteLLM shows only in a later snapshot. Without a
		// shorter requeue it would sit ExecutionResourcesResolved=False until
		// the 5-min steady-state tick, after the snapshot's own 5-min refresh.
		// A missing runtime name also asks for that refresh now, for the next
		// reconcile to read, while the Environment turned unresolved less
		// than demandRefreshWindow ago.
		resolved := apimeta.FindStatusCondition(env.Status.Conditions, "ExecutionResourcesResolved")
		if runtimeMissing > 0 && time.Since(resolved.LastTransitionTime.Time) < demandRefreshWindow {
			r.Snapshotter.RequestRefresh()
		}
		return ctrl.Result{RequeueAfter: unresolvedRequeueAfter}, nil
	}
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// runtimeUnresolved is spec.runtime.X \ snapshot.X for the explicit names of
// every axis (group tags are never unresolved). O(n) in spec size.
func runtimeUnresolved(rt achv1alpha1.RuntimeBlock, snap snapshot.LiteLLMSnapshot) achv1alpha1.UnresolvedRuntime {
	unresolved := achv1alpha1.UnresolvedRuntime{}
	for _, m := range rt.Models {
		if _, ok := snap.Models[m]; !ok {
			unresolved.Models = append(unresolved.Models, m)
		}
	}
	for _, mcp := range rt.MCPServers {
		if _, ok := snap.MCPServers[mcp]; !ok {
			unresolved.MCPServers = append(unresolved.MCPServers, mcp)
		}
	}
	for _, a := range rt.A2AAgents {
		if _, ok := snap.A2AAgents[a]; !ok {
			unresolved.A2AAgents = append(unresolved.A2AAgents, a)
		}
	}
	for _, g := range rt.Guardrails {
		if _, ok := snap.Guardrails[g]; !ok {
			unresolved.Guardrails = append(unresolved.Guardrails, g)
		}
	}
	return unresolved
}

// staleRequeueAfter is the requeue cadence when the LiteLLM snapshot
// is stale. Picked to converge within ~30s of the Snapshotter's
// adaptive-backoff recovery (issue #30) without hammering the apiserver.
const staleRequeueAfter = 15 * time.Second

// unresolvedRequeueAfter is the requeue cadence while a referenced runtime
// resource is missing from the LiteLLM snapshot or a context plugin, skill,
// prompt or instruction is not yet content-present. Neither enqueues the
// Environment when it lands, so this poll is how it converges to Available.
const unresolvedRequeueAfter = 30 * time.Second

// demandRefreshWindow is how long after an Environment turned unresolved a
// missing runtime name keeps asking the Snapshotter for a refresh ahead of
// its interval. A name that never appears in LiteLLM (a typo) then costs
// LiteLLM no more than the steady refresh.
const demandRefreshWindow = 10 * time.Minute

// contextRefsUnresolved returns the refs in refs that are not content-present:
// a ref must resolve by name AND have last_successful_refresh set (resolve
// returns that timestamp; nil for an unknown or never-fetched row). A
// malformed ref (e.g. "name@") is reported unresolved rather than silently
// degrading to a bare lookup.
func contextRefsUnresolved(
	ctx context.Context, ns, kind string, refs []string,
	resolve func(ctx context.Context, ns, name, mkt string) (*time.Time, error),
) ([]string, error) {
	var unresolved []string
	for _, ref := range refs {
		if !refparse.Valid(ref) {
			unresolved = append(unresolved, ref)
			continue
		}
		name, mkt, _ := refparse.Parse(ref)
		last, err := resolve(ctx, ns, name, mkt)
		if err != nil {
			return nil, fmt.Errorf("resolve context %s %q: %w", kind, ref, err)
		}
		if last == nil {
			unresolved = append(unresolved, ref)
		}
	}
	return unresolved, nil
}

// contextPluginsUnresolved returns the spec.context.plugins refs that are
// not yet content-present (handoff item 4 / Task B9): a listed plugin must
// resolve AND have its content synced (last_successful_refresh non-null),
// not merely exist by name — this prevents an ExecutionResourcesResolved
// false-green when a plugin is referenced but its artifact was never
// fetched. A bare ref resolves a Plugin CRD row; name@marketplace resolves
// the marketplace_plugins row.
//
// Guarded on r.DB != nil so nil-DB unit/envtest paths are unaffected;
// production reconciles always have DB wired.
func (r *EnvironmentReconciler) contextPluginsUnresolved(ctx context.Context, env *achv1alpha1.Environment) ([]string, error) {
	if r.DB == nil {
		return nil, nil
	}
	return contextRefsUnresolved(ctx, r.Namespace, "plugin", env.Spec.Context.Plugins,
		func(ctx context.Context, ns, name, mkt string) (*time.Time, error) {
			res, err := achdb.ResolvePluginByName(ctx, r.DB, ns, name, mkt)
			if err != nil || res == nil {
				return nil, err
			}
			return res.LastSuccessfulRefresh, nil
		})
}

// contextSkillsUnresolved returns the spec.context.skills refs that are not
// yet content-present: a listed skill must resolve to a Skill projection row
// AND have its content synced (last_successful_refresh non-null), not merely
// exist by name — same content-gating as contextPluginsUnresolved. Guarded on
// r.DB != nil so nil-DB unit/envtest paths are unaffected.
func (r *EnvironmentReconciler) contextSkillsUnresolved(ctx context.Context, env *achv1alpha1.Environment) ([]string, error) {
	if r.DB == nil {
		return nil, nil
	}
	return contextRefsUnresolved(ctx, r.Namespace, "skill", env.Spec.Context.Skills,
		func(ctx context.Context, ns, name, mkt string) (*time.Time, error) {
			res, err := achdb.ResolveSkillByName(ctx, r.DB, ns, name, mkt)
			if err != nil || res == nil {
				return nil, err
			}
			return res.LastSuccessfulRefresh, nil
		})
}

// contextInstructionsUnresolved returns the spec.context.instructions names
// whose Instruction has no successful refresh. The CRD pattern rejects "@",
// so no ref carries a marketplace.
func (r *EnvironmentReconciler) contextInstructionsUnresolved(ctx context.Context, env *achv1alpha1.Environment) ([]string, error) {
	if r.DB == nil {
		return nil, nil
	}
	return contextRefsUnresolved(ctx, r.Namespace, "instruction", env.Spec.Context.Instructions,
		func(ctx context.Context, ns, name, _ string) (*time.Time, error) {
			row, err := achdb.GetInstructionByName(ctx, r.DB, ns, name)
			if err != nil || row == nil {
				return nil, err
			}
			return row.LastSuccessfulRefresh, nil
		})
}

// contextPromptsUnresolved returns the spec.context.prompts names whose Prompt
// has no successful refresh. A Prompt has no marketplace, so a "name@mkt" ref
// is unresolved.
func (r *EnvironmentReconciler) contextPromptsUnresolved(ctx context.Context, env *achv1alpha1.Environment) ([]string, error) {
	if r.DB == nil {
		return nil, nil
	}
	return contextRefsUnresolved(ctx, r.Namespace, "prompt", env.Spec.Context.Prompts,
		func(ctx context.Context, ns, name, mkt string) (*time.Time, error) {
			if mkt != "" {
				return nil, nil
			}
			row, err := achdb.GetPromptByName(ctx, r.DB, ns, name)
			if err != nil || row == nil {
				return nil, err
			}
			return row.LastSuccessfulRefresh, nil
		})
}

// contentUnresolved holds the context refs that resolve by name but are not
// content-synced yet.
type contentUnresolved struct {
	prompts, plugins, skills, instructions []string
}

func (u contentUnresolved) total() int {
	return len(u.prompts) + len(u.plugins) + len(u.skills) + len(u.instructions)
}

// contextContentUnresolved bundles the plugin, skill, prompt and instruction
// content-present checks so Reconcile carries a single error branch.
func (r *EnvironmentReconciler) contextContentUnresolved(ctx context.Context, env *achv1alpha1.Environment) (contentUnresolved, error) {
	var u contentUnresolved
	var err error
	if u.prompts, err = r.contextPromptsUnresolved(ctx, env); err != nil {
		return u, err
	}
	if u.plugins, err = r.contextPluginsUnresolved(ctx, env); err != nil {
		return u, err
	}
	if u.skills, err = r.contextSkillsUnresolved(ctx, env); err != nil {
		return u, err
	}
	if u.instructions, err = r.contextInstructionsUnresolved(ctx, env); err != nil {
		return u, err
	}
	return u, nil
}

// appendContentUnresolvedMsg appends the per-kind "not content-present" suffix
// to the ExecutionResourcesResolved message for each non-empty bucket.
func appendContentUnresolvedMsg(message string, u contentUnresolved) string {
	for _, b := range []struct {
		kind string
		refs []string
	}{{"prompts", u.prompts}, {"plugins", u.plugins}, {"skills", u.skills}, {"instructions", u.instructions}} {
		if len(b.refs) > 0 {
			message += fmt.Sprintf("; %s not content-present: %v", b.kind, b.refs)
		}
	}
	return message
}

// writeEnvironmentProjection performs the spec v4 §5.2 dual-write to
// the environments projection table — wrapping the nil-DB gate, the
// condition marshalling, the row assembly, and the achdb.UpsertEnvironment
// call into one helper to keep Reconcile's cyclomatic complexity in check.
//
// The three §6.6 closed-set conditions (Available, AccessGroupSynced,
// ExecutionResourcesResolved) are JSON-marshalled into the row's jsonb
// columns so Content Service / Platform API can render kubectl-describe
// parity without round-tripping K8s.
//
// AccessGroupSynced and ExecutionResourcesResolved are read back from
// env.Status.Conditions via apimeta.FindStatusCondition: the steady-state
// caller has just set both via SetStatusCondition; the back-compat caller
// has just set AccessGroupSynced=Unknown/Initializing and leaves
// ExecutionResourcesResolved unset — FindStatusCondition returns nil →
// the corresponding column marshals to NULL via pgx's []byte/jsonb default.
//
// Per D-15 the DB write (achdb.UpsertEnvironment) is authoritative: a
// reconcileDeletion is the §6.5 finalizer drain — extracted from Reconcile
// to keep the main method's cyclomatic complexity within golangci-lint's
// gocyclo budget. Revokes the environment's ek_ keys in LiteLLM, deletes the
// access group, deletes the deny-all shell team, deletes the tag, drains ek_
// rows, deletes the projection row, then removes the finalizer.
func (r *EnvironmentReconciler) reconcileDeletion(ctx context.Context, env *achv1alpha1.Environment, logger logr.Logger) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(env, environmentFinalizer) {
		return ctrl.Result{}, nil
	}
	// Order is load-bearing — see revokeEnvironmentKeys / §8 of
	// references/litellm-permission-model.md. Keys first, then the group,
	// then the shell team.
	if err := r.revokeEnvironmentKeys(ctx, env, logger); err != nil {
		return ctrl.Result{}, fmt.Errorf("§6.5 step 1 revokeEnvironmentKeys: %w", err)
	}
	// DeleteAccessGroup is idempotent (absent name = success).
	groupName := litellm.AccessGroupName(env.Name)
	if err := r.LiteLLM.DeleteAccessGroup(ctx, groupName); err != nil {
		return ctrl.Result{}, fmt.Errorf("§6.5 step 2 DeleteAccessGroup(%s): %w", groupName, err)
	}
	if err := r.deleteShellTeam(ctx, env, logger); err != nil {
		return ctrl.Result{}, fmt.Errorf("§6.5 step 2b deleteShellTeam: %w", err)
	}
	// The "environment:<env>" tag the forwarder stamps dies here, with the
	// budget object under the same id. The deletion is unconditional: the
	// tag is reaped even when spec.budget was never set, because LiteLLM
	// auto-creates a budgetless tag row the first time the forwarder stamps
	// it. Every call is idempotent (absent = success). Step 3 is tidiness,
	// not a barrier — the runtime gate is step 2's DeleteAccessGroup,
	// already done. Both calls log and continue, matching the ek_ revoke
	// path: there is no budget object unless spec.budget was set, so making
	// the drain hinge on LiteLLM answering exactly 404 would strand the
	// Environment in Terminating for nothing.
	budgetTag := litellm.EnvironmentBudgetTag(env.Name)
	if err := r.LiteLLM.DeleteTagByName(ctx, budgetTag); err != nil {
		logger.Error(err, "§6.5 step 3 DeleteTagByName", "tag", budgetTag)
	}
	if err := r.LiteLLM.DeleteBudget(ctx, budgetTag); err != nil {
		logger.Error(err, "§6.5 step 3 DeleteBudget", "budget_id", budgetTag)
	}
	if err := r.drainEkRows(ctx, env); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.deleteEnvironmentProjection(ctx, env); err != nil {
		return ctrl.Result{}, err
	}
	controllerutil.RemoveFinalizer(env, environmentFinalizer)
	if err := r.Update(ctx, env); err != nil {
		return ctrl.Result{}, err
	}
	// G7: drop the ach_environment_available{name} series so a deleted
	// Environment does not leave a stale gauge behind.
	if r.Metrics != nil {
		r.Metrics.EnvironmentAvailable.DeleteLabelValues(env.Name)
	}
	logger.Info("§6.5 drain complete; finalizer removed", "env", env.Name)
	return ctrl.Result{}, nil
}

// transient error wraps with fmt.Errorf so controller-runtime requeues
// the whole reconcile (K8s status + projection row land together or not
// at all). Nil DB returns nil — the per-call-site `if r.DB != nil` gate
// is encapsulated here.
func (r *EnvironmentReconciler) writeEnvironmentProjection(
	ctx context.Context,
	env *achv1alpha1.Environment,
	available metav1.Condition,
) error {
	if r.DB == nil {
		return nil
	}
	availBytes, err := json.Marshal(available)
	if err != nil {
		return fmt.Errorf("marshal Available condition: %w", err)
	}
	var agSyncedBytes []byte
	if c := apimeta.FindStatusCondition(env.Status.Conditions, "AccessGroupSynced"); c != nil {
		b, mErr := json.Marshal(c)
		if mErr != nil {
			return fmt.Errorf("marshal AccessGroupSynced condition: %w", mErr)
		}
		agSyncedBytes = b
	}
	var execResolvedBytes []byte
	if c := apimeta.FindStatusCondition(env.Status.Conditions, "ExecutionResourcesResolved"); c != nil {
		b, mErr := json.Marshal(c)
		if mErr != nil {
			return fmt.Errorf("marshal ExecutionResourcesResolved condition: %w", mErr)
		}
		execResolvedBytes = b
	}
	specBytes, err := json.Marshal(env.Spec)
	if err != nil {
		return fmt.Errorf("marshal Environment spec: %w", err)
	}
	// Group-derived names join the explicit ones: the forwarder precheck and
	// hydrate read concrete names from this row, never the group tags.
	var expMCP, expAgents []string
	if e := env.Status.ExpandedRuntime; e != nil {
		expMCP, expAgents = e.MCPServers, e.A2AAgents
	}
	row := achdb.EnvironmentRow{
		Namespace:                           env.Namespace,
		Name:                                env.Name,
		AuthorizedTeams:                     env.Spec.AuthorizedTeams,
		ContextPrompts:                      env.Spec.Context.Prompts,
		ContextInstructions:                 env.Spec.Context.Instructions,
		ContextPlugins:                      env.Spec.Context.Plugins,
		ContextArtifacts:                    env.Spec.Context.Artifacts,
		ContextSkills:                       env.Spec.Context.Skills,
		RuntimeModels:                       projectedModels(env),
		RuntimeMCPServers:                   append(slices.Clone(env.Spec.Runtime.MCPServers), expMCP...),
		RuntimeA2AAgents:                    append(slices.Clone(env.Spec.Runtime.A2AAgents), expAgents...),
		RuntimeGuardrails:                   env.Spec.Runtime.Guardrails,
		AvailableCondition:                  availBytes,
		AccessGroupSyncedCondition:          agSyncedBytes,
		ExecutionResourcesResolvedCondition: execResolvedBytes,
		ResourceVersion:                     env.ResourceVersion,
		Notice:                              env.Spec.Notice,
		Description:                         env.Spec.Description,
		Spec:                                specBytes,
	}
	// Issue #34 + GitOps-wins (G2): project + NOTIFY atomically so any
	// consumer waking on ach_environments_changed SELECTs a snapshot that
	// already reflects the upsert. The operator UPSERT is un-gated and takes
	// over any UI-owned row (origin 'ui'→'cr'), so it never returns
	// ErrOriginConflict — a CR is always authoritative.
	payload := fmt.Sprintf("%s/%s", env.Namespace, env.Name)
	if err := achdb.WithTxNotify(ctx, r.DB, environmentsChannel, payload, func(tx pgx.Tx) error {
		return achdb.UpsertEnvironmentTx(ctx, tx, row)
	}); err != nil {
		return fmt.Errorf("db upsert environment projection: %w", err)
	}
	return nil
}

// deleteEnvironmentProjection wraps the nil-DB gate + the
// achdb.DeleteEnvironment call. Caller is the deletion path between
// drainEkRows and RemoveFinalizer. It must run before the finalizer goes:
// a row that outlives its CR keeps answering hydrate by name.
func (r *EnvironmentReconciler) deleteEnvironmentProjection(
	ctx context.Context,
	env *achv1alpha1.Environment,
) error {
	if r.DB == nil {
		return nil
	}
	if err := achdb.DeleteEnvironment(ctx, r.DB, env.Namespace, env.Name); err != nil {
		return fmt.Errorf("db delete environment projection: %w", err)
	}
	return nil
}

// reconcileAccessGroup is the §7 implementation step: ensure the LiteLLM
// access group <env.Name> exists with the correct desired-state bindings
// for env.Spec.Runtime.Models / .MCPServers / .A2AAgents and
// env.Spec.AuthorizedTeams. Returns the metav1.Condition that the caller
// should publish on env.Status.Conditions.
//
// Migration (issue #17): rewrites the legacy POST /access_group/new flow
// (which required non-empty model_names per LiteLLM 1.83.x's hidden
// validator, and bound teams via the magic team.models[] entry
// "access_group/<name>") onto the /v1/access_group endpoints. Resolution
// of MCP / A2A / Team names → LiteLLM IDs happens on demand each
// reconcile (no Snapshotter changes per issue #17 plan §1); the access
// group UUID is resolved by name each reconcile (no CRD status field
// per issue #17 plan §2).
//
// Closed-set conditions emitted (Hub §6.6, updated for issue #17):
//   - True/Synced                  — desired state matches observed
//   - False/UnresolvedReferences   — one or more env.Spec names had no
//     matching LiteLLM ID. Distinct from
//     ExecutionResourcesResolved=False because that condition is about
//     the Snapshotter (cached, may be stale); this one is about the
//     fresh-fetched resolver maps. Removals still land, additions wait
//     (see shrinkAccessGroup).
//   - False/AccessGroupCreateFailed — POST /v1/access_group failed
//   - False/AccessGroupUpdateFailed — PUT /v1/access_group/{id} failed
//   - False/ResolveFailed          — one of ListMCPServers /
//     ListA2AAgents / ListTeamsByAlias errored (LiteLLM unreachable
//     mid-reconcile)
//   - False/ShellTeamFailed        — the per-Environment deny-all shell team
//     (ach-env-<name>) could not be created or repaired. ek_ keys minted
//     against a missing shell would be fail-open on models, so the
//     Environment must not go Available.
//
// unresolvedGuardrails is passed in rather than recomputed or read from
// env.Status because it is resolved against the operator's snapshot in
// Reconcile, not against the live list calls this function makes. It is a
// PARAMETER so the barrier is visible at the call site: reading
// env.Status.UnresolvedRuntime here would work today only because Reconcile
// happens to populate it first, and a future reorder would silently disable
// the only gate that blocks ek_ minting on a typo'd guardrail.
func (r *EnvironmentReconciler) reconcileAccessGroup(
	ctx context.Context,
	env *achv1alpha1.Environment,
	unresolvedGuardrails []string,
	groupMCP, groupAgents []string,
) metav1.Condition {
	logger := log.FromContext(ctx).WithValues("environment", env.Name)

	// Step 1: resolve names → IDs (on-demand each reconcile per #17 §1).
	//
	// ListMCPServers / ListA2AAgents return litellm.ErrNotFound when the
	// LiteLLM list endpoint responds 200 with an empty array (REL-05
	// length-check). Per the client contract (internal/litellm/client.go),
	// callers MUST translate ErrNotFound → empty slice: a LiteLLM with zero
	// registered MCP servers / A2A agents is a valid empty closed-set, not a
	// resolve failure. Without this an Environment referencing no MCP/A2A
	// entries can never reach Available on a fresh LiteLLM. Mirrors the
	// Snapshotter's handling (internal/snapshot/snapshot.go).
	mcpEntries, mcpErr := r.LiteLLM.ListMCPServers(ctx)
	if errors.Is(mcpErr, litellm.ErrNotFound) {
		mcpEntries, mcpErr = nil, nil
	}
	if mcpErr != nil {
		return resolveFailed(env, "ListMCPServers", mcpErr)
	}
	agentEntries, agentErr := r.LiteLLM.ListA2AAgents(ctx)
	if errors.Is(agentErr, litellm.ErrNotFound) {
		agentEntries, agentErr = nil, nil
	}
	if agentErr != nil {
		return resolveFailed(env, "ListA2AAgents", agentErr)
	}

	mcpMap := make(map[string]string, len(mcpEntries))
	for _, e := range mcpEntries {
		if e.ServerName != "" {
			mcpMap[e.ServerName] = e.ServerID
		}
	}
	agentMap := make(map[string]string, len(agentEntries))
	for _, e := range agentEntries {
		if e.AgentName != "" {
			agentMap[e.AgentName] = e.AgentID
		}
	}

	mcpIDs, mcpUnresolved := mapResolve(env.Spec.Runtime.MCPServers, mcpMap)
	agentIDs, agentUnresolved := mapResolve(env.Spec.Runtime.A2AAgents, agentMap)
	// Group members come from the snapshot; one that vanished from the live
	// list since is dropped, never reported — a group matching nothing is
	// not an error, so a group member that no longer exists is not either.
	groupMCPIDs, _ := mapResolve(groupMCP, mcpMap)
	groupAgentIDs, _ := mapResolve(groupAgents, agentMap)
	mcpIDs = append(mcpIDs, groupMCPIDs...)
	agentIDs = append(agentIDs, groupAgentIDs...)
	// mapResolve returns nil for empty input; normalize to a non-nil []
	// so the PUT body serializes the dimension as `[]` (clear) rather
	// than `null` — AccessGroupUpdateRequest no longer uses omitempty on
	// the managed lists and only `[]` is a proven LiteLLM clear.
	mcpIDs = nonNilStrings(mcpIDs)
	agentIDs = nonNilStrings(agentIDs)

	// Teams resolve from ONE unfiltered GET /v2/team/list. Two reasons
	// this beats the former per-alias ListTeamsByAlias loop:
	//   - it is 1 paged round-trip instead of N;
	//   - it is the only way to see teams OUTSIDE authorizedTeams, which
	//     the mirror check below needs (a team that wrongly carries this
	//     group in its access_group_ids is invisible to an alias-filtered
	//     lookup).
	allTeams, terr := r.LiteLLM.ListAllTeams(ctx)
	if terr != nil {
		return resolveFailed(env, "ListAllTeams", terr)
	}
	// teamAccessGroups is the team-side mirror: teamID → access_group_ids.
	// LiteLLM enforces model/MCP/agent grants off THIS side, so drift
	// detection reads it (see computeAccessGroupDrift).
	teamAccessGroups := make(map[string][]string, len(allTeams))
	byAlias := make(map[string]string, len(allTeams))
	for _, t := range allTeams {
		if t.TeamID == "" {
			continue
		}
		teamAccessGroups[t.TeamID] = t.AccessGroupIDs
		// First-wins on duplicate aliases — preserves the prior
		// ListTeamsByAlias(...)[0] semantics.
		if t.TeamAlias != "" {
			if _, seen := byAlias[t.TeamAlias]; !seen {
				byAlias[t.TeamAlias] = t.TeamID
			}
		}
	}
	teamIDs := make([]string, 0, len(env.Spec.AuthorizedTeams))
	var teamUnresolved []string
	for _, alias := range env.Spec.AuthorizedTeams {
		id, ok := byAlias[alias]
		if !ok {
			teamUnresolved = append(teamUnresolved, alias)
			continue
		}
		teamIDs = append(teamIDs, id)
	}
	// Captured before the env shell is appended below: the member scan runs
	// over the human authorized teams only (the shell has no members).
	resolvedAuthorizedTeamIDs := slices.Clone(teamIDs)

	hasUnresolved := len(mcpUnresolved)+len(agentUnresolved)+len(teamUnresolved)+len(unresolvedGuardrails) > 0

	// The deny-all shell team is what caps this Environment's ek_ keys, and
	// it joins assigned_team_ids in the SAME write as the authorized teams:
	// that list is a whole-list PUT serving both the pk_ path (authorized
	// teams) and the ek_ path (the shell), so it is always rebuilt as the
	// union — a spec change to authorizedTeams must never drop the shell.
	//
	// byAlias[shellAlias] is resolved from allTeams above, which came from
	// ListAllTeams — paginated with a hard listAllTeamsPageCap. If the shell
	// ever falls outside the pages returned (pathological total_pages, or
	// enough teams to exceed the cap), byAlias misses it and ensureShellTeam
	// sees existingID=="" and CREATEs a brand-new shell team — a duplicate,
	// unbounded, every single reconcile.
	//
	// ensureShellTeam writes spec.runtime.guardrails onto the team, so it waits
	// for a clean resolution. Until then the shell is only looked up: an absent
	// one leaves "" in teamIDs, which shrinkAccessGroup never matches.
	shellAlias := litellm.ShellTeamAlias(env.Name)
	shellID := byAlias[shellAlias]
	if !hasUnresolved {
		var sErr error
		shellID, sErr = r.ensureShellTeam(ctx, env, shellID, logger)
		if sErr != nil {
			logger.Error(sErr, "shell team reconcile failed", "alias", shellAlias)
			return shellTeamFailed(env, sErr)
		}
	}
	if !slices.Contains(teamIDs, shellID) {
		teamIDs = append(teamIDs, shellID)
	}

	// Attach the shells of every entitled member so their pk_ inherits this
	// env's grants (the operator is the sole writer of assigned_team_ids). The
	// authorized-team ids resolved above are the input; user shells are added
	// only when they exist (lazy creation). A resolution error fails loud
	// rather than PUTting a union that would detach entitled users.
	userShellIDs, uErr := r.entitledUserShellIDs(ctx, resolvedAuthorizedTeamIDs, byAlias)
	if uErr != nil {
		return resolveFailed(env, "GetTeamInfo", uErr)
	}
	for _, id := range userShellIDs {
		if !slices.Contains(teamIDs, id) {
			teamIDs = append(teamIDs, id)
		}
	}

	// Step 2: discover whether the access group already exists, by its
	// canonical ach-env-<env> name only.
	desiredName := litellm.AccessGroupName(env.Name)
	existing, gerr := r.LiteLLM.GetAccessGroupByName(ctx, desiredName)
	if gerr != nil {
		return resolveFailed(env, "GetAccessGroupByName", gerr)
	}

	// Model group tags go to LiteLLM as-is: it expands them at request time,
	// so a newly tagged model is callable before the next snapshot refresh.
	desiredModels := unionSorted(env.Spec.Runtime.Models, env.Spec.Runtime.ModelGroups)

	if hasUnresolved {
		return r.shrinkAccessGroup(ctx, env, existing, desiredModels, mcpIDs, agentIDs, teamIDs, mcpMap, agentMap, metav1.Condition{
			Type:   "AccessGroupSynced",
			Status: metav1.ConditionFalse,
			Reason: "UnresolvedReferences",
			Message: fmt.Sprintf(
				"unresolved: mcpServers=%v a2aAgents=%v authorizedTeams=%v guardrails=%v",
				mcpUnresolved, agentUnresolved, teamUnresolved, unresolvedGuardrails,
			),
			ObservedGeneration: env.Generation,
			LastTransitionTime: metav1.Now(),
		}, logger)
	}

	// Step 3a: POST when absent.
	if existing == nil {
		created, cerr := r.LiteLLM.CreateAccessGroup(ctx, litellm.AccessGroupCreateRequest{
			AccessGroupName:    desiredName,
			AccessModelNames:   desiredModels,
			AccessMCPServerIDs: mcpIDs,
			AccessAgentIDs:     agentIDs,
			AssignedTeamIDs:    teamIDs,
		})
		if cerr != nil {
			logger.Error(cerr, "POST /v1/access_group failed")
			return metav1.Condition{
				Type:               "AccessGroupSynced",
				Status:             metav1.ConditionFalse,
				Reason:             "AccessGroupCreateFailed",
				Message:            fmt.Sprintf("LiteLLM CreateAccessGroup(%s) failed: %v", env.Name, cerr),
				ObservedGeneration: env.Generation,
				LastTransitionTime: metav1.Now(),
			}
		}
		logger.Info("created access group", "name", desiredName, "id", created.AccessGroupID)
		return accessGroupSyncedCondition(env, created)
	}

	// Step 3b: PUT when drifted.
	if computeAccessGroupDrift(existing, desiredModels, mcpIDs, agentIDs, teamIDs, teamAccessGroups) {
		return r.repairAccessGroup(ctx, env, existing, desiredModels, mcpIDs, agentIDs, teamIDs, teamAccessGroups, logger)
	}
	r.mirrorUnconverged.Delete(env.Namespace + "/" + env.Name)

	return accessGroupSyncedCondition(env, existing)
}

// shrinkAccessGroup is the only write for an Environment with unresolved
// references: what the spec took away is revoked at once and nothing is granted
// until all references resolve. Models and teams become existing ∩ desired. An
// MCP server or agent id leaves only when LiteLLM lists it and the spec does not
// want it: LiteLLM answers 200 with an empty or partial list while its registry
// loads, so an unlisted id proves nothing. The PUT crosses LEAVE deltas only, so
// the teams that stay keep their mirror. It returns unresolved unless the PUT
// fails; an absent group stays absent, and a mirror repair waits for the full
// write.
//
// Two ceilings wait for that full write, when every reference resolves: an id
// LiteLLM does not list lingers, and a team holding this group only in a stale
// mirror keeps it, because stripping it takes the two-PUT repair, whose first
// PUT adds.
func (r *EnvironmentReconciler) shrinkAccessGroup(
	ctx context.Context,
	env *achv1alpha1.Environment,
	existing *litellm.AccessGroupResponse,
	desiredModels, mcpIDs, agentIDs, teamIDs []string,
	mcpMap, agentMap map[string]string,
	unresolved metav1.Condition,
	logger logr.Logger,
) metav1.Condition {
	if existing == nil {
		return unresolved
	}
	req := litellm.AccessGroupUpdateRequest{
		AccessModelNames:   intersect(existing.AccessModelNames, desiredModels),
		AccessMCPServerIDs: withoutListedUnwanted(existing.AccessMCPServerIDs, mcpIDs, mcpMap),
		AccessAgentIDs:     withoutListedUnwanted(existing.AccessAgentIDs, agentIDs, agentMap),
		AssignedTeamIDs:    intersect(existing.AssignedTeamIDs, teamIDs),
	}
	if sameSet(existing.AccessModelNames, req.AccessModelNames) &&
		sameSet(existing.AccessMCPServerIDs, req.AccessMCPServerIDs) &&
		sameSet(existing.AccessAgentIDs, req.AccessAgentIDs) &&
		sameSet(existing.AssignedTeamIDs, req.AssignedTeamIDs) {
		return unresolved
	}
	if _, err := r.LiteLLM.UpdateAccessGroup(ctx, existing.AccessGroupID, req); err != nil {
		logger.Error(err, "PUT /v1/access_group/{id} (removals) failed", "id", existing.AccessGroupID)
		return metav1.Condition{
			Type:               "AccessGroupSynced",
			Status:             metav1.ConditionFalse,
			Reason:             "AccessGroupUpdateFailed",
			Message:            fmt.Sprintf("LiteLLM UpdateAccessGroup(%s, id=%s) removals failed: %v", env.Name, existing.AccessGroupID, err),
			ObservedGeneration: env.Generation,
			LastTransitionTime: metav1.Now(),
		}
	}
	logger.Info("removed access group bindings while references are unresolved", "name", env.Name, "id", existing.AccessGroupID)
	return unresolved
}

// repairAccessGroup runs the Step 3b PUT sequence once computeAccessGroupDrift
// has reported drift on the current pass — split out of reconcileAccessGroup
// purely to keep that function's cyclomatic complexity under the gocyclo gate;
// no behaviour change from inlining it there.
//
// When the drift is group-side only, this is a single ordinary PUT. When the
// team mirror also diverges, it runs the two-PUT delta repair (see
// mirrorRepairStep's doc) followed by a one-shot convergence verify that fails
// loudly rather than retrying forever.
func (r *EnvironmentReconciler) repairAccessGroup(
	ctx context.Context,
	env *achv1alpha1.Environment,
	existing *litellm.AccessGroupResponse,
	desiredModels, mcpIDs, agentIDs, teamIDs []string,
	teamAccessGroups map[string][]string,
	logger logr.Logger,
) metav1.Condition {
	key := env.Namespace + "/" + env.Name
	intermediate, mirrorNeeded := mirrorRepairStep(existing.AccessGroupID, teamIDs, teamAccessGroups)

	// Suppressed: a previous pass ran the full sequence at this same
	// generation and the mirror still did not converge. Do not burn
	// two more writes every resync — report loudly and stop.
	if mirrorNeeded {
		if g, seen := r.mirrorUnconverged.Load(key); seen && g == env.Generation {
			return mirrorUnconvergedCondition(env, existing.AccessGroupID,
				"suppressed after a previous non-converging repair at this generation")
		}

		// First PUT: move the drifted teams across the assignment
		// boundary so the FINAL PUT generates the ENTER/LEAVE delta
		// LiteLLM needs to rewrite their mirror. Healthy teams appear in
		// both PUTs, so they never leave and never blink.
		logger.Info("access group team mirror drifted; running delta repair",
			"name", env.Name, "id", existing.AccessGroupID,
			"intermediate", intermediate, "desired", teamIDs)
		if _, cerr := r.LiteLLM.UpdateAccessGroup(ctx, existing.AccessGroupID, litellm.AccessGroupUpdateRequest{
			AccessModelNames:   desiredModels,
			AccessMCPServerIDs: mcpIDs,
			AccessAgentIDs:     agentIDs,
			AssignedTeamIDs:    nonNilStrings(intermediate),
		}); cerr != nil {
			logger.Error(cerr, "PUT /v1/access_group/{id} (mirror repair step 1) failed", "id", existing.AccessGroupID)
			return metav1.Condition{
				Type:               "AccessGroupSynced",
				Status:             metav1.ConditionFalse,
				Reason:             "AccessGroupUpdateFailed",
				Message:            fmt.Sprintf("LiteLLM UpdateAccessGroup(%s, id=%s) mirror repair step 1 failed: %v", env.Name, existing.AccessGroupID, cerr),
				ObservedGeneration: env.Generation,
				LastTransitionTime: metav1.Now(),
			}
		}
	}

	// Final PUT: the desired state. When mirrorNeeded was false this
	// is the ordinary single-PUT drift correction, unchanged.
	// The final PUT is authoritative and always runs.
	updateReq := litellm.AccessGroupUpdateRequest{
		AccessModelNames:   desiredModels,
		AccessMCPServerIDs: mcpIDs,
		AccessAgentIDs:     agentIDs,
		AssignedTeamIDs:    teamIDs,
	}
	updated, uerr := r.LiteLLM.UpdateAccessGroup(ctx, existing.AccessGroupID, updateReq)
	if uerr != nil {
		logger.Error(uerr, "PUT /v1/access_group/{id} failed", "id", existing.AccessGroupID)
		return metav1.Condition{
			Type:               "AccessGroupSynced",
			Status:             metav1.ConditionFalse,
			Reason:             "AccessGroupUpdateFailed",
			Message:            fmt.Sprintf("LiteLLM UpdateAccessGroup(%s, id=%s) failed: %v", env.Name, existing.AccessGroupID, uerr),
			ObservedGeneration: env.Generation,
			LastTransitionTime: metav1.Now(),
		}
	}
	logger.Info("updated access group", "name", env.Name, "id", updated.AccessGroupID)

	if !mirrorNeeded {
		return accessGroupSyncedCondition(env, updated)
	}

	// Convergence guard: re-read the mirrors ONCE (only after a repair
	// actually ran) and verify. A still-drifted mirror means LiteLLM's
	// delta semantics no longer hold — fail loudly instead of looping.
	verifyTeams, verr := r.LiteLLM.ListAllTeams(ctx)
	if verr != nil {
		return resolveFailed(env, "ListAllTeams (mirror verify)", verr)
	}
	verifyMirror := make(map[string][]string, len(verifyTeams))
	for _, t := range verifyTeams {
		if t.TeamID != "" {
			verifyMirror[t.TeamID] = t.AccessGroupIDs
		}
	}
	if _, still := mirrorRepairStep(existing.AccessGroupID, teamIDs, verifyMirror); still {
		r.mirrorUnconverged.Store(key, env.Generation)
		logger.Error(nil, "access group team mirror did NOT converge after repair; suppressing further attempts",
			"name", env.Name, "id", existing.AccessGroupID, "desired", teamIDs)
		return mirrorUnconvergedCondition(env, existing.AccessGroupID,
			"team.access_group_ids still diverges after the two-PUT delta repair")
	}
	r.mirrorUnconverged.Delete(key)
	return accessGroupSyncedCondition(env, updated)
}

// resolveFailed packages a LiteLLM-unreachable failure during the
// reconcileAccessGroup resolver phase into the closed-set condition.
func resolveFailed(env *achv1alpha1.Environment, op string, err error) metav1.Condition {
	return metav1.Condition{
		Type:               "AccessGroupSynced",
		Status:             metav1.ConditionFalse,
		Reason:             "ResolveFailed",
		Message:            fmt.Sprintf("LiteLLM %s failed: %v", op, err),
		ObservedGeneration: env.Generation,
		LastTransitionTime: metav1.Now(),
	}
}

// mirrorUnconvergedCondition is the loud failure for a LiteLLM team
// mirror that survives the two-PUT delta repair. It exists so the
// operator never degrades into a silent write loop: the Environment goes
// Available=False with an actionable reason and the repair is suppressed
// until the spec changes.
func mirrorUnconvergedCondition(env *achv1alpha1.Environment, groupID, detail string) metav1.Condition {
	return metav1.Condition{
		Type:               "AccessGroupSynced",
		Status:             metav1.ConditionFalse,
		Reason:             "MirrorUnconverged",
		Message:            fmt.Sprintf("LiteLLM access group %s (id=%s): %s", env.Name, groupID, detail),
		ObservedGeneration: env.Generation,
		LastTransitionTime: metav1.Now(),
	}
}

// accessGroupSyncedCondition is the True/Synced terminal condition shared by the
// create and update branches.
func accessGroupSyncedCondition(env *achv1alpha1.Environment, ag *litellm.AccessGroupResponse) metav1.Condition {
	return metav1.Condition{
		Type:               "AccessGroupSynced",
		Status:             metav1.ConditionTrue,
		Reason:             "Synced",
		Message:            fmt.Sprintf("access group %q (id=%s) bound to %d team(s), %d model(s), %d mcp, %d agent", ag.AccessGroupName, ag.AccessGroupID, len(ag.AssignedTeamIDs), len(ag.AccessModelNames), len(ag.AccessMCPServerIDs), len(ag.AccessAgentIDs)),
		ObservedGeneration: env.Generation,
		LastTransitionTime: metav1.Now(),
	}
}

// nonNilStrings normalizes a nil slice to an empty (non-nil) slice so it
// marshals to JSON `[]` (clear) rather than `null`. Required because
// AccessGroupUpdateRequest no longer uses omitempty on the managed lists
// and only `[]` (not `null`) is a proven LiteLLM clear (PUT partial-update:
// absent=keep, `[]`=clear).
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// intersect returns the elements of a that are also in b, never nil: the PUT
// body needs `[]` to clear a list.
func intersect(a, b []string) []string {
	out := make([]string, 0, len(a))
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// withoutListedUnwanted returns existing minus the ids that live (name → id)
// lists and desired does not want, never nil: the PUT body needs `[]` to clear
// a list.
func withoutListedUnwanted(existing, desired []string, live map[string]string) []string {
	listed := slices.Collect(maps.Values(live))
	out := make([]string, 0, len(existing))
	for _, id := range existing {
		if !slices.Contains(listed, id) || slices.Contains(desired, id) {
			out = append(out, id)
		}
	}
	return out
}

// mapResolve splits `names` into (resolvedIDs, unresolvedNames) by
// looking each up in `m`. Empty names are skipped (defensive: should
// not appear since the CRD validators reject empty list members).
func mapResolve(names []string, m map[string]string) (ids []string, unresolved []string) {
	for _, n := range names {
		if n == "" {
			continue
		}
		if id, ok := m[n]; ok {
			ids = append(ids, id)
		} else {
			unresolved = append(unresolved, n)
		}
	}
	return ids, unresolved
}

// mirrorRepairStep computes the intermediate assigned_team_ids for the
// two-PUT mirror repair, or reports that no repair is needed.
//
// LiteLLM's mirror is DELTA-DRIVEN (measured 2026-07-21): it writes
// team.access_group_ids only for teams that ENTER or LEAVE
// assigned_team_ids. Re-PUTting the same list produces no delta and no
// write, so a drifted mirror can only be repaired by moving the affected
// team across the boundary:
//
//	missing = { t ∈ teams : groupID ∉ mirror[t] }  → needs an ENTER delta
//	stale   = { x ∉ teams : groupID ∈ mirror[x] }  → needs a LEAVE delta,
//	                                                 so x must be IN first
//
// The intermediate list is (teams \ missing) ∪ stale, NOT the empty list.
// Clearing everything would also evict co-authorized HEALTHY teams and
// blank their mirror for the instant between the two PUTs — a real outage
// for the innocent team (measured on env "platform" = [run, dream] with
// only run drifted). Excluding just the drifted teams produces the same
// deltas with zero blast radius.
func mirrorRepairStep(groupID string, teams []string, teamAccessGroups map[string][]string) ([]string, bool) {
	desired := make(map[string]struct{}, len(teams))
	for _, id := range teams {
		desired[id] = struct{}{}
	}
	intermediate := make([]string, 0, len(teams))
	needed := false
	for _, id := range teams {
		// A teamID absent from teamAccessGroups counts as missing.
		if slices.Contains(teamAccessGroups[id], groupID) {
			intermediate = append(intermediate, id)
			continue
		}
		needed = true // drop it from the intermediate ⇒ ENTER delta on the final PUT
	}
	for teamID, groups := range teamAccessGroups {
		if _, want := desired[teamID]; want {
			continue
		}
		if slices.Contains(groups, groupID) {
			intermediate = append(intermediate, teamID) // ⇒ LEAVE delta on the final PUT
			needed = true
		}
	}
	return intermediate, needed
}

// computeAccessGroupDrift reports whether the existing access group
// diverges from desired state on ANY axis — the four group-side lists or
// the team-side mirror.
//
// LiteLLM stores the team↔group relation TWICE:
//
//	access_group.assigned_team_ids   ← returned by GET /v1/access_group
//	team.access_group_ids            ← returned by GET /v2/team/list
//
// and grants models/MCP servers/agents off the SECOND one. Comparing only
// the first is blind to the failure that actually bites: a team listed in
// assigned_team_ids whose own access_group_ids is empty gets zero tools
// while ACH reports Synced and never writes (observed in prod 2026-07-21
// — 5 environments, ~1380 consecutive GETs, zero PUTs, team "run" with an
// empty mirror).
//
// teamAccessGroups is teamID → access_group_ids for EVERY team LiteLLM
// knows (built from the same unfiltered ListAllTeams that resolved the
// aliases), which is what makes the stale-mirror direction observable at
// all — an alias-filtered lookup can never see a team outside the spec.
func computeAccessGroupDrift(
	existing *litellm.AccessGroupResponse,
	models, mcps, agents, teams []string,
	teamAccessGroups map[string][]string,
) bool {
	if !sameSet(existing.AccessModelNames, models) ||
		!sameSet(existing.AccessMCPServerIDs, mcps) ||
		!sameSet(existing.AccessAgentIDs, agents) ||
		!sameSet(existing.AssignedTeamIDs, teams) {
		return true
	}
	_, mirrorDrift := mirrorRepairStep(existing.AccessGroupID, teams, teamAccessGroups)
	return mirrorDrift
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]struct{}, len(a))
	for _, x := range a {
		m[x] = struct{}{}
	}
	for _, x := range b {
		if _, ok := m[x]; !ok {
			return false
		}
	}
	return true
}

// requiredAvailableSubConditions is the closed set of condition types whose
// status drives the Environment.Available rollup. Per TODO §9 and TODO §16
// the contract is: Available=True IFF every required sub-condition is True.
// ContentReady is intentionally OMITTED — Hub §6.6 lists it in the closed
// set but no reconciler writes it in Phase 2; including it would pin the
// rollup at Unknown indefinitely. When a future plan wires ContentReady,
// add it to this slice in one line.
var requiredAvailableSubConditions = []string{
	"AccessGroupSynced",
	"ExecutionResourcesResolved",
}

// computeAvailable is the pure §9 rollup. Given the current conditions
// slice, return the Available condition the reconciler should write back.
// The helper is independent of env.Generation (the caller stamps that)
// and of LastTransitionTime (apimeta.SetStatusCondition preserves it
// when the (Type, Status, Reason) tuple is unchanged).
//
// Precedence:
//
//  1. Any REQUIRED sub-condition False → Available=False reason=SubConditionsNotReady
//  2. Else any REQUIRED sub-condition Unknown or absent → Available=Unknown reason=PendingSubConditions
//  3. All REQUIRED sub-conditions True → Available=True reason=AllSubConditionsTrue
//
// The pre-existing "Available" entry in conds (if any) is ignored — the
// helper recomputes from scratch every call, so a stale prior write does
// not influence the new outcome.
func computeAvailable(conds []metav1.Condition) metav1.Condition {
	// Build a quick lookup so we walk conds once.
	byType := make(map[string]metav1.ConditionStatus, len(conds))
	for _, c := range conds {
		byType[c.Type] = c.Status
	}

	var falseTypes, unknownOrMissing []string
	for _, t := range requiredAvailableSubConditions {
		switch byType[t] {
		case metav1.ConditionTrue:
			// happy path — accumulates implicitly
		case metav1.ConditionFalse:
			falseTypes = append(falseTypes, t)
		default:
			// metav1.ConditionUnknown OR map zero-value (missing entirely).
			unknownOrMissing = append(unknownOrMissing, t)
		}
	}

	switch {
	case len(falseTypes) > 0:
		return metav1.Condition{
			Type:    "Available",
			Status:  metav1.ConditionFalse,
			Reason:  ReasonSubConditionsNotReady,
			Message: fmt.Sprintf("sub-conditions False: %v", falseTypes),
		}
	case len(unknownOrMissing) > 0:
		return metav1.Condition{
			Type:    "Available",
			Status:  metav1.ConditionUnknown,
			Reason:  ReasonPendingSubConditions,
			Message: fmt.Sprintf("sub-conditions Unknown or not yet written: %v", unknownOrMissing),
		}
	default:
		return metav1.Condition{
			Type:    "Available",
			Status:  metav1.ConditionTrue,
			Reason:  ReasonAllSubConditionsTrue,
			Message: fmt.Sprintf("all required sub-conditions True: %v", requiredAvailableSubConditions),
		}
	}
}

// drainEkRows implements §6.5 step 4 with the W3-concrete revision:
// bounded loop (cap 10), 100ms inter-iteration sleep, transient-DB-error
// awareness via pgconn error class inspection, cap-exhausted slog.Warn
// continuation. The loop body executes two SQL statements per iteration
// (db.DrainEnvironmentKeysSQL / db.CountUndrainedEnvironmentKeysSQL):
//
//  1. UPDATE environment_keys SET status='revoked', revoked_at=now()
//     WHERE environment=$1 AND status<>'revoked'
//     — idempotent revocation of every non-revoked ek_ bound to this
//     Environment (D-23, AC-12): active, suspended, expired and
//     access-invalid rows alike, not just 'active' ones.
//  2. SELECT count(*) FROM environment_keys
//     WHERE environment=$1 AND status<>'revoked'
//     — fresh check so a concurrent INSERT after the UPDATE is detected.
//
// Phase 1 invariant: drainEkRows is called with r.DB possibly nil
// (envtest / unit tests without a real Postgres). Nil DB → log + return
// nil (the drain trivially has nothing to revoke; finalizer removal
// proceeds). Plan 06 injects the real pool from cmd/operator/main.go.
//
// Transient-classification rule (W3): pgconn.PgError with Code class
// "08" (connection exception) or "57" (operator intervention) → return
// the raw error so controller-runtime treats it as transient and applies
// exponential backoff. Any other error returns wrapped via fmt.Errorf
// for visibility in logs; controller-runtime still requeues.
//
// Cap-exhausted path (W3): if 10 iterations elapse with active rows
// remaining, log slog.Warn("ek_ drain cap exhausted", ...) and return
// nil so the caller can RemoveFinalizer. This is UNREACHABLE in
// Phase 1 (zero rows exist); the contract documents Phase 3+ behavior
// where a sustained INSERT stream could keep the loop alive.
func (r *EnvironmentReconciler) drainEkRows(ctx context.Context, env *achv1alpha1.Environment) error {
	if r.DB == nil {
		slog.Info("ek_ drain skipped: DB pool not wired", "env", env.Name)
		return nil
	}

	var lastCount int64
	for i := 0; i < ekDrainMaxIterations; i++ {
		// Step (a): revoke any non-revoked rows.
		if _, err := r.DB.Exec(ctx, achdb.DrainEnvironmentKeysSQL, env.Name); err != nil {
			return classifyDrainErr("ek_ drain UPDATE", err)
		}

		// Step (b): fresh count of any rows that may have committed
		// between the UPDATE and now.
		row := r.DB.QueryRow(ctx, achdb.CountUndrainedEnvironmentKeysSQL, env.Name)
		var n int64
		if err := row.Scan(&n); err != nil {
			return classifyDrainErr("ek_ drain SELECT", err)
		}
		lastCount = n
		if n == 0 {
			// Drain converged; finalizer removal can proceed.
			return nil
		}

		// Active rows remain — sleep and try again.
		time.Sleep(ekDrainSleep)
	}

	// Cap exhausted. Unreachable in Phase 1; Phase 3+ contract is "log
	// loud and proceed" so the Environment doesn't hang in Terminating
	// indefinitely on a pathological INSERT stream.
	slog.Warn("ek_ drain cap exhausted",
		"env", env.Name,
		"remaining", lastCount,
		"iterations", ekDrainMaxIterations,
	)
	return nil
}

// classifyDrainErr maps a Postgres error into either:
//   - the raw error (transient — controller-runtime exponential backoff),
//   - a wrapped error including context (visible in logs; still requeued).
//
// Per W3 the transient classes are "08" (connection exception) and "57"
// (operator intervention — admin shutdown, immediate shutdown, etc.).
// All other class codes are treated as "wrap + return" so they surface
// in operator logs but still trigger requeue; nothing here is treated
// as a fatal swallow.
func classifyDrainErr(label string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// SQLSTATE class is the first two characters of pgErr.Code.
		if len(pgErr.Code) >= 2 {
			class := pgErr.Code[:2]
			if class == "08" || class == "57" {
				// Transient: return raw err so the requeue path is
				// the default exponential-backoff rate limiter.
				return err
			}
		}
	}
	// Wrap so the operator log carries the label and the underlying
	// error string; controller-runtime still requeues.
	return fmt.Errorf("%s: %w", label, err)
}

// SetupWithManager registers the reconciler with controller-runtime.
// Single watch on Environment — Phase 2 will add Secret + LiteLLM
// fast-path watches when they exist.
func (r *EnvironmentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return setupWithResync(mgr, r, &achv1alpha1.Environment{}, "ach-environment", r.ResyncSource)
}
