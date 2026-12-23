// SPDX-License-Identifier: Apache-2.0

// `ach forwarder` boots the Hub Forwarder service. It needs no Kubernetes
// API: LiteLLM comes from ACH_LITELLM_BASE_URL + ACH_LITELLM_MASTER_KEY (as
// platform-api), the ach-jwt-signing-keys Secret is read as files from
// ACH_JWT_SECRET_DIR (re-read every 30 s, as platform-api and content-service
// do), and BIPs and Environments come from Postgres. SIGINT/SIGTERM drains the
// dual-port Runnable (traffic :8084, health :8085 by default).
//
// Refuses to start when:
//   - ACH_BASE_URL or ACH_LITELLM_BASE_URL is not http(s)://
//   - ACH_KEY_ENCRYPTION_KEY is unset / placeholder / not a 32-byte base64
//     DEK (G3 — the proxy decrypts sealed LiteLLM key material per request)
//   - ACH_LITELLM_MASTER_KEY is empty
//   - ACH_JWT_SECRET_DIR has no current.kid / current.seed, or the seed is
//     not exactly 32 bytes (FWD-09 + D-10)

package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/cobra"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/chatgptlogin"
	"github.com/ackstorm/ach/internal/config"
	"github.com/ackstorm/ach/internal/credhash/pepperenv"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder"
	"github.com/ackstorm/ach/internal/forwarder/bipcache"
	"github.com/ackstorm/ach/internal/forwarder/envstore"
	"github.com/ackstorm/ach/internal/forwarder/jwt"
	forwardermetrics "github.com/ackstorm/ach/internal/forwarder/metrics"
	"github.com/ackstorm/ach/internal/forwarder/proxy"
	"github.com/ackstorm/ach/internal/forwarder/quota"
	"github.com/ackstorm/ach/internal/keycrypt/dekenv"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/metrics"
	pamw "github.com/ackstorm/ach/internal/platformapi/middleware"
	achteams "github.com/ackstorm/ach/internal/platformapi/teams"
)

func init() {
	rootCmd.AddCommand(forwarderCmd)
}

var forwarderCmd = &cobra.Command{
	Use:   "forwarder",
	Short: "Run the ACH Hub Forwarder (runtime trust path + JWT mint + JWKS)",
	Long: `Boot the chi-backed reverse proxy on /v1, /gemini, /mcp/{name},
/a2a/{name} with §5.1 header strip+rewrite, §9 Ed25519 JWT signing gated
by BackendIdentityPolicy, and /.well-known/jwks.json. Refuses to start
when ACH_BASE_URL is not http(s)://, ACH_KEY_ENCRYPTION_KEY is unset/invalid
(G3), ACH_LITELLM_BASE_URL + ACH_LITELLM_MASTER_KEY are unset, or the
signing keys in ACH_JWT_SECRET_DIR are missing/malformed (FWD-09).`,
	RunE: runForwarder,
}

// forwarderConfig holds the validated env-var surface; never mutated
// after validateForwarderConfig returns.
type forwarderConfig struct {
	BaseURL           string
	CredentialHeaders []pamw.CredentialHeader // ACH_CREDENTIAL_HEADERS
	// GeminiStripModelPrefixes: ACH_GEMINI_STRIP_MODEL_PREFIXES — vendor
	// prefixes stripped from the model name on /gemini only.
	GeminiStripModelPrefixes []string
	// Departments: ACH_TEAMS_DEPARTMENTS — department teams, most specific first.
	Departments []string
	// TestTagsHeader: ACH_TEST_TAGS_HEADER — also send the budget tags as
	// X-Achtest-Tags. Test clusters only.
	TestTagsHeader bool
	// OTelMetricsURL: ACH_OTEL_METRICS_URL — where /otel/v1/metrics relays
	// OTLP metrics exports. Empty = route not mounted.
	OTelMetricsURL string
	// TrustedIdP: ACH_TRUSTED_IDP_{ISSUER,AUDIENCES,CLAIM} — one external
	// issuer whose access token resolves to the user's oauth pk_. nil = off.
	TrustedIdP *keystore.IdPConfig
	// TrustedIdPProvisionURL: ACH_TRUSTED_IDP_PROVISION_URL — platform-api,
	// which sets up a trusted user who has no ACH identity. "" = off.
	TrustedIdPProvisionURL string
	// OrganizationBudget: ACH_ORGANIZATION_MAX_BUDGET is set — stamp the
	// organization tag; the operator writes its ceiling.
	OrganizationBudget bool
	DBURL              string
	Pepper             []byte
	KeyEncryptionKey   []byte
	MCPShareSecret     []byte // ACH_MCP_KEY_SHARE_SECRET; nil = no key_share claim
	RedisAddr          string
	RedisPassword      string
	RedisTLS           bool
	RedisDB            int
	TrafficBindAddr    string
	HealthBindAddr     string
	ShutdownTimeout    time.Duration // ACH_SHUTDOWN_TIMEOUT
	Namespace          string
	JWTSecretDir       string // ACH_JWT_SECRET_DIR: ach-jwt-signing-keys mounted as files
	LiteLLMBaseURL     *url.URL
	LiteLLMMasterKey   string
}

func validateForwarderConfig() (*forwarderConfig, error) {
	cfg := &forwarderConfig{}
	baseURL, err := config.MustEnvNonEmpty("ACH_BASE_URL")
	if err != nil {
		return nil, fmt.Errorf("ACH_BASE_URL required: %w", err)
	}
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		return nil, errors.New("ACH_BASE_URL must be http(s)://")
	}
	cfg.BaseURL = baseURL
	if cfg.CredentialHeaders, err = pamw.ParseCredentialHeaders(os.Getenv("ACH_CREDENTIAL_HEADERS")); err != nil {
		return nil, fmt.Errorf("ACH_CREDENTIAL_HEADERS: %w", err)
	}
	if cfg.GeminiStripModelPrefixes, err = proxy.ParseGeminiStripModelPrefixes(
		os.Getenv("ACH_GEMINI_STRIP_MODEL_PREFIXES")); err != nil {
		return nil, fmt.Errorf("ACH_GEMINI_STRIP_MODEL_PREFIXES: %w", err)
	}
	if cfg.Departments, err = achteams.ParseDepartments(os.Getenv("ACH_TEAMS_DEPARTMENTS")); err != nil {
		return nil, err
	}
	cfg.TestTagsHeader = config.EnvBool("ACH_TEST_TAGS_HEADER", false)
	if u := strings.TrimSpace(os.Getenv("ACH_OTEL_METRICS_URL")); u != "" {
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return nil, errors.New("ACH_OTEL_METRICS_URL must be http(s)://")
		}
		cfg.OTelMetricsURL = u
	}
	if cfg.TrustedIdP, cfg.TrustedIdPProvisionURL, err = trustedIdPFromEnv(); err != nil {
		return nil, err
	}
	budget, err := organizationBudgetFromEnv()
	if err != nil {
		return nil, err
	}
	cfg.OrganizationBudget = budget != nil

	if cfg.DBURL, err = config.MustEnvNonEmpty("ACH_DB_URL"); err != nil {
		return nil, err
	}
	pepper, err := pepperenv.Load()
	if err != nil {
		return nil, err
	}
	cfg.Pepper = pepper
	dek, err := dekenv.Load()
	if err != nil {
		return nil, err
	}
	cfg.KeyEncryptionKey = dek
	// Raw bytes of the value, like the pepper. Optional; changing it makes
	// every grant stored by every MCP backend unreadable.
	if v := os.Getenv("ACH_MCP_KEY_SHARE_SECRET"); v != "" {
		if len(v) < 32 {
			return nil, errors.New("ACH_MCP_KEY_SHARE_SECRET must be at least 32 bytes")
		}
		cfg.MCPShareSecret = []byte(v)
	}

	llmBase, err := config.MustEnvNonEmpty("ACH_LITELLM_BASE_URL")
	if err != nil {
		return nil, err
	}
	if cfg.LiteLLMBaseURL, err = url.Parse(llmBase); err != nil ||
		(cfg.LiteLLMBaseURL.Scheme != "http" && cfg.LiteLLMBaseURL.Scheme != "https") {
		return nil, fmt.Errorf("ACH_LITELLM_BASE_URL must be an http(s):// URL (got %q)", llmBase)
	}
	if cfg.LiteLLMMasterKey, err = config.MustEnvNonEmpty("ACH_LITELLM_MASTER_KEY"); err != nil {
		return nil, err
	}

	if cfg.RedisAddr, err = config.MustEnvNonEmpty("ACH_REDIS_ADDR"); err != nil {
		return nil, err
	}
	cfg.RedisPassword = os.Getenv("ACH_REDIS_PASSWORD")
	cfg.RedisTLS = config.EnvBool("ACH_REDIS_TLS", false)
	// W3 (REVIEW): ACH_REDIS_DB=0 is the default Redis logical DB and a
	// legitimate value; MustEnvIntPositive rejects 0 by contract, so use
	// EnvIntNonNeg here and surface the parse error instead of dropping
	// it on the floor.
	if cfg.RedisDB, err = config.EnvIntNonNeg("ACH_REDIS_DB", 0); err != nil {
		return nil, err
	}

	if cfg.Namespace, err = config.MustEnvNonEmpty("POD_NAMESPACE"); err != nil {
		return nil, err
	}

	cfg.TrafficBindAddr = config.EnvOr("ACH_FORWARDER_BIND_ADDRESS", ":8084")
	cfg.HealthBindAddr = config.EnvOr("FORWARDER_HEALTH_BIND_ADDRESS", ":8085")
	if cfg.JWTSecretDir, err = config.MustEnvNonEmpty("ACH_JWT_SECRET_DIR"); err != nil {
		return nil, err
	}
	cfg.ShutdownTimeout, err = config.MustEnvDurationAtLeast("ACH_SHUTDOWN_TIMEOUT", 10*time.Second, time.Second)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

type forwarderProcessDeps struct {
	pool   *pgxpool.Pool
	redis  *redis.Client
	server forwarder.Deps
	signer *jwt.Ed25519Signer
	logger *slog.Logger
	// caches are the Postgres-backed BIP + Environment caches; they run
	// beside the traffic server until shutdown.
	caches []func(context.Context) error
	// metricsHandler is the /metrics http.Handler from
	// metrics.Handler(reg). Composed onto the traffic listener in
	// runForwarderServer so a scrape client can hit
	// http://forwarder:8080/metrics on the SAME port as /v1, /gemini,
	// etc. (Plan 05-06 D-10).
	metricsHandler http.Handler
}

func (d *forwarderProcessDeps) close() {
	if d == nil {
		return
	}
	if d.redis != nil {
		_ = d.redis.Close()
	}
	if d.pool != nil {
		d.pool.Close()
	}
}

//nolint:gocyclo // single bootstrap function intentionally linear
func buildForwarderDeps(ctx context.Context, cfg *forwarderConfig, logger *slog.Logger) (*forwarderProcessDeps, error) {
	out := &forwarderProcessDeps{logger: logger}

	// ─── Phase 5 D-09 / D-10: process-local Prometheus Registry +
	//     typed ForwarderCollectors + shared ach_litellm_unreachable_total.
	//     InitCollectors plumbs the typed collectors into the Phase 4
	//     internal/forwarder/metrics shim (counters.go), so existing
	//     IncRequests / IncJWTSigned / IncJWTSuppressed /
	//     IncLiteLLMUnreachable call sites in
	//     internal/forwarder/{proxy,bip} start emitting real samples
	//     without any signature change (D-19 thin-shim invariant).
	reg := prometheus.NewRegistry()
	registerRuntimeCollectors(reg)
	fwdCollectors := metrics.NewForwarderCollectors(reg)
	fwdCollectors.PreInitZeroSeries()
	litellmUnreachable := metrics.MustRegisterLitellmUnreachable(reg)
	litellmUnreachable.WithLabelValues("forwarder").Add(0) // expose family at 0 (§18.5)
	forwardermetrics.InitCollectors(fwdCollectors, litellmUnreachable)
	// G7: key-resolution cache hit/miss counters on the forwarder registry.
	keystoreCollectors := metrics.NewKeystoreCollectors(reg)
	// /metrics is unauthenticated on the main traffic listener (D-10);
	// internal cluster network only — see Helm values.yaml metricsAuth
	// note in Plan 05-07. T-05-06-01 (Information Disclosure) accepted:
	// Ingress/Service deployers MUST NOT route /metrics from external
	// traffic.
	out.metricsHandler = metrics.Handler(reg)

	pool, err := db.Open(ctx, cfg.DBURL)
	if err != nil {
		return out, fmt.Errorf("db.Open: %w", err)
	}
	out.pool = pool

	out.redis = newRedisClient(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB, cfg.RedisTLS)

	ll := litellm.NewRESTClient(cfg.LiteLLMBaseURL.String(), cfg.LiteLLMMasterKey, ctrl.Log.WithName("litellm"))
	extendHook := keystore.NewLiteLLMPkExtendHook(ll, db.PkSlidingWindow, ctrl.Log.WithName("pk-extend"))

	bipCache := bipcache.New(pool, cfg.Namespace, ctrl.Log.WithName("bipcache"))
	envStore := envstore.New(pool, cfg.Namespace, ctrl.Log.WithName("envstore"))
	quotaCache := quota.New(pool, cfg.Namespace, ctrl.Log.WithName("quota"))
	out.caches = []func(context.Context) error{bipCache.Run, envStore.Run, quotaCache.Run}
	baseTeamsResolver, err := keystore.NewLiteLLMTeamsResolver(ll)
	if err != nil {
		return out, fmt.Errorf("keystore.NewLiteLLMTeamsResolver: %w", err)
	}
	teamsResolver, err := keystore.NewCachedTeamsResolver(baseTeamsResolver, out.redis)
	if err != nil {
		return out, fmt.Errorf("keystore.NewCachedTeamsResolver: %w", err)
	}
	primaryTeam, err := keystore.NewPrimaryTeamResolver(ll, cfg.Departments, out.redis)
	if err != nil {
		return out, fmt.Errorf("keystore.NewPrimaryTeamResolver: %w", err)
	}
	// The pk_ sliding window is ACH-side; the extend hook mirrors each slide
	// onto the backing LiteLLM key so it does not die at mint+window while ACH
	// still honours the pk_ (see db.PkCheckAndExtend). Best-effort, off the
	// request path.
	dbResolver, err := keystore.NewDBResolver(pool, cfg.Pepper, extendHook)
	if err != nil {
		return out, fmt.Errorf("keystore.NewDBResolver: %w", err)
	}
	// JWT signer (refuse-to-start on missing/malformed keys). The OAuth
	// resolver below verifies user access tokens against the same slots.
	out.signer = jwt.NewEd25519Signer()
	if err := jwt.LoadFromDir(out.signer, cfg.JWTSecretDir); err != nil {
		return out, fmt.Errorf("jwt signing keys (refuse-to-start): %w", err)
	}
	oauthResolver := keystore.NewOAuthResolverDB(dbResolver, out.signer, cfg.BaseURL, "ach", pool)
	// Exchange JWTs (aud ach-ek) resolve to their exchange key while a
	// KeyGrant still allows it; every other bearer goes on to the OAuth resolver.
	exchangeResolver := keystore.NewExchangeResolverDB(oauthResolver, out.signer, cfg.BaseURL, pool, cfg.Namespace)
	cachedResolver, err := keystore.NewCachedResolver(exchangeResolver, out.redis, cfg.Pepper,
		keystore.WithCacheMetrics(keystoreCollectors))
	if err != nil {
		return out, fmt.Errorf("keystore.NewCachedResolver: %w", err)
	}
	// The trusted IdP sits OUTSIDE the Redis cache: platform-api and
	// content-service read that cache too, and a Dex token cached here would
	// pass as an identity there (review #4).
	// ponytail: one row-locking UPDATE per trusted-IdP request
	// (db.OAuthPKCheckAndExtend); add a forwarder-local cache if LibreChat
	// traffic ever makes it show.
	if cfg.TrustedIdP != nil {
		var provision keystore.IdPProvision
		if cfg.TrustedIdPProvisionURL != "" {
			provision = keystore.NewIdPProvision(cfg.TrustedIdPProvisionURL)
		}
		cachedResolver = keystore.NewTrustedIdPResolver(cachedResolver, keystore.NewIdPVerifier(*cfg.TrustedIdP),
			func(ctx context.Context, email string) (*db.PkKeyInfo, error) {
				return db.OAuthPKCheckAndExtend(ctx, pool, email)
			}, extendHook, provision)
	}

	out.server = forwarder.Deps{
		Resolver:         cachedResolver,
		KeyLive:          keystore.NewKeyLiveDB(pool),
		Signer:           out.signer,
		Logger:           logger,
		BaseURL:          cfg.BaseURL,
		SelfURL:          selfURL(cfg.TrafficBindAddr),
		KeyEncryptionKey: cfg.KeyEncryptionKey,
		MCPShareSecret:   cfg.MCPShareSecret,
		LiteLLMUpstream:  cfg.LiteLLMBaseURL,
		BIPResolver:      bipCache, // C1/C4: Postgres-backed BIP cache
		Quotas:           quotaCache,
		QuotaCounter:     quota.NewCounter(out.redis),
		EnvProvider:      envStore, // C2/C5: Postgres-backed Env cache
		TeamsResolver:    teamsResolver,
		PrimaryTeam:      primaryTeam.Resolve,
		Caps:             litellm.NewCapsCache(ll, logger),
		AuthnOptions: pamw.AuthnOptions{
			Challenge: proxy.ChallengeFor(cfg.BaseURL),
			Headers:   cfg.CredentialHeaders,
			LoginURL:  strings.TrimRight(cfg.BaseURL, "/") + "/",
			// LiteLLM authenticates what is not ACH's.
			AllowForeign: true,
		},
		GeminiStripModelPrefixes: cfg.GeminiStripModelPrefixes,
		TestTagsHeader:           cfg.TestTagsHeader,
		OrganizationBudget:       cfg.OrganizationBudget,
		OTelMetricsURL:           cfg.OTelMetricsURL,
		ChatGPT: &chatgptlogin.Store{Pool: pool, DEK: cfg.KeyEncryptionKey, Logger: logger,
			Client: chatgpt.Client{HTTP: &http.Client{Timeout: 15 * time.Second}}},
	}
	return out, nil
}

func runForwarderServer(ctx context.Context, deps *forwarderProcessDeps, cfg *forwarderConfig) error {
	trafficHandler := forwarder.New(deps.server)
	healthHandler := forwarder.NewHealthHandler(deps.signer)

	// Plan 05-06 Task 3 / D-10: /metrics is served on the SAME port as
	// the traffic listener (no separate metrics port). A tiny stdlib
	// ServeMux fronts the chi-built trafficHandler so /metrics has its
	// own dedicated path (precedence by path-specificity per net/http
	// ServeMux semantics) while every other request falls through to
	// the chi router. The metrics handler is unauthenticated; production
	// scrape clients access it via the in-cluster Service IP / Pod IP.
	composedTraffic := http.NewServeMux()
	composedTraffic.Handle("/metrics", deps.metricsHandler)
	composedTraffic.Handle("/", trafficHandler)

	runnable := &forwarder.Runnable{
		TrafficAddr:     cfg.TrafficBindAddr,
		HealthAddr:      cfg.HealthBindAddr,
		TrafficHandler:  composedTraffic,
		HealthHandler:   healthHandler,
		Logger:          deps.logger,
		ShutdownTimeout: cfg.ShutdownTimeout,
	}
	go jwt.WatchDir(ctx, deps.signer, cfg.JWTSecretDir, jwt.DirReloadInterval, deps.logger)
	return runUntilFirstExit(ctx, append(deps.caches, runnable.Start)...)
}

// runUntilFirstExit runs every fn until ctx ends or one returns, then
// cancels the rest and waits for them (the traffic server drains). It
// returns the first error that is not the shutdown itself.
func runUntilFirstExit(ctx context.Context, fns ...func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, len(fns))
	for _, fn := range fns {
		go func() { errc <- fn(ctx) }()
	}
	var first error
	for range fns {
		if err := <-errc; err != nil && first == nil && !errors.Is(err, context.Canceled) {
			first = err
		}
		cancel()
	}
	return first
}

func runForwarder(_ *cobra.Command, _ []string) error {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))

	cfg, err := validateForwarderConfig()
	if err != nil {
		return fmt.Errorf("validateConfig: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	deps, err := buildForwarderDeps(ctx, cfg, logger)
	if err != nil {
		if deps != nil {
			deps.close()
		}
		return fmt.Errorf("buildDeps: %w", err)
	}
	defer deps.close()

	logger.Info("forwarder starting",
		"traffic", cfg.TrafficBindAddr,
		"health", cfg.HealthBindAddr,
		"namespace", cfg.Namespace,
		"baseURL", cfg.BaseURL,
		"credentialHeaders", cfg.CredentialHeaders,
		"jwtSecretDir", cfg.JWTSecretDir,
		"mcpKeyShare", len(cfg.MCPShareSecret) > 0,
	)

	if err := runForwarderServer(ctx, deps, cfg); err != nil {
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("runServer: %w", err)
		}
	}
	logger.Info("forwarder shutdown complete")
	return nil
}

// selfURL is the URL this process reaches its own traffic listener at; a
// wildcard bind is reached on loopback.
func selfURL(addr string) string {
	host, port, _ := net.SplitHostPort(addr)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
