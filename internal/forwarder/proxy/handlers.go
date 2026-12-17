// SPDX-License-Identifier: Apache-2.0

package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/a2amcp"
	"github.com/ackstorm/ach/internal/forwarder/jwt"
	"github.com/ackstorm/ach/internal/forwarder/metrics"
	"github.com/ackstorm/ach/internal/forwarder/precheck"
	"github.com/ackstorm/ach/internal/forwarder/quota"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
	"github.com/go-chi/chi/v5"
)

// BIPResolver is the narrow contract handlers consume from the
// Postgres-backed BIP cache (internal/forwarder/bipcache). Returning
// nil collapses both "no policy" and "explicit opt-out" into the
// no-JWT path, matching bipcache.Cache.Resolve and the legacy
// bip.ResolveWinner contract.
type BIPResolver interface {
	Resolve(targetKind, targetName string) *db.BIPRow
}

// HandlerDeps extends proxy.Deps with the per-route dependencies
// (signer, BIP resolver, precheck deps, base URL).
type HandlerDeps struct {
	// Deps wires the shared *httputil.ReverseProxy.
	Deps Deps
	// Signer mints per-request ACH JWTs for /mcp + /a2a routes.
	Signer jwt.Signer
	// BIPResolver is the Postgres-backed BIP cache (C4). Resolve returns
	// nil for "no policy" AND for explicit opt-out (alpha-FIRST winner
	// has ForwardIdentityJWT=false).
	BIPResolver BIPResolver
	// PrecheckDeps wires precheck.CheckMCP / CheckA2A.
	PrecheckDeps precheck.Deps
	// BaseURL is the JWT "iss" claim (ACH_BASE_URL).
	BaseURL string
	// MCPShareSecret keys the "key_share" claim on /mcp tokens
	// (ACH_MCP_KEY_SHARE_SECRET). Empty: no claim.
	MCPShareSecret []byte
	// ChatGPT hands out the caller's ChatGPT login for /v1 requests to a
	// chatgpt model (chatgpt.go). Nil: those requests pass unchanged.
	ChatGPT ChatGPTTokens
	// Quotas finds the BackendQuota counting a target or model (quota.Cache).
	// Nil: no quotas.
	Quotas QuotaResolver
	// QuotaCounter counts quota calls in Valkey.
	QuotaCounter *quota.Counter
}

// taggedPassthrough builds the no-precheck passthrough handler shared by
// /v1 and /gemini: strip client body tags (the JSON request body is read once
// for that, review #5; responses still stream untouched), forward, and let the
// Director stamp the budget tags. routeLabel is the metrics route dimension.
func taggedPassthrough(deps HandlerDeps, routeLabel string) http.HandlerFunc {
	return taggedPassthroughChecked(deps, routeLabel, nil)
}

// taggedPassthroughChecked is taggedPassthrough with an optional admit step
// that runs on the scanned body, may return a wrapped writer and the request
// with values added to its context, and answers the request itself when it
// returns false.
func taggedPassthroughChecked(deps HandlerDeps, routeLabel string, admit func(http.ResponseWriter, *http.Request) (http.ResponseWriter, *http.Request, bool)) http.HandlerFunc {
	rp := New(deps.Deps)
	inner := func(w http.ResponseWriter, r *http.Request) {
		if !stripTagsOrReject(w, r, routeLabel) {
			return
		}
		if admit != nil {
			var ok bool
			if w, r, ok = admit(w, r); !ok {
				return
			}
		}
		metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), "forwarded")
		rp.ServeHTTP(w, prepareModelList(r))
	}
	return observeDuration(routeLabel, inner)
}

// stripTagsOrReject runs stripBodyTags and renders its 400/413 on failure
// (false: the request was answered and must not be forwarded).
func stripTagsOrReject(w http.ResponseWriter, r *http.Request, routeLabel string) bool {
	err := stripBodyTags(r)
	if err == nil {
		return true
	}
	reqID := middleware.RequestIDFromCtx(r.Context())
	switch {
	case errors.Is(err, errBodyTooLarge):
		metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), "request_too_large")
		render.Error(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body too large", reqID)
	case errors.Is(err, errClientTags):
		metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), "client_tags_not_allowed")
		render.Error(w, http.StatusBadRequest, "client_tags_not_allowed",
			"budget tags and metadata cannot be sent in form bodies through ACH", reqID)
	case errors.Is(err, errClientParam):
		metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), "client_param_not_allowed")
		render.Error(w, http.StatusBadRequest, "client_param_not_allowed",
			"this request parameter cannot be set through ACH", reqID)
	default:
		metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), "invalid_request")
		render.Error(w, http.StatusBadRequest, "invalid_request", "request body is not valid", reqID)
	}
	return false
}

// HandlerModelInfo returns the GET /v2/model/info proxy handler — the one
// route outside the four families (D-18 exception): ach-agent's
// litellm_usage cost source reads model prices there with its ek_. Same
// shape as /v1: credential required upstream of here, no precheck, no JWT.
// LiteLLM has no row for a model-group alias; prepareModelInfo fills that gap.
func HandlerModelInfo(deps HandlerDeps) http.HandlerFunc {
	next := taggedPassthrough(deps, "/v2/model/info")
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, prepareModelInfo(r, deps.Deps.Caps))
	}
}

// HandlerV1 returns the /v1/* proxy handler. No precheck, no JWT — LiteLLM
// handles model-level auth via the shared key + key_id headers. A request
// for a chatgpt model carries the caller's ChatGPT login (admitChatGPT).
//
// A WebSocket on /v1/responses gets 426: LiteLLM's WebSocket auth reads only
// Authorization, which carries a ChatGPT login for chatgpt models, and its
// frames would skip the body checks above. 426 makes Codex use HTTPS at once
// instead of retrying.
//
// LiteLLM's /v1/a2a/* is 404: an agent's one entry is /a2a/{name}, where the
// precheck and the identity JWT apply.
func HandlerV1(deps HandlerDeps) http.HandlerFunc {
	next := taggedPassthroughChecked(deps, "/v1", func(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request, bool) {
		w, ok := admitModelQuota(w, r, deps)
		if ok {
			r, ok = admitChatGPT(w, r, deps)
		}
		return w, r, ok
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/a2a" || strings.HasPrefix(r.URL.Path, "/v1/a2a/") {
			metrics.IncRequests("/v1", keyTypeFor(r.Context()), "route_not_allowed")
			render.Error(w, http.StatusNotFound, "route_not_allowed",
				"this route is not available through ACH", middleware.RequestIDFromCtx(r.Context()))
			return
		}
		if r.URL.Path == "/v1/responses" && hasUpgradeToken(r.Header["Connection"]) {
			metrics.IncRequests("/v1", keyTypeFor(r.Context()), "websocket_not_supported")
			render.Error(w, http.StatusUpgradeRequired, "websocket_not_supported",
				"the Responses API is served over HTTPS only through ACH", middleware.RequestIDFromCtx(r.Context()))
			return
		}
		next(w, r)
	}
}

// HandlerGemini mirrors HandlerV1 for /gemini/*.
//
// Only the model routes in geminiPathModel pass (404 route_not_allowed
// otherwise), and a POST body must be JSON and name no model but the path's
// (400 model_mismatch), checked on the body the tag scan already buffered.
func HandlerGemini(deps HandlerDeps) http.HandlerFunc {
	next := taggedPassthroughChecked(deps, "/gemini", func(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request, bool) {
		model, _ := geminiPathModel(r, deps.Deps.GeminiStripModelPrefixes)
		if r.Method != http.MethodPost || r.GetBody == nil {
			return w, r, true
		}
		rc, _ := r.GetBody()
		body, err := io.ReadAll(rc)
		if err == nil && bodyModelMatches(r, body, model, deps.Deps.GeminiStripModelPrefixes) {
			return w, r, true
		}
		metrics.IncRequests("/gemini", keyTypeFor(r.Context()), "model_mismatch")
		render.Error(w, http.StatusBadRequest, "model_mismatch",
			"the body model must name the model in the path", middleware.RequestIDFromCtx(r.Context()))
		return w, r, false
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := geminiPathModel(r, deps.Deps.GeminiStripModelPrefixes); !ok {
			metrics.IncRequests("/gemini", keyTypeFor(r.Context()), "route_not_allowed")
			render.Error(w, http.StatusNotFound, "route_not_allowed",
				"this route is not available through ACH", middleware.RequestIDFromCtx(r.Context()))
			return
		}
		next(w, r)
	}
}

// HandlerMCP returns the /mcp/{name}/* handler — runs precheck.CheckMCP,
// optional BIP lookup + JWT attach, then proxies. See FWD-03, FWD-05,
// FWD-07.
func HandlerMCP(deps HandlerDeps) http.HandlerFunc {
	return handlerNamed(deps, "MCPServer", precheck.CheckMCP, "mcp:", "/mcp", false, deps.MCPShareSecret)
}

// HandlerA2A returns the /a2a/{name}/* handler. Same shape as HandlerMCP
// but consults Environment.spec.runtime.a2aAgents and emits "a2a:<name>"
// as the JWT audience.
func HandlerA2A(deps HandlerDeps) http.HandlerFunc {
	return handlerNamed(deps, "A2AAgent", precheck.CheckA2A, "a2a:", "/a2a", true, nil)
}

type keptCredentialKey struct{}

// KeepCredential stores the named request headers in the context for
// HandlerA2AMCP. It runs before Authn, which deletes the credential it reads
// (D-19); the stored copy only ever goes back to this forwarder.
func KeepCredential(names []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cred := map[string]string{}
			for _, n := range names {
				if v := r.Header.Get(n); v != "" {
					cred[n] = v
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keptCredentialKey{}, cred)))
		})
	}
}

func keptCredential(ctx context.Context) map[string]string {
	cred, _ := ctx.Value(keptCredentialKey{}).(map[string]string)
	return cred
}

// HandlerA2AMCP returns the /a2a/{name}/mcp handler: the agent's MCP face
// (package a2amcp). An ACH caller is prechecked like /a2a/{name}; the tool
// then calls this forwarder's own /a2a/{name} at selfURL with the credential
// KeepCredential stored, so the JWT, budget tags and LiteLLM key come from
// that route. A caller with no ACH identity is not prechecked, as on
// /a2a/{name}.
func HandlerA2AMCP(deps HandlerDeps, selfURL string) http.HandlerFunc {
	bridge := a2amcp.Handler(func(r *http.Request) (string, string) {
		name := chi.URLParam(r, "name")
		return name, selfURL + "/a2a/" + url.PathEscape(name)
	}, keptCredential)
	return func(w http.ResponseWriter, r *http.Request) {
		if kc, ok := middleware.KeyContextFromCtx(r.Context()); ok {
			if _, ok := precheckOrReject(w, r, deps, precheck.CheckA2A, kc, chi.URLParam(r, "name"), "/a2a"); !ok {
				return
			}
		}
		bridge.ServeHTTP(w, r)
	}
}

// precheckOrReject runs check for an ACH caller and, on failure, writes the
// precheck envelope (Hub §15.5) and reports false.
func precheckOrReject(w http.ResponseWriter, r *http.Request, deps HandlerDeps, check precheckFunc,
	kc middleware.KeyContext, name, routeLabel string) (precheck.Teams, bool) {
	teams, err := check(r.Context(), kc, name, deps.PrecheckDeps)
	if err == nil {
		return teams, true
	}
	outcome, status, code := classifyPrecheckErr(err)
	metrics.IncRequests(routeLabel, keyTypeFor(r.Context()), outcome)
	if errors.Is(err, precheck.ErrLiteLLMUnreachable) {
		metrics.IncLiteLLMUnreachable()
	}
	render.Error(w, status, code, codeMessage(code), middleware.RequestIDFromCtx(r.Context()))
	return precheck.Teams{}, false
}

type precheckFunc func(ctx context.Context, kc middleware.KeyContext, name string, deps precheck.Deps) (precheck.Teams, error)

func handlerNamed(deps HandlerDeps, kind string, check precheckFunc, audPrefix, routeLabel string, stripTags bool, keyShareSecret []byte) http.HandlerFunc {
	rp := New(deps.Deps)
	inner := func(w http.ResponseWriter, r *http.Request) {
		// /a2a: LiteLLM merges JSON-RPC body (and params.*) tags like /v1's.
		if stripTags && !stripTagsOrReject(w, r, routeLabel) {
			return
		}
		name := chi.URLParam(r, "name")
		reqID := middleware.RequestIDFromCtx(r.Context())
		keyTypeLabel := keyTypeFor(r.Context())

		// 0. No ACH identity — a raw LiteLLM key, or a credential ACH does
		//    not read (a foreign Authorization): no precheck, no per-target
		//    JWT. LiteLLM decides; the backend's own requirements are the
		//    backend's business.
		kc, ok := middleware.KeyContextFromCtx(r.Context())
		if !ok {
			metrics.IncRequests(routeLabel, keyTypeLabel, "forwarded")
			rp.ServeHTTP(w, r)
			return
		}

		// 1. Precheck — §5.1 step-4. Its team sets become the JWT "groups"
		//    and, when the policy asks, "teams" claims at the mint below.
		teams, ok := precheckOrReject(w, r, deps, check, kc, name, routeLabel)
		if !ok {
			return
		}
		if w, ok = admitTargetQuota(w, r, deps, kc, kind, name, routeLabel); !ok {
			return
		}

		// 2. BIP resolve. BIPResolver.Resolve returns nil for no-policy
		//    AND for explicit opt-out (winner.ForwardIdentityJWT == false);
		//    both collapse to "no_policy" at the metrics layer per
		//    CONTEXT D-Discretion. The cache itself reads from Postgres
		//    (internal/forwarder/bipcache, issue #34 C1).
		winner := deps.BIPResolver.Resolve(kind, name)
		if winner == nil {
			// An ek_ reaches a backend with its JWT or with nothing: a client
			// Authorization never travels with an agent key.
			if kc.KeyType == keys.PrefixEk {
				r.Header.Del("Authorization")
			}
			metrics.IncJWTSuppressed(kind, "no_policy")
			metrics.IncRequests(routeLabel, keyTypeLabel, "forwarded")
			if deps.Deps.Logger != nil {
				deps.Deps.Logger.Debug("forwarder: no backend identity policy; forwarding without JWT",
					"kind", kind,
					"target", name,
					"request_id", reqID,
				)
			}
			rp.ServeHTTP(w, r)
			return
		}

		// 3. Sign + stash for Director. An ek_ acts as its owner, so the only
		//    claim that tells it from the owner's pk_ is azp, for audit.
		var azp string
		if kc.KeyType == keys.PrefixEk {
			azp = "ek:" + kc.Environment
		}
		claims := jwt.Claims{
			Iss:    deps.BaseURL,
			Sub:    kc.OwnerEmail,
			Aud:    audPrefix + name,
			Email:  kc.OwnerEmail,
			Groups: filterShellTeams(teams.Granted),
			Azp:    azp,
		}
		if winner.ForwardTeams {
			claims.Teams = filterShellTeams(teams.Caller)
		}
		if len(keyShareSecret) > 0 {
			claims.KeyShare = jwt.KeyShare(keyShareSecret, claims.Aud, claims.Sub)
		}
		token, err := deps.Signer.Sign(r.Context(), claims)
		if err != nil {
			metrics.IncJWTSuppressed(kind, "signing_failure")
			metrics.IncRequests(routeLabel, keyTypeLabel, "internal_error")
			render.Error(w, http.StatusInternalServerError, "internal_error", "jwt sign failed", reqID)
			return
		}
		metrics.IncJWTSigned(kind)
		metrics.IncRequests(routeLabel, keyTypeLabel, "forwarded")
		if deps.Deps.Logger != nil {
			// BFI event: the forwarder minted + is attaching the ACH identity
			// JWT for this backend. Info-level (a meaningful trust-path event,
			// same verbosity as the per-request AccessLog) so operators can
			// confirm identity forwarding without raising the log level.
			deps.Deps.Logger.Info("forwarder: backend identity forwarded (JWT minted)",
				"kind", kind,
				"target", name,
				"aud", audPrefix+name,
				"owner", kc.OwnerEmail,
				"request_id", reqID,
			)
		}

		// 4. Hand off — Director reads jwtCtxKey and writes Authorization
		//    AFTER stripAndRewrite (jwt-LAST ordering, D-05).
		r = r.WithContext(WithJWT(r.Context(), token))
		rp.ServeHTTP(w, r)
	}
	return observeDuration(routeLabel, inner)
}

// Precheck outcome / envelope-code constants per Hub §15.5.
const (
	outcomeUnauthorizedResource = "unauthorized_resource"
	outcomeUnauthorizedTeam     = "unauthorized_team"
	outcomeLitellmUnreachable   = "litellm_unreachable"
	outcomeInvalidKeyType       = "invalid_key_type"
	outcomeInternalError        = "internal_error"
)

// precheckOutcomes binds each precheck outcome to its HTTP status + stable
// message (Hub §15.5). Keyed by the outcome* constants so the taxonomy
// lives in ONE place — classifyPrecheckErr and codeMessage both read it.
var precheckOutcomes = map[string]struct {
	status int
	msg    string
}{
	outcomeUnauthorizedResource: {http.StatusForbidden, "name not authorized for bound environment"},
	outcomeUnauthorizedTeam:     {http.StatusForbidden, "caller's teams do not grant access to this resource"},
	outcomeLitellmUnreachable:   {http.StatusServiceUnavailable, "litellm reachability failure during teams resolve"},
	outcomeInvalidKeyType:       {http.StatusUnauthorized, "invalid or missing key type for this route"},
	outcomeInternalError:        {http.StatusInternalServerError, "internal error"},
}

// classifyPrecheckErr maps typed sentinels to outcome + HTTP status +
// envelope code per Hub §15.5. code is identical to outcome (the
// outcome constant doubles as the envelope code).
func classifyPrecheckErr(err error) (outcome string, status int, code string) {
	oc := outcomeInternalError
	switch {
	case errors.Is(err, precheck.ErrUnauthorizedResource):
		oc = outcomeUnauthorizedResource
	case errors.Is(err, precheck.ErrUnauthorizedTeam):
		oc = outcomeUnauthorizedTeam
	case errors.Is(err, precheck.ErrLiteLLMUnreachable):
		oc = outcomeLitellmUnreachable
	case errors.Is(err, precheck.ErrInvalidKeyType):
		oc = outcomeInvalidKeyType
	}
	return oc, precheckOutcomes[oc].status, oc
}

// codeMessage returns the stable human-readable message for an outcome
// code (Hub §15.5). Unknown codes return "". v1alpha1 ships English
// literals; localization is v1beta1.
func codeMessage(code string) string {
	return precheckOutcomes[code].msg
}

// statusRecorder captures the first WriteHeader for the duration metric.
// Unwrap keeps http.ResponseController (and ReverseProxy's flush path)
// working through the wrapper — same pattern as the platformapi
// statusCapturingWriter.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// statusClass buckets a status code into the §18.5 status_class enum.
// An implicit 200 (handler never called WriteHeader) counts as 2xx.
func statusClass(code int) string {
	if code == 0 {
		code = http.StatusOK
	}
	return strconv.Itoa(code/100) + "xx"
}

// observeDuration wraps h, emitting
// ach_forwarder_request_duration_seconds{route, key_type, status_class}
// per Hub §18.5 once the response completes.
func observeDuration(routeLabel string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		h(rec, r)
		metrics.ObserveRequestDuration(routeLabel, keyTypeFor(r.Context()),
			statusClass(rec.status), time.Since(start).Seconds())
	}
}
