// SPDX-License-Identifier: Apache-2.0

package forwarder

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/ackstorm/ach/internal/forwarder/jwt"
	"github.com/ackstorm/ach/internal/forwarder/precheck"
	"github.com/ackstorm/ach/internal/forwarder/proxy"
	"github.com/ackstorm/ach/internal/forwarder/quota"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/litellm"
	pamw "github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/go-chi/chi/v5"
)

// Deps wires the forwarder traffic handler's runtime dependencies.
//
// BIPResolver and EnvProvider are Postgres-backed caches (issue #34 C1
// + C2) that replaced the controller-runtime informers — the traffic
// path no longer reads from the cached k8s client.
type Deps struct {
	BIPResolver proxy.BIPResolver
	// Quotas and QuotaCounter enforce BackendQuota call limits (nil Quotas: none).
	Quotas        proxy.QuotaResolver
	QuotaCounter  *quota.Counter
	EnvProvider   precheck.EnvProvider
	Resolver      keystore.Resolver
	KeyLive       keystore.KeyLive
	TeamsResolver keystore.TeamsResolver
	// PrimaryTeam returns the team an owner's spend is charged to, "" for none.
	PrimaryTeam func(ctx context.Context, email string) (string, error)
	Signer      jwt.Signer
	Logger      *slog.Logger
	BaseURL     string
	// SelfURL is this forwarder's own traffic listener (http://127.0.0.1:8084):
	// the /a2a/{name}/mcp tool calls /a2a/{name} there.
	SelfURL string
	// KeyEncryptionKey is the 32-byte AES-256 DEK (ACH_KEY_ENCRYPTION_KEY,
	// G3); the proxy Director decrypts the sealed LiteLLM key material per
	// request before forwarding. Required (validated at process start).
	KeyEncryptionKey []byte
	MCPShareSecret   []byte // see proxy.HandlerDeps
	LiteLLMUpstream  *url.URL
	// AuthnOptions: the RFC 9728 challenge on 401 + the declared credential headers.
	AuthnOptions pamw.AuthnOptions
	// Caps describes model-group aliases on GET /v2/model/info. See proxy.Deps.
	Caps *litellm.CapsCache
	// GeminiStripModelPrefixes: vendor prefixes removed from the model name
	// on /gemini only (ACH_GEMINI_STRIP_MODEL_PREFIXES). See proxy.Deps.
	GeminiStripModelPrefixes []string
	// TestTagsHeader mirrors the budget tags into X-Achtest-Tags
	// (ACH_TEST_TAGS_HEADER). See proxy.Deps.
	TestTagsHeader bool
	// OrganizationBudget stamps the organization budget tag. See proxy.Deps.
	OrganizationBudget bool
	// ChatGPT hands out callers' ChatGPT logins. See proxy.HandlerDeps.
	ChatGPT proxy.ChatGPTTokens
	// OTelMetricsURL is the OTLP/HTTP metrics endpoint /otel/v1/metrics
	// relays to (ACH_OTEL_METRICS_URL); empty leaves the route unmounted.
	OTelMetricsURL string
}

// New returns the traffic handler — middleware chain + anonymous JWKS +
// authenticated /v1, /gemini, /mcp/{name}[/*], /a2a/{name}[/*] routes (the
// bare and subpath forms are both registered so a slash-less MCP endpoint
// resolves — see the route block below). Nothing else is proxied (D-18):
// there is no catch-all, so LiteLLM's own surface (/ui, /key/*, /health,
// /model/*, …) is reached on LiteLLM's own host, never through ACH.
// D-02 middleware chain: RequestID → RecoverPanic → AccessLog → Authn
// (per-route bypass for JWKS).
func New(deps Deps) http.Handler {
	r := chi.NewRouter()

	r.Use(pamw.RequestID)
	r.Use(pamw.RecoverPanic(deps.Logger, nil))      // nil audit per OBS-01
	r.Use(pamw.AccessLog(deps.Logger, "forwarder")) // redacts x-ach-key per FWD-11

	// Anonymous JWKS — OUTSIDE the Authn group per D-02.
	r.Get("/.well-known/jwks.json", jwt.JWKSHandler(deps.Signer))

	// Authenticated subtree.
	hdeps := proxy.HandlerDeps{
		Deps: proxy.Deps{
			LiteLLMUpstream:  deps.LiteLLMUpstream,
			Logger:           deps.Logger,
			KeyEncryptionKey: deps.KeyEncryptionKey,
			BaseURL:          deps.BaseURL,
			Caps:             deps.Caps,

			GeminiStripModelPrefixes: deps.GeminiStripModelPrefixes,
			TestTagsHeader:           deps.TestTagsHeader,
			OrganizationBudget:       deps.OrganizationBudget,
		},
		Signer:      deps.Signer,
		BIPResolver: deps.BIPResolver,
		PrecheckDeps: precheck.Deps{
			EnvProvider:   deps.EnvProvider,
			TeamsResolver: deps.TeamsResolver,
		},
		BaseURL:        deps.BaseURL,
		MCPShareSecret: deps.MCPShareSecret,
		ChatGPT:        deps.ChatGPT,
		Quotas:         deps.Quotas,
		QuotaCounter:   deps.QuotaCounter,
	}

	// OAuth discovery, ANONYMOUS by design (a client fetches these precisely
	// because it holds no credential yet): the RFC 8414 AS document (the AS
	// itself lives in platform-api; the gateway routes /.well-known/ here)
	// and the RFC 9728 protected-resource document for the API root and for
	// every /mcp/<name> + /a2a/<name>. ACH composes both — LiteLLM's PRM
	// document is no longer relayed, so the client is sent to ACH's
	// authorization server, never LiteLLM's.
	wk := proxy.WellKnownHandler(deps.BaseURL)
	r.Handle("/.well-known/oauth-authorization-server", wk)
	r.Handle("/.well-known/oauth-protected-resource", wk)
	r.Handle("/.well-known/oauth-protected-resource/*", wk)

	gates := []func(http.Handler) http.Handler{
		proxy.EkOwnerGate(hdeps.PrecheckDeps),     // D-30: ek_ owner must still hold access
		proxy.PrimaryTeamGate(deps.PrimaryTeam),   // the owner's team:<alias> budget tag
		proxy.KeyWatch(deps.KeyLive, deps.Logger), // a running request ends with its key
	}
	authenticate := pamw.Authn(deps.Resolver, nil, nil, deps.AuthnOptions) // no allowlist, no audit
	authn := append([]func(http.Handler) http.Handler{authenticate}, gates...)
	jsonrpcAuthn := append([]func(http.Handler) http.Handler{authenticate, proxy.JSONRPCRefusals}, gates...)
	credHeaders := []string{"Authorization"}
	for _, h := range deps.AuthnOptions.Headers {
		credHeaders = append(credHeaders, h.Name)
	}
	r.Group(func(r chi.Router) {
		// Authn deletes the credential it reads (D-19); the agent's MCP face
		// presents it again on its loopback call to /a2a/{name}, so it is kept
		// before Authn runs.
		r.Use(proxy.KeepCredential(credHeaders))
		r.Use(jsonrpcAuthn...)
		r.Handle("/a2a/{name}/mcp", proxy.HandlerA2AMCP(hdeps, deps.SelfURL))
	})
	r.Group(func(r chi.Router) {
		r.Use(jsonrpcAuthn...)
		// Both the bare "/mcp/{name}" and the subpath "/mcp/{name}/*" forms
		// are registered: chi (no RedirectSlashes here) does NOT match a
		// trailing-slash-less path against "/{name}/*", and the canonical MCP
		// endpoint LiteLLM serves — the one hydrate writes into runtime config
		// (platformapi/hydrate/handler.go) — is the bare "/mcp/<name>" form.
		// Without the bare route a client POSTing "/mcp/<name>" 404s at the
		// router before precheck/proxy ever run. Same for /a2a.
		r.Handle("/mcp/{name}", proxy.HandlerMCP(hdeps))
		r.Handle("/mcp/{name}/*", proxy.HandlerMCP(hdeps))
		r.Handle("/a2a/{name}", proxy.HandlerA2A(hdeps))
		r.Handle("/a2a/{name}/*", proxy.HandlerA2A(hdeps))
	})
	r.Group(func(r chi.Router) {
		r.Use(authn...)
		r.Handle("/v1/*", proxy.HandlerV1(hdeps))
		r.Handle("/gemini/*", proxy.HandlerGemini(hdeps))
		// The one D-18 exception: ach-agent prices its usage against
		// LiteLLM's table at GET /v2/model/info?model=… with its ek_
		// (litellm_usage cost source, ach-agent engine/cost.py). An OWNED
		// route like /v1 — credential required, forwarded with the caller's
		// own key — never an anonymous catch-all. Nothing else under /v2.
		r.Handle("/v2/model/info", proxy.HandlerModelInfo(hdeps))
		if deps.OTelMetricsURL != "" {
			r.Handle("/otel/v1/metrics", proxy.HandlerOTelMetrics(deps.OTelMetricsURL, deps.TeamsResolver,
				&http.Client{Timeout: 30 * time.Second}))
		}
	})

	return r
}

// NewHealthHandler returns the health handler with /healthz, /livez, /readyz.
// /readyz gates on signer.Loaded().
// /healthz + /livez always return 200 (process up).
func NewHealthHandler(signer jwt.Signer) http.Handler {
	mux := http.NewServeMux()
	live := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}
	mux.HandleFunc("/healthz", live)
	mux.HandleFunc("/livez", live)
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if signer == nil || !signer.Loaded() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("not ready"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}
