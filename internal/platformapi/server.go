// SPDX-License-Identifier: Apache-2.0

package platformapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"

	"github.com/ackstorm/ach/internal/config"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/litellm"
	achmetrics "github.com/ackstorm/ach/internal/metrics"
	"github.com/ackstorm/ach/internal/platformapi/admin"
	"github.com/ackstorm/ach/internal/platformapi/auth"
	"github.com/ackstorm/ach/internal/platformapi/console"
	"github.com/ackstorm/ach/internal/platformapi/environments"
	"github.com/ackstorm/ach/internal/platformapi/envkeys"
	"github.com/ackstorm/ach/internal/platformapi/hydrate"
	pamw "github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/objects"
	"github.com/ackstorm/ach/internal/platformapi/opencode"
	"github.com/ackstorm/ach/internal/platformapi/store"
	"github.com/ackstorm/ach/internal/platformapi/subscriptions"
)

// Deps is the top-level dependency bag cmd/platform-api/main.go
// constructs and hands to New(). Each subpackage's local Deps struct is
// a SUBSET of this top-level Deps; server.go composes each subpackage's
// Deps from it.
type Deps struct {
	// Pool is the Postgres pool (Phase 1 D-08).
	Pool *pgxpool.Pool

	// Redis is the go-redis Client (Phase 3 D-09).
	Redis *redis.Client

	// LiteLLM is the REST client (Phase 2 lift, Phase 3 D-25 extensions).
	LiteLLM litellm.Client

	// UserBudget is the default per-user spend ceiling the OAuth AS writes
	// onto the "user:<email>" tag at provision time. nil = no default.
	UserBudget *litellm.TagBudget

	// Teams is the login team enrolment (chart: platformApi.teams).
	Teams auth.TeamPolicy

	// DefaultMaxKeys is the chart-wide ek_ ceiling for users without an
	// explicit user_limits row. Zero is deny-by-default.
	DefaultMaxKeys int

	// ConsoleChatURL is the console Chat button's target; empty hides it.
	ConsoleChatURL string
	// ConsoleTheme is the skin the console and the OAuth AS pages give a
	// browser with no stored choice; empty follows its light/dark preference.
	ConsoleTheme string
	// ConsoleApps are the console Apps page tiles; empty hides the page.
	ConsoleApps []console.App

	// ObservabilityExtra mounts the routes an edition adds under
	// /platform/observability/*, behind the same Authn: every route there is Enterprise.
	ObservabilityExtra []func(chi.Router)

	// LiteLLMREST is the concrete transport behind LiteLLM, for the
	// console's user-scoped reads (AsUser: the user's own key on the shared
	// transport, spec §10.1). nil in tests that never reach those routes.
	LiteLLMREST *litellm.RESTClient

	// Version is this build, stamped on authenticated responses.
	Version string

	// Pepper is the server-side HMAC pepper (Phase 1 D-09).
	Pepper []byte

	// KeyEncryptionKey is the 32-byte AES-256 DEK (ACH_KEY_ENCRYPTION_KEY,
	// G3) used to keycrypt.Seal LiteLLM virtual-key material at rest on the
	// SSO + env-key mint paths. Required (validated at process start).
	KeyEncryptionKey []byte

	// Allowlist is the admin allowlist (loaded by admin.LoadAllowlist at
	// process start per D-22). Threaded into middleware.Authn so
	// KeyContext.IsAdmin is populated uniformly per BLK-02.
	Allowlist map[string]struct{}

	// IDTokenVerifier, OAuth2Cfg and DexEndpoint are the Dex leg: see
	// auth.Deps.
	IDTokenVerifier auth.IDTokenVerifier
	OAuth2Cfg       *oauth2.Config
	DexEndpoint     func() (oauth2.Endpoint, error)

	// Store is the Postgres-backed Environment projection reader
	// (issue #34 / Phase B1). Replaces the pre-issue-34 informer-backed
	// reader; platform-api no longer holds a K8s client.
	Store *store.Store

	// Resolver is the per-request key resolution path (Plan 03-05).
	Resolver keystore.Resolver

	// Audit is the audit.NewLogger handle (audit=true predicate
	// attached).
	Audit *slog.Logger

	// Logger is the operational (NOT audit) logger.
	Logger *slog.Logger

	// BaseURL is the deployment-configured https:// ingress URL the
	// hydrate handler uses to build runtime + content download URLs.
	BaseURL string

	// Namespace is POD_NAMESPACE (downward API) — used to compose the
	// audit `actor` field and as the namespace for K8s reads/writes.
	Namespace string

	// InsecureCookie, when true, drops the __Host- prefix and Secure flag
	// from the SSO state cookie. DERIVED from the ACH_BASE_URL scheme in
	// cmd/ach/cmd/platform_api.go: a plain-http base (internal/dev) ⇒ true,
	// an https base ⇒ false (hardened cookie).
	InsecureCookie bool

	// Metrics is the platform-api collector set (G7): hydrate duration +
	// login total. Nil-tolerant — tests that don't scrape leave it unset.
	Metrics *achmetrics.PlatformAPICollectors

	// AuthnOptions: the RFC 9728 challenge on 401. platform-api never
	// allows a raw LiteLLM key (nothing here proxies).
	AuthnOptions pamw.AuthnOptions

	// OAuth is the OAuth 2.1 authorization server (/platform/oauth/*);
	// nil → not mounted (no ACH_JWT_SECRET_DIR). Auth is filled in by New.
	OAuth *auth.OAuthDeps

	// Enterprise is ACH_ENTERPRISE; the console hides or marks Enterprise pages when false.
	Enterprise bool

	// GenAIProvider is the client-neutral provider name ACH configures its
	// clients with (ACH_GENAI_PROVIDER_NAME): the OpenCode provider id the
	// plugin signs in and the config names.
	GenAIProvider string
	// GenAIDefaultModel / GenAIDefaultSmallModel are bare model names
	// (ACH_GENAI_DEFAULT_MODEL / ACH_GENAI_DEFAULT_SMALL_MODEL); empty = off.
	GenAIDefaultModel, GenAIDefaultSmallModel string
	// GenAIDefaultEnvironment (ACH_GENAI_DEFAULT_ENVIRONMENT) is the
	// Environment the OpenCode skill tells users to hydrate globally; empty = none.
	GenAIDefaultEnvironment string
	// OpenCodePluginSpec is the plugin /.well-known/opencode installs
	// (ACH_OPENCODE_PLUGIN_SPEC, an npm or git spec); empty leaves it unmounted.
	OpenCodePluginSpec string
	// OpenCodeExtraProviders (ACH_OPENCODE_EXTRA_PROVIDERS) are provider ids
	// /.well-known/opencode allows next to GenAIProvider; empty = only it.
	OpenCodeExtraProviders []string
	// OpenCodeTUIPlugins (ACH_OPENCODE_TUI_PLUGINS) are the exact npm specs
	// /clients/opencode/config asks the plugin to keep in cli.json; empty = none.
	OpenCodeTUIPlugins []string
	// VerifyAccessToken checks ACH's own OAuth access token locally (no I/O)
	// and returns its subject email; nil disables /clients/opencode/config.
	VerifyAccessToken func(token string) (email string, err error)
	// TokenReview reviews ServiceAccount tokens for POST /platform/keys/exchange;
	// nil (no in-cluster config) leaves the route unmounted.
	TokenReview envkeys.TokenReviewFunc
	// VerifySA verifies a ServiceAccount token's cluster signature before
	// TokenReview; required with TokenReview.
	VerifySA func(ctx context.Context, token string) error
	// KeyExchangeTTL is the exchanged JWT's lifetime (ACH_KEY_EXCHANGE_TOKEN_TTL).
	KeyExchangeTTL time.Duration
}

// maxRequestBody caps every request body: the API takes small JSON documents
// and OAuth forms.
const maxRequestBody = 1 << 20

// New returns the composed chi.Mux. The Mux is the manager.Runnable's
// inner handler; server.go does NOT own the *http.Server lifecycle
// (that belongs to runnable.go).
func New(deps Deps) http.Handler {
	r := chi.NewRouter()

	// One admin view of LiteLLM's models, shared by every route that reads it.
	var caps *litellm.CapsCache
	if deps.LiteLLMREST != nil {
		caps = litellm.NewCapsCache(deps.LiteLLMREST, deps.Logger)
	}

	// Middleware chain (D-02 outer → inner).
	r.Use(pamw.RequestID)
	r.Use(pamw.RecoverPanic(deps.Logger, deps.Audit))
	r.Use(pamw.AccessLog(deps.Logger, "platform-api"))
	r.Use(pamw.ContentTypeJSON)
	r.Use(pamw.SecurityHeaders)
	r.Use(func(next http.Handler) http.Handler { return http.MaxBytesHandler(next, maxRequestBody) })

	// Health probes (unauthenticated). These are the ONLY routes that
	// are not under /platform/ — API-01's documented carve-out.
	r.Get("/healthz", healthHandler)
	r.Get("/livez", healthHandler)
	r.Get("/readyz", readyHandler(deps.Pool, deps.Redis))

	// Dex + LiteLLM provisioning deps shared by the OAuth AS.
	authDeps := authDepsFrom(deps)
	// OAuth 2.1 AS (unauthenticated by nature: every endpoint is reached by
	// a client that does not yet hold a credential).
	authnOpts := deps.AuthnOptions
	var displayName func(*http.Request) string
	if deps.OAuth != nil {
		od := *deps.OAuth
		od.Auth = authDeps
		// The console header's name rides the console session cookie, like
		// the email does.
		displayName = func(r *http.Request) string {
			c, err := r.Cookie(auth.ConsoleCookieName(deps.InsecureCookie))
			if err != nil {
				return ""
			}
			return od.ConsoleSessionName(r.Context(), c.Value)
		}
		r.Route("/platform/oauth", auth.MountOAuth(od))
		// OpenCode's well-known manifest: installs the plugin for that AS (anonymous too).
		if deps.OpenCodePluginSpec != "" {
			r.Get("/.well-known/opencode", opencode.WellKnownHandler(deps.BaseURL, deps.GenAIProvider, deps.OpenCodePluginSpec, deps.OpenCodeExtraProviders))
		}
		// Its per-user config. Outside Authn on purpose: it answers 200 to a
		// token Authn would 401 (the baseline), so OpenCode always starts.
		if deps.VerifyAccessToken != nil {
			r.Get("/clients/opencode/config", opencode.ConfigHandler(opencode.ConfigDeps{
				BaseURL: deps.BaseURL, Provider: deps.GenAIProvider, Verify: deps.VerifyAccessToken,
				DefaultModel: deps.GenAIDefaultModel, DefaultSmall: deps.GenAIDefaultSmallModel,
				DefaultEnv: deps.GenAIDefaultEnvironment, TUIPlugins: deps.OpenCodeTUIPlugins,
				Resolver: deps.Resolver, KeyEncryptionKey: deps.KeyEncryptionKey,
				AsUser: func(k string) opencode.UserCatalog { return deps.LiteLLMREST.AsUser(k) },
				Caps:   caps, Store: od.Store, Logger: deps.Logger,
			}))
		}
		// Web console login/logout (D-27): the same AS, one more pending kind.
		r.Route("/platform/console/session", auth.MountConsole(od))
		// …and the cookie it sets resolves, through Authn, to the same
		// KeyContext a bearer produces (§5.3): the user's oauth pk_ row.
		if len(od.SSOAdminGroups) > 0 {
			authnOpts.SSOAdmin = od.SSOAdmin
		}
		authnOpts.Cookie = &pamw.CookieAuth{
			Name: auth.ConsoleCookieName(deps.InsecureCookie), Issuer: deps.BaseURL,
			Session: od.ConsoleSession,
			PK: func(ctx context.Context, email string) (*db.PkKeyInfo, error) {
				return db.ActiveOAuthPK(ctx, deps.Pool, email)
			},
		}
	}

	envkeysDeps := envkeys.Deps{
		LiteLLM:          deps.LiteLLM,
		DB:               newEnvkeysDB(deps.Pool),
		Store:            deps.Store,
		Redis:            newRedisDelAdapter(deps.Redis),
		Pepper:           deps.Pepper,
		KeyEncryptionKey: deps.KeyEncryptionKey,
		Audit:            deps.Audit,
		Logger:           deps.Logger,
		Namespace:        deps.Namespace,
		Issuer:           deps.BaseURL,
		DefaultMaxKeys:   deps.DefaultMaxKeys,
		DefaultTeams:     deps.Teams.Default,
	}
	if deps.OAuth != nil {
		envkeysDeps.EndOAuthSessions = deps.OAuth.EndSessions
	}

	// POST /platform/keys/exchange: the ServiceAccount token IS the credential,
	// so the route sits outside the pk_/ek_ Authn subtree. It signs with the
	// OAuth AS's signer.
	if deps.TokenReview != nil && deps.VerifySA != nil && deps.OAuth != nil {
		r.Post("/platform/keys/exchange", envkeys.ExchangeHandler(envkeys.ExchangeDeps{
			Deps: envkeysDeps, ExchangeDB: newEnvkeysDB(deps.Pool),
			TokenReview: deps.TokenReview, VerifySA: deps.VerifySA, Metrics: deps.Metrics, Signer: deps.OAuth.Signer, TTL: deps.KeyExchangeTTL,
		}))
	}

	// Authenticated subtree — BLK-02: middleware.Authn(deps.Resolver,
	// deps.Allowlist, deps.Audit) — allowlist passed positionally so
	// KeyContext.IsAdmin is populated uniformly for downstream
	// handlers.
	r.Group(func(r chi.Router) {
		r.Use(pamw.Authn(deps.Resolver, deps.Allowlist, deps.Audit, authnOpts))
		r.Use(pamw.ServerVersion(deps.Version))

		// BLK-03: hydrate.Deps now exposes LiteLLM litellm.Client as a
		// first-class field (Plan 03-09 ships the contract).
		hydrateDeps := hydrate.Deps{
			Store:   deps.Store,
			LiteLLM: deps.LiteLLM,
			BaseURL: deps.BaseURL,
			Audit:   deps.Audit,
			Caps:    caps,
			Metrics: deps.Metrics,
		}
		// ach-agent and an ach-cli before 1.6.0 call /platform/hydrate.
		for _, route := range []string{"/platform/install", "/platform/hydrate"} {
			r.Post(route, hydrate.HydrateHandler(hydrateDeps))
			r.Post(route+"/version", hydrate.VersionHandler(hydrateDeps))
		}

		envkeys.MountKeys(r, envkeysDeps)
		subscriptions.Mount(r, subscriptions.Deps{Store: subscriptions.DBStore{Pool: deps.Pool},
			DEK: deps.KeyEncryptionKey, Audit: deps.Audit, Logger: deps.Logger})

		// ach-cli refresh: on-demand IdP re-read + login team enrolment.
		if deps.OAuth != nil {
			od := *deps.OAuth
			od.Auth = authDeps
			r.Post("/platform/refresh", od.Refresh)
		}

		// WARN-06: environments.Deps now carries LiteLLM (for
		// internal/platformapi/teams.LookupCallerTeams).
		envDeps := environments.Deps{
			Store:   deps.Store,
			LiteLLM: deps.LiteLLM,
			Audit:   deps.Audit,
		}
		r.Route("/platform/environments", environments.Mount(envDeps))

		// Console bootstrap + capability + stats/latency views (spec §11).
		console.Mount(r, console.Deps{
			Store: deps.Store, DB: newEnvkeysDB(deps.Pool), LiteLLM: deps.LiteLLM,
			AsUser:           func(key string) console.UserReads { return deps.LiteLLMREST.AsUser(key) },
			KeyEncryptionKey: deps.KeyEncryptionKey, Enterprise: deps.Enterprise,
			Allowance: func(ctx context.Context, email string) (int, int, error) {
				return db.UserKeyAllowance(ctx, deps.Pool, email, deps.DefaultMaxKeys)
			},
			DisplayName: displayName,
			ChatURL:     deps.ConsoleChatURL, Apps: deps.ConsoleApps, ProviderName: deps.GenAIProvider, DefaultModel: deps.GenAIDefaultModel,
			Audit: deps.Audit, Logger: deps.Logger,
		})

		for _, mount := range deps.ObservabilityExtra {
			mount(r)
		}

		adminDeps := admin.Deps{
			Pool:      deps.Pool,
			LiteLLM:   deps.LiteLLM,
			Redis:     deps.Redis,
			Audit:     deps.Audit,
			Logger:    deps.Logger,
			Namespace: deps.Namespace,
			SetMaxKeys: func(ctx context.Context, email string, n int) error {
				return db.SetUserMaxKeys(ctx, deps.Pool, email, n)
			},
		}
		if deps.OAuth != nil {
			adminDeps.EndOAuthSessions = deps.OAuth.EndSessions
		}
		r.Route("/platform/admin", admin.Mount(adminDeps))

		// UI Objects API (G2) — GitOps-wins authoring surface, admin-gated and
		// scoped to Environment only. ACH_DISABLE_UI_WRITES turns the write
		// verbs into 403 ui_writes_disabled (reads still served).
		r.Route("/platform/objects", func(r chi.Router) {
			r.Use(admin.AdminOnly(deps.Audit, deps.Namespace))
			objects.Mount(objects.Deps{
				Pool:            deps.Pool,
				Namespace:       deps.Namespace,
				Audit:           deps.Audit,
				Logger:          deps.Logger,
				DisableUIWrites: config.EnvBool("ACH_DISABLE_UI_WRITES", false),
			})(r)
		})
	})

	// The console at "/console/". chi's NotFound is the fallback for every
	// unmatched path; SPA answers a JSON 404 for all but the console's own.
	r.NotFound(console.SPA(console.Dist(), deps.ConsoleTheme).ServeHTTP)

	return r
}

// healthHandler is the /healthz + /livez handler — fixed 200 OK,
// no body.
func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// readyHandler returns the /readyz handler. Per D-20 readiness gates on
// the DB + Redis being reachable. Both pings are bounded by a 2s
// context timeout so a hung dependency cannot block the readiness
// probe forever.
func readyHandler(pool *pgxpool.Pool, redisClient *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if pool != nil {
			if err := pool.Ping(ctx); err != nil {
				http.Error(w, "db unreachable", http.StatusServiceUnavailable)
				return
			}
		}
		if redisClient != nil {
			if err := redisClient.Ping(ctx).Err(); err != nil {
				http.Error(w, "redis unreachable", http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}
}

// authDepsFrom is the Dex + LiteLLM provisioning deps the OAuth AS shares.
func authDepsFrom(deps Deps) auth.Deps {
	return auth.Deps{
		Theme:            deps.ConsoleTheme,
		IDTokenVerifier:  deps.IDTokenVerifier,
		OAuth2Cfg:        deps.OAuth2Cfg,
		DexEndpoint:      deps.DexEndpoint,
		LiteLLM:          deps.LiteLLM,
		UserBudget:       deps.UserBudget,
		Teams:            deps.Teams,
		Pool:             deps.Pool,
		Pepper:           deps.Pepper,
		KeyEncryptionKey: deps.KeyEncryptionKey,
		Audit:            deps.Audit,
		Logger:           deps.Logger,
		Namespace:        deps.Namespace,
		Issuer:           deps.BaseURL,
		InsecureCookie:   deps.InsecureCookie,
		RefreshEnvironments: func(ctx context.Context, names []string) error {
			return db.RefreshEnvironments(ctx, deps.Pool, names)
		},
	}
}

// RunIdPSweep runs the OAuth AS's IdP sweep hourly with the deps its routes
// use, until ctx ends. A no-op without the OAuth AS.
func RunIdPSweep(ctx context.Context, deps Deps) {
	if deps.OAuth == nil {
		return
	}
	od := *deps.OAuth
	od.Auth = authDepsFrom(deps)
	od.RunIdPSweep(ctx, time.Hour)
}
