// SPDX-License-Identifier: Apache-2.0

// `ach operator` is the ACH Hub Operator entrypoint (D-03). It wires every
// Phase 1 piece — env-var validation (D-08, D-09), PVC layout bootstrap
// (D-13), Postgres connection pool, LiteLLM client built from
// LiteLLMConnection (D-11), all reconcilers, namespace-scoped informer
// cache (MULTI-01), health probes — and blocks on manager.Start until
// SIGINT/SIGTERM. Body lifted from ach-old/cmd/operator/main.go and
// adapted to a cobra RunE for the single-binary layout.

package cmd

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	crmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	achv1alpha1 "github.com/ackstorm/ach/api/ach/v1alpha1"
	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/cachefs"
	"github.com/ackstorm/ach/internal/config"
	"github.com/ackstorm/ach/internal/connection"
	achcontroller "github.com/ackstorm/ach/internal/controller/ach"
	"github.com/ackstorm/ach/internal/credhash/pepperenv"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/jwt"
	"github.com/ackstorm/ach/internal/jwtkeys"
	"github.com/ackstorm/ach/internal/litellm"
	achmetrics "github.com/ackstorm/ach/internal/metrics"
	"github.com/ackstorm/ach/internal/operator/litellmconnboot"
	"github.com/ackstorm/ach/internal/operator/refreshsignal"
	"github.com/ackstorm/ach/internal/operator/resync"
	"github.com/ackstorm/ach/internal/orphan"
	"github.com/ackstorm/ach/internal/snapshot"
	// +kubebuilder:scaffold:imports
)

// resyncSourceChanCap bounds each per-Kind source.Channel so a slow
// reconciler doesn't backpressure the resync sweep into ctx-cancel.
// 64 covers a typical envtest spec; oversize sweeps (>64 CRs of one
// Kind) push out the resync horizon by one tick — acceptable safety
// net behavior.
const resyncSourceChanCap = 64

var (
	operatorScheme   = runtime.NewScheme()
	operatorSetupLog = ctrl.Log.WithName("setup")

	// Operator-subcommand flags. Registered on stdlib `flag.CommandLine`
	// (kubebuilder boilerplate) and bridged into cobra's pflag set in
	// init() so `ach operator --metrics-bind-address=:8080` actually
	// reaches the operator. Without the bridge, cobra rejects unknown
	// flags before RunE runs.
	operatorFlags struct {
		metricsAddr          string
		probeAddr            string
		enableLeaderElection bool
		secureMetrics        bool
		metricsCertPath      string
		metricsCertName      string
		metricsCertKey       string
		enableHTTP2          bool

		// LiteLLMConnection/default bootstrap coordinates (issue #34). The
		// chart's litellmConnection block feeds these; the operator
		// get-or-creates the canonical CR on boot (see litellmconnboot). Only
		// the Secret REFERENCE is passed here — never the master-key value.
		litellmEndpoint      string
		litellmKeySecretName string
		litellmKeySecretKey  string
	}
	operatorZapOpts = zap.Options{Development: true}
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(operatorScheme))
	utilruntime.Must(achv1alpha1.AddToScheme(operatorScheme))
	// +kubebuilder:scaffold:scheme

	flag.StringVar(&operatorFlags.metricsAddr, "metrics-bind-address",
		config.EnvOr("METRICS_BIND_ADDRESS", "0"),
		"The address the metrics endpoint binds to. "+
			"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&operatorFlags.probeAddr, "health-probe-bind-address",
		config.EnvOr("PROBE_BIND_ADDRESS", ":8081"),
		"The address the probe endpoint binds to.")
	flag.BoolVar(&operatorFlags.enableLeaderElection, "leader-elect",
		config.EnvBool("LEADER_ELECT", false),
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&operatorFlags.secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&operatorFlags.metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&operatorFlags.metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&operatorFlags.metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.StringVar(&operatorFlags.litellmEndpoint, "litellm-endpoint",
		config.EnvOr("ACH_LITELLM_CONNECTION_ENDPOINT", ""),
		"Base URL of the LiteLLM instance. When non-empty, the operator "+
			"bootstraps LiteLLMConnection/default with it (issue #34). Empty disables bootstrap.")
	flag.StringVar(&operatorFlags.litellmKeySecretName, "litellm-master-key-secret-name",
		config.EnvOr("ACH_LITELLM_CONNECTION_SECRET_NAME", ""),
		"Name of the same-namespace Secret holding the LiteLLM master key (referenced by the bootstrapped CR; the value is never read here).")
	flag.StringVar(&operatorFlags.litellmKeySecretKey, "litellm-master-key-secret-key",
		config.EnvOr("ACH_LITELLM_CONNECTION_SECRET_KEY", ""),
		"Data key inside the master-key Secret referenced by the bootstrapped LiteLLMConnection.")
	flag.BoolVar(&operatorFlags.enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics server")
	operatorZapOpts.BindFlags(flag.CommandLine)

	operatorCmd.Flags().AddGoFlagSet(flag.CommandLine)
	rootCmd.AddCommand(operatorCmd)
}

var operatorCmd = &cobra.Command{
	Use:   "operator",
	Short: "Run the ACH Kubernetes operator (controller-runtime manager)",
	Long: `Boot the controller-runtime manager that reconciles every ACH CRD
(Environment, Plugin, PluginMarketplace, Skill, SkillMarketplace, Artifact,
Prompt, Instruction, BackendIdentityPolicy, BackendQuota, LiteLLMConnection) within the namespace named by
ACH_NAMESPACE. Health probes at :8081; metrics at the configured address.`,
	RunE: runOperator,
}

// nolint:gocyclo
func runOperator(_ *cobra.Command, _ []string) error {
	metricsAddr := operatorFlags.metricsAddr
	probeAddr := operatorFlags.probeAddr
	enableLeaderElection := operatorFlags.enableLeaderElection
	secureMetrics := operatorFlags.secureMetrics
	metricsCertPath := operatorFlags.metricsCertPath
	metricsCertName := operatorFlags.metricsCertName
	metricsCertKey := operatorFlags.metricsCertKey
	enableHTTP2 := operatorFlags.enableHTTP2
	var tlsOpts []func(*tls.Config)

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&operatorZapOpts)))

	// ─── Multi-tenancy: namespace-scoped informer cache (MULTI-01) ───
	watchNS := config.EnvOr("ACH_NAMESPACE", "ach-system")

	// ─── D-09: credential-hash pepper fail-fast ───
	pepper, err := pepperenv.Load()
	if err != nil {
		return fmt.Errorf("credential-hash pepper invalid (D-09 / Hub §16.1): %w", err)
	}
	_ = pepper

	// ─── D-08: ACH_DB_URL fail-fast ───
	dbURL, err := config.MustEnvNonEmpty("ACH_DB_URL")
	if err != nil {
		return fmt.Errorf("ACH_DB_URL is required (D-08): %w", err)
	}

	// ─── OP-09 forward-compat: ACH_PLUGIN_MAX_SIZE_MIB ───
	pluginMaxSizeMiB, err := config.MustEnvIntPositive("ACH_PLUGIN_MAX_SIZE_MIB", 50)
	if err != nil {
		return fmt.Errorf("ACH_PLUGIN_MAX_SIZE_MIB must be a positive integer (OP-09 / Hub §11): %w", err)
	}
	operatorSetupLog.Info("plugin size limit configured", "ACH_PLUGIN_MAX_SIZE_MIB", pluginMaxSizeMiB)

	// ─── ACH_SKILL_MAX_SIZE_MIB (agent-skill content kind) ───
	skillMaxSizeMiB, err := config.MustEnvIntPositive("ACH_SKILL_MAX_SIZE_MIB", 50)
	if err != nil {
		return fmt.Errorf("ACH_SKILL_MAX_SIZE_MIB must be a positive integer: %w", err)
	}
	operatorSetupLog.Info("skill size limit configured", "ACH_SKILL_MAX_SIZE_MIB", skillMaxSizeMiB)

	// ─── Phase 2: ACH_ORPHAN_CLEANUP_INTERVAL (OP-15 / D-15) ───
	orphanInterval, err := config.MustEnvDurationAtLeast("ACH_ORPHAN_CLEANUP_INTERVAL", time.Hour, 5*time.Minute)
	if err != nil {
		return fmt.Errorf("ACH_ORPHAN_CLEANUP_INTERVAL invalid (OP-15 / D-15): %w", err)
	}
	operatorSetupLog.Info("orphan-cleanup interval configured", "interval", orphanInterval)

	// ─── orphan-cleanup defense-in-depth guardrails (B1/B2/B3) ───
	// DryRun = reversible image-level neutralize; MaxRevoke = per-tick
	// circuit-breaker cap (a double-digit batch is itself the alarm).
	// MustEnvBool (not EnvBool): a malformed value must fail startup, never
	// silently fall back to false and re-enable real revocation — this is the
	// emergency neutralize for a destructive loop.
	orphanDryRun, err := config.MustEnvBool("ACH_ORPHAN_CLEANUP_DRY_RUN", false)
	if err != nil {
		return fmt.Errorf("ACH_ORPHAN_CLEANUP_DRY_RUN invalid (B3 dry-run safety toggle): %w", err)
	}
	orphanMaxRevoke, err := config.MustEnvIntPositive("ACH_ORPHAN_CLEANUP_MAX_REVOKE", orphan.DefaultMaxRevoke)
	if err != nil {
		return fmt.Errorf("ACH_ORPHAN_CLEANUP_MAX_REVOKE must be a positive integer (B2 circuit-breaker): %w", err)
	}
	operatorSetupLog.Info("orphan-cleanup guardrails configured",
		"dry_run", orphanDryRun, "max_revoke", orphanMaxRevoke)

	// ─── Postgres connection pool ───
	dbCtx, dbCancel := context.WithCancel(context.Background())
	defer dbCancel()
	dbPool, err := db.Open(dbCtx, dbURL)
	if err != nil {
		return fmt.Errorf("unable to open Postgres pool: %w", err)
	}
	defer dbPool.Close()
	operatorSetupLog.Info("Postgres pool opened", "maxConns", 10)

	// ─── D-13: PVC layout bootstrap ───
	cacheRoot := config.EnvOr("ACH_CACHE_ROOT", "/var/cache/ach")
	if err := cachefs.EnsureLayout(cacheRoot); err != nil {
		return fmt.Errorf("cache layout init failed (D-13 / OP-10) cacheRoot=%s: %w", cacheRoot, err)
	}
	operatorSetupLog.Info("PVC cache layout ready", "cacheRoot", cacheRoot)

	// ─── OP-11: empty-PVC recovery ───
	cacheWasEmpty, err := cachefs.IsEmpty(cacheRoot)
	if err != nil {
		return fmt.Errorf("cachefs.IsEmpty failed (OP-11) cacheRoot=%s: %w", cacheRoot, err)
	}
	if cacheWasEmpty {
		if err := db.ResetExternalRefRefreshOnEmptyCache(context.Background(), dbPool); err != nil {
			return fmt.Errorf("ResetExternalRefRefreshOnEmptyCache failed (OP-11): %w", err)
		}
		if err := db.ResetMarketplacePluginsRefreshOnEmptyCache(context.Background(), dbPool); err != nil {
			return fmt.Errorf("ResetMarketplacePluginsRefreshOnEmptyCache failed (OP-11): %w", err)
		}
		if err := db.ResetSkillMarketplaceSkillsRefreshOnEmptyCache(context.Background(), dbPool); err != nil {
			return fmt.Errorf("ResetSkillMarketplaceSkillsRefreshOnEmptyCache failed (OP-11): %w", err)
		}
		operatorSetupLog.Info("PVC was empty on startup — external_refs + marketplace_plugins + skill_marketplace_skills last_successful_refresh reset (OP-11)")
	}

	// ─── Phase 2: LiteLLMConnection-backed client ───
	connCache := connection.NewCache()
	realLiteLLM := connection.NewClient(connCache)

	// ─── Phase 2: audit logger (D-17) ───
	auditLog := audit.NewLogger(os.Stdout)

	disableHTTP2 := func(c *tls.Config) {
		operatorSetupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	var metricsCertWatcher *certwatcher.CertWatcher

	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// ─── Phase 5 D-10 / OBS-05: register the shared
	//     ach_litellm_unreachable_total counter on controller-runtime's
	//     global metrics Registry (typed as a RegistererGatherer, which
	//     satisfies the prometheus.Registerer parameter of the single
	//     MustRegisterLitellmUnreachable in internal/metrics/shared.go).
	//     The Operator keeps controller-runtime's metricsserver
	//     (:8443 HTTPS by default) — adding the ACH-namespaced shared
	//     counter to crmetrics.Registry means /metrics on that server
	//     surfaces the §18.5 cross-component metric with
	//     caller="operator" dimension pre-declared.
	//
	//     Inc instrumentation is REGISTERED-BUT-UNUSED at end of Phase 5
	//     (see Plan 05-06 spec_divergence): existing
	//     internal/controller/ach/ reconcilers consume litellm.Client
	//     for §10.3 force-refresh and the error branches log + retry
	//     via the controller-runtime workqueue but do NOT emit a
	//     litellm_unreachable counter. Retrofitting Inc hooks across
	//     every reconciler error branch is a structural Phase 2/3
	//     change and out of scope for Phase 5. The pre-declared
	//     caller dimension means a future phase can add Inc hooks
	//     without re-registering the metric.
	operatorLitellmUnreachable := achmetrics.MustRegisterLitellmUnreachable(crmetrics.Registry)
	operatorLitellmUnreachable.WithLabelValues("operator").Add(0) // expose family at 0 (§18.5)
	operatorSetupLog.Info("operator: registered ACH-namespaced collectors on controller-runtime metrics registry",
		"metric_count", 1, "metric", "ach_litellm_unreachable_total")

	if len(metricsCertPath) > 0 {
		operatorSetupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		var err error
		metricsCertWatcher, err = certwatcher.New(
			filepath.Join(metricsCertPath, metricsCertName),
			filepath.Join(metricsCertPath, metricsCertKey),
		)
		if err != nil {
			return fmt.Errorf("failed to initialize metrics certificate watcher: %w", err)
		}

		metricsServerOptions.TLSOpts = append(metricsServerOptions.TLSOpts, func(config *tls.Config) {
			config.GetCertificate = metricsCertWatcher.GetCertificate
		})
	}

	// The reaper owns only keys stamped with this release's ACH_BASE_URL.
	orphanIssuer, err := config.MustEnvNonEmpty("ACH_BASE_URL")
	if err != nil {
		return fmt.Errorf("ACH_BASE_URL required (orphan-cleanup key ownership): %w", err)
	}
	snapshotter := snapshot.NewSnapshotter(realLiteLLM, ctrl.Log.WithName("litellm-snapshot")).
		EnableCatalog(dbPool, watchNS, "default")
	// G7: register the ACH-domain operator collectors (ach_environment_available
	// + ach_operator_external_ref_refresh_total) on controller-runtime's metrics
	// Registry so the operator /metrics surfaces them.
	organizationBudget, err := organizationBudgetFromEnv()
	if err != nil {
		return err
	}
	deps := operatorDeps{
		orgBudget:        organizationBudget,
		namespace:        watchNS,
		pool:             dbPool,
		connCache:        connCache,
		liteLLM:          realLiteLLM,
		snapshotter:      snapshotter,
		metrics:          achmetrics.NewOperatorCollectors(crmetrics.Registry),
		cacheRoot:        cacheRoot,
		pluginMaxSizeMiB: pluginMaxSizeMiB,
		skillMaxSizeMiB:  skillMaxSizeMiB,
		orphan: orphan.NewRunnable(realLiteLLM, dbPool, auditLog, orphanInterval,
			orphanDryRun, orphanMaxRevoke, orphanIssuer, ctrl.Log.WithName("orphan-cleanup")),
	}
	// Register the orphan-cleanup collectors on controller-runtime's
	// global metrics Registry so the operator /metrics surfaces them.
	deps.orphan.Metrics = orphan.NewMetrics(crmetrics.Registry)
	deps.orphan.Actor = watchNS + "/system:operator"

	if dir := os.Getenv("ACH_SOURCE_DIR"); dir != "" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return runOperatorFromDir(ctx, dir, deps)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:  operatorScheme,
		Metrics: metricsServerOptions,
		Cache: cache.Options{
			DefaultNamespaces: map[string]cache.Config{
				watchNS: {},
			},
		},
		HealthProbeBindAddress:  probeAddr,
		LeaderElection:          enableLeaderElection,
		LeaderElectionID:        "c86cb6c7.ackstorm.ai",
		LeaderElectionNamespace: watchNS,
	})
	if err != nil {
		return fmt.Errorf("unable to start manager: %w", err)
	}

	// ─── Mint the forwarder's JWT signing keys (FWD-09) if absent ───
	// The operator owns ach-jwt-signing-keys: a fresh random Ed25519 seed is
	// minted once and persisted. Run with a direct uncached client BEFORE
	// mgr.Start (the cache is not up yet). Idempotent — never overwrites an
	// existing key, so the key persists across operator restarts; and because
	// the Secret is operator-owned (not Helm-owned) it survives helm uninstall.
	// The forwarder refuse-to-starts until this Secret exists.
	bootClient, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme()})
	if err != nil {
		return fmt.Errorf("unable to build bootstrap client for jwt signing keys: %w", err)
	}
	if err := jwtkeys.EnsureSigningKeys(context.Background(), bootClient, watchNS, jwt.SecretName, ctrl.Log.WithName("jwtkeys")); err != nil {
		return fmt.Errorf("unable to ensure jwt signing keys: %w", err)
	}

	// ─── Bootstrap LiteLLMConnection/default (issue #34) ───
	// The chart renders ACH CRDs as templates (managed-upgrade strategy), so
	// Helm cannot map the LiteLLMConnection kind within the install release —
	// a CR template/hook fails "no matches for kind". The operator creates it
	// here instead, with its live-discovery client. Idempotent + drift-aware;
	// no-op when --litellm-endpoint is empty (litellmConnection disabled).
	if err := litellmconnboot.EnsureConnection(context.Background(), bootClient, watchNS,
		litellmconnboot.CRName, operatorFlags.litellmEndpoint,
		operatorFlags.litellmKeySecretName, operatorFlags.litellmKeySecretKey,
		ctrl.Log.WithName("litellmconnboot")); err != nil {
		return fmt.Errorf("unable to bootstrap LiteLLMConnection: %w", err)
	}

	// ─── Phase 2: pre-warm corev1.Secret informer (D-11) ───
	if _, err := mgr.GetCache().GetInformer(context.Background(), &corev1.Secret{}); err != nil {
		return fmt.Errorf("unable to install Secret informer pre-warm: %w", err)
	}

	// ─── Issue #34 (A10/A11): per-Kind source.Channel feeds ───
	//
	// Each reconciler that owns an ACH CR Kind picks up GenericEvents from a
	// dedicated buffered channel via WatchesRawSource(source.Channel(...)),
	// fed by resync.Resync (5-minute full re-list) and refreshsignal.Listener
	// (Postgres LISTEN ach_refresh). Capacity resyncSourceChanCap bounds
	// per-Kind backpressure.
	ch := newOperatorChannels(func() chan event.GenericEvent {
		return make(chan event.GenericEvent, resyncSourceChanCap)
	})
	for _, r := range newOperatorReconcilers(mgr.GetClient(), deps, ch) {
		if err := r.reconciler.SetupWithManager(mgr); err != nil {
			return fmt.Errorf("unable to create controller %s: %w", r.kind, err)
		}
	}
	// +kubebuilder:scaffold:builder
	for _, run := range newOperatorRunnables(mgr.GetClient(), deps, ch) {
		if err := mgr.Add(run); err != nil {
			return fmt.Errorf("unable to add Runnable %T: %w", run, err)
		}
	}

	if metricsCertWatcher != nil {
		operatorSetupLog.Info("Adding metrics certificate watcher to manager")
		if err := mgr.Add(metricsCertWatcher); err != nil {
			return fmt.Errorf("unable to add metrics certificate watcher to manager: %w", err)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("unable to set up health check: %w", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return fmt.Errorf("unable to set up ready check: %w", err)
	}

	operatorSetupLog.Info("starting manager", "watchNS", watchNS)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		return fmt.Errorf("problem running manager: %w", err)
	}
	return nil
}

// operatorDeps is what every reconciler and runnable shares, whichever way
// the operator runs (manager or source folder).
type operatorDeps struct {
	namespace        string
	pool             *pgxpool.Pool
	connCache        *connection.Cache
	liteLLM          litellm.Client
	snapshotter      *snapshot.Snapshotter
	metrics          *achmetrics.OperatorCollectors
	cacheRoot        string
	pluginMaxSizeMiB int
	skillMaxSizeMiB  int
	orphan           *orphan.Runnable
	orgBudget        *litellm.TagBudget // nil: no ceiling on the whole install
}

// operatorChannels holds one resync/refresh channel per ACH kind.
type operatorChannels struct {
	env, plugin, prompt, instruction, artifact, skill, mp, smp, bip, bq, llm, kg chan event.GenericEvent
}

func newOperatorChannels(mk func() chan event.GenericEvent) operatorChannels {
	return operatorChannels{env: mk(), plugin: mk(), prompt: mk(), instruction: mk(), artifact: mk(),
		skill: mk(), mp: mk(), smp: mk(), bip: mk(), bq: mk(), llm: mk(), kg: mk()}
}

type operatorReconciler struct {
	kind       string
	reconciler interface {
		reconcile.Reconciler
		SetupWithManager(ctrl.Manager) error
	}
}

// newOperatorReconcilers builds every ACH reconciler against c, in the order
// the source-folder loop runs them: a kind after the kinds it reads.
//
//nolint:funlen // one literal per reconciler
func newOperatorReconcilers(c client.Client, d operatorDeps, ch operatorChannels) []operatorReconciler {
	log := ctrl.Log.WithName("controller")
	fetched := func(kind string, src chan event.GenericEvent) achcontroller.FetchedObjectReconciler {
		return achcontroller.FetchedObjectReconciler{
			Client:       c,
			Scheme:       operatorScheme,
			Namespace:    d.namespace,
			Log:          log.WithName(kind),
			CacheRoot:    d.cacheRoot,
			DB:           d.pool,
			Fetchers:     nil,
			ResyncSource: src,
			Metrics:      d.metrics,
		}
	}
	return []operatorReconciler{
		{"LiteLLMConnection", &achcontroller.LiteLLMConnectionReconciler{
			Client:       c,
			Scheme:       operatorScheme,
			Cache:        d.connCache,
			Namespace:    d.namespace,
			Log:          log.WithName("LiteLLMConnection"),
			Pool:         d.pool,
			ResyncSource: ch.llm,
		}},
		{"Plugin", &achcontroller.PluginReconciler{
			FetchedObjectReconciler: fetched("Plugin", ch.plugin),
			PluginMaxSizeMiB:        d.pluginMaxSizeMiB,
		}},
		{"Prompt", &achcontroller.PromptReconciler{FetchedObjectReconciler: fetched("Prompt", ch.prompt)}},
		{"Instruction", &achcontroller.InstructionReconciler{FetchedObjectReconciler: fetched("Instruction", ch.instruction)}},
		{"Artifact", &achcontroller.ArtifactReconciler{FetchedObjectReconciler: fetched("Artifact", ch.artifact)}},
		{"Skill", &achcontroller.SkillReconciler{
			FetchedObjectReconciler: fetched("Skill", ch.skill),
			SkillMaxSizeMiB:         d.skillMaxSizeMiB,
		}},
		{"PluginMarketplace", &achcontroller.PluginMarketplaceReconciler{
			Client:           c,
			Scheme:           operatorScheme,
			Namespace:        d.namespace,
			Log:              log.WithName("PluginMarketplace"),
			CacheRoot:        d.cacheRoot,
			DB:               d.pool,
			PluginMaxSizeMiB: d.pluginMaxSizeMiB,
			Fetchers:         nil,
			ResyncSource:     ch.mp,
		}},
		{"SkillMarketplace", &achcontroller.SkillMarketplaceReconciler{
			Client:          c,
			Scheme:          operatorScheme,
			Namespace:       d.namespace,
			Log:             log.WithName("SkillMarketplace"),
			CacheRoot:       d.cacheRoot,
			DB:              d.pool,
			SkillMaxSizeMiB: d.skillMaxSizeMiB,
			Fetchers:        nil,
			ResyncSource:    ch.smp,
		}},
		{"BackendIdentityPolicy", &achcontroller.BackendIdentityPolicyReconciler{
			Client:       c,
			Scheme:       operatorScheme,
			Namespace:    d.namespace,
			Log:          log.WithName("BackendIdentityPolicy"),
			Pool:         d.pool,
			ResyncSource: ch.bip,
		}},
		{"BackendQuota", &achcontroller.BackendQuotaReconciler{
			Client:       c,
			Scheme:       operatorScheme,
			Namespace:    d.namespace,
			Log:          log.WithName("BackendQuota"),
			Pool:         d.pool,
			ResyncSource: ch.bq,
		}},
		{"Environment", &achcontroller.EnvironmentReconciler{
			Client:       c,
			Scheme:       operatorScheme,
			LiteLLM:      d.liteLLM,
			Namespace:    d.namespace,
			Log:          log.WithName("Environment"),
			DB:           d.pool,
			Snapshotter:  d.snapshotter,
			ResyncSource: ch.env,
			Metrics:      d.metrics,
		}},
		{"KeyGrant", &achcontroller.KeyGrantReconciler{
			Client:       c,
			Scheme:       operatorScheme,
			LiteLLM:      d.liteLLM,
			Namespace:    d.namespace,
			Log:          log.WithName("KeyGrant"),
			Store:        achcontroller.NewKeyGrantStore(d.pool),
			ResyncSource: ch.kg,
		}},
	}
}

// newOperatorRunnables builds the operator's background loops against c.
func newOperatorRunnables(c client.Client, d operatorDeps, ch operatorChannels) []manager.Runnable {
	runnables := []manager.Runnable{
		d.snapshotter,
		d.orphan,
		&achcontroller.EnvironmentBudgetGauges{
			Client:    c,
			LiteLLM:   d.liteLLM,
			Namespace: d.namespace,
			Metrics:   d.metrics,
			Log:       ctrl.Log.WithName("environment-budget-gauges"),
		},
		// ─── Issue #34 A10: periodic full resync runnable. ───
		&resync.Resync{
			Client:    c,
			Namespace: d.namespace,
			Log:       ctrl.Log.WithName("resync"),
			Channels: resync.Channels{
				Environment:       ch.env,
				Plugin:            ch.plugin,
				Prompt:            ch.prompt,
				Instruction:       ch.instruction,
				Artifact:          ch.artifact,
				Skill:             ch.skill,
				Marketplace:       ch.mp,
				SkillMarketplace:  ch.smp,
				BIP:               ch.bip,
				BackendQuota:      ch.bq,
				LiteLLMConnection: ch.llm,
				KeyGrant:          ch.kg,
			},
		},
		// ─── Issue #34 A11: refreshsignal listener (LISTEN ach_refresh). ───
		// platform-api names a CR (db.SetForceRefresh from /admin/refresh,
		// db.RefreshEnvironments from a login); the listener pushes it into
		// its kind's channel.
		&refreshsignal.Listener{
			Pool:      d.pool,
			Namespace: d.namespace,
			Log:       ctrl.Log.WithName("refresh-signal"),
			Client:    c,
			Channels:  refreshChannels(ch.env, ch.plugin, ch.prompt, ch.instruction, ch.artifact, ch.skill, ch.mp, ch.smp),

			DropLiteLLMReads: connection.NewClient(d.connCache).DropReadCache,
		},
	}
	if d.orgBudget != nil {
		runnables = append(runnables, &achcontroller.OrganizationBudget{
			Budget:  *d.orgBudget,
			LiteLLM: d.liteLLM,
			Metrics: d.metrics,
			Log:     ctrl.Log.WithName("organization-budget"),
		})
	}
	return runnables
}

// refreshChannels builds the refresh-signal kind→channel map.
func refreshChannels(envCh, pluginCh, promptCh, instructionCh, artifactCh, skillCh, mpCh, smpCh chan event.GenericEvent) map[string]chan<- event.GenericEvent {
	return map[string]chan<- event.GenericEvent{
		"environment":       envCh,
		"plugin":            pluginCh,
		"prompt":            promptCh,
		"instruction":       instructionCh,
		"artifact":          artifactCh,
		"skill":             skillCh,
		"pluginmarketplace": mpCh,
		"skillmarketplace":  smpCh,
	}
}
