// SPDX-License-Identifier: Apache-2.0

package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/keys"
	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/platformapi/render"
)

// Credential slots, in precedence order (alitellm-auth authz/decide.go, the
// rules ACH mirrors): x-ach-key is ACH's own header (Hub §3); x-api-key is
// where the Anthropic SDK puts a key (Claude Code with ANTHROPIC_API_KEY or
// an apiKeyHelper); Authorization is consulted LAST and only consumed when
// it carries our JWT or a pk-/ek- key — otherwise it is the upstream
// provider's credential: it passes through untouched where
// AuthnOptions.AllowForeign is set (the forwarder) and is a 401 elsewhere. A pk-/ek- key is
// resolved in ANY slot, passthrough included: it never leaves ACH. Authn reads the slot
// once, resolves it, and DISCARDS it from r.Header before the inner handler
// runs (D-19 / T-03-05-02).
const (
	ModeResolve     = "resolve"
	ModePassthrough = "passthrough"

	authzHeader = "Authorization"
)

// CredentialHeader is one declared credential slot (chart forwarder.headers /
// platformApi.headers → ACH_CREDENTIAL_HEADERS): the header ACH reads and
// what it does with the value.
type CredentialHeader struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
}

// ParseCredentialHeaders decodes the JSON list. Names are lower-cased.
// "authorization" is never a slot: it is ACH's own OAuth bearer, handled by
// protocol, not by config.
func ParseCredentialHeaders(raw string) ([]CredentialHeader, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []CredentialHeader
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("credential headers: %w", err)
	}
	seen := map[string]bool{}
	for i := range out {
		out[i].Name = strings.ToLower(strings.TrimSpace(out[i].Name))
		switch {
		case out[i].Name == "":
			return nil, errors.New("credential headers: empty name")
		case out[i].Name == "authorization":
			return nil, errors.New("credential headers: authorization is not configurable")
		case out[i].Mode != ModeResolve && out[i].Mode != ModePassthrough:
			return nil, fmt.Errorf("credential headers: %s: mode must be resolve or passthrough", out[i].Name)
		case seen[out[i].Name]:
			return nil, fmt.Errorf("credential headers: %s listed twice", out[i].Name)
		}
		seen[out[i].Name] = true
	}
	return out, nil
}

// CookieAuth is the console's session adapter: an opaque cookie becomes the
// same KeyContext an OAuth bearer produces (the user's purpose='oauth'
// pk_ row), so no handler learns about cookies. platform-api only — the
// forwarder and content-service leave it nil.
type CookieAuth struct {
	Name   string
	Issuer string // ACH_BASE_URL — the Origin fallback of SameSite
	// Session maps the cookie value to the signed-in email; ok=false is an
	// unknown/expired session; err may wrap ErrTemporarilyUnavailable.
	Session func(ctx context.Context, sid string) (email string, ok bool, err error)
	PK      keystore.OAuthPKLookup
}

// AuthnOptions is per-service policy.
type AuthnOptions struct {
	// Challenge composes the WWW-Authenticate value for a 401 (the RFC 9728
	// resource_metadata pointer). nil → no header.
	Challenge func(r *http.Request) string
	// Headers are the declared credential slots, consulted in order; the
	// first one present decides.
	Headers []CredentialHeader
	// AllowForeign lets an Authorization that is not ACH's (LiteLLM's UI
	// bearer, a raw sk- key) through with no identity, for an upstream that
	// authenticates it: the forwarder. Unset, it is a 401.
	AllowForeign bool
	// Cookie, when set, also accepts the console session cookie (§5.3):
	// a request carrying BOTH the cookie and any API credential is
	// rejected, and cookie-authenticated mutations pass the D-28 SameSite
	// check.
	Cookie *CookieAuth
	// LoginURL is named in the 403 ach_login_required message (a trusted-IdP
	// token whose user has no live oauth pk_): the console at ACH_BASE_URL.
	LoginURL string
	// SSOAdmin, when set, reports whether a pk_ caller missing from the
	// admin allowlist is an admin through an SSO group.
	SSOAdmin func(ctx context.Context, email string) (bool, error)
}

// credential returns the first declared header present (value, header,
// mode). With none present, Authorization: Bearer is a resolve candidate
// ONLY when it is ours — JWS-shaped (ACH's OAuth token; the resolver's
// signature check decides) or a pk-/ek- key. Anything else in Authorization
// is not ours to judge: no candidate, and foreign=true (LiteLLM's UI bearer,
// a raw sk- key). Authn lets it through with no ACH identity and the header
// untouched only where AuthnOptions.AllowForeign says an upstream
// authenticates it.
//
// A pk-/ek- value is resolved whatever slot carries it, passthrough
// included: LiteLLM accepts only sk- keys, so forwarding one could never
// authenticate — it would only hand an ACH secret to the upstream. Resolving
// removes the header (D-19), so it never leaves ACH.
func credential(r *http.Request, headers []CredentialHeader) (value, from, mode string, foreign bool) {
	for _, h := range headers {
		if v := strings.TrimSpace(r.Header.Get(h.Name)); v != "" {
			if k := strings.TrimSpace(strings.TrimPrefix(v, "Bearer ")); isACHKey(k) {
				return k, h.Name, ModeResolve, false
			}
			return v, h.Name, h.Mode, false
		}
	}
	raw := strings.TrimSpace(r.Header.Get(authzHeader))
	if raw == "" {
		return "", "", "", false
	}
	tok := strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))
	if strings.HasPrefix(raw, "Bearer ") && (keys.LooksLikeJWS(tok) || isACHKey(tok)) {
		return tok, authzHeader, ModeResolve, false
	}
	return "", "", "", true
}

// isACHKey matches on the prefix alone, not keys.ClassifyBearer's full
// shape: a truncated or mistyped ek- must not leak either — it resolves to
// nothing and is a 401.
func isACHKey(v string) bool {
	return strings.HasPrefix(v, keys.PkBearerPrefix) || strings.HasPrefix(v, keys.EkBearerPrefix)
}

// requestIDPrefix is the namespace for server-generated request IDs.
// "req_" mirrors the bearer prefix grammar so log filters can grep
// uniformly across pkid_/ekid_/req_ identifiers.
const requestIDPrefix = "req_"

// newRequestID generates a fresh "req_<ulid-lowercase>" id. The ULID
// generator is monotonic within a millisecond, so concurrent requests
// receive strictly increasing IDs — useful for log correlation.
//
// Per T-03-05-06 RequestID NEVER preserves a caller-supplied
// X-Request-Id. ALWAYS server-generated.
func newRequestID() string {
	return requestIDPrefix + strings.ToLower(ulid.Make().String())
}

// RequestID is the outermost middleware (D-02 step 1). It generates a
// server-side "req_<ulid>" id, stores it in ctx (so RequestIDFromCtx
// can read it), and sets the X-Request-Id response header.
//
// Caller-supplied X-Request-Id values are IGNORED — defeats request-id
// injection attacks on log correlation (T-03-05-06).
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-Id", id)
		ctx := WithRequestID(r.Context(), id)
		// G20: capture forensics metadata once, at the outermost layer, so
		// every downstream EmitAudit attaches source.ip + source.user_agent.
		ctx = audit.WithRequestMeta(ctx, audit.RequestMeta{
			SourceIP:  ClientIP(r),
			UserAgent: r.Header.Get("User-Agent"),
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ClientIP returns the request's originating client address: the first
// X-Forwarded-For hop when present (the gateway/Ingress prepends it), else
// r.RemoteAddr. Used for the audit source.ip attribute (G20) and the key-exchange rate limit.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i >= 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	return r.RemoteAddr
}

// RecoverPanic wraps inner handlers so a panic becomes a 500
// internal_error response envelope + an audit emission. The panic value
// is sent to the operational logger; it NEVER appears in the response
// body (T-03-05-07).
//
// auditLog must be the *slog.Logger constructed by audit.NewLogger
// (audit=true predicate already attached).
func RecoverPanic(opLogger, auditLog *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					// http.ErrAbortHandler is the stdlib sentinel
					// httputil.ReverseProxy panics with to abort a streamed
					// (SSE/MCP) response — client disconnect or upstream close.
					// Re-panic so net/http closes the conn silently: it is NOT
					// an internal error, and rendering a 500 over an
					// already-started stream just yields a superfluous
					// WriteHeader. (net/http suppresses its stack trace.)
					if rec == http.ErrAbortHandler {
						panic(rec)
					}
					reqID := RequestIDFromCtx(r.Context())
					if opLogger != nil {
						opLogger.Error("platform-api: recovered from panic",
							"panic", rec,
							"method", r.Method,
							"path", r.URL.Path,
							"request_id", reqID,
						)
					}
					if auditLog != nil {
						audit.EmitAudit(r.Context(), auditLog, audit.Event{
							Action:    "platform.recover",
							Outcome:   audit.OutcomeInternalError,
							Actor:     ActorFromCtx(r.Context()),
							RequestID: reqID,
						})
					}
					render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "internal error", reqID)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// accessWriter wraps http.ResponseWriter so AccessLog can read, after the
// inner handler returns, the response status, the code of an error answer
// (render.Error) and the caller Authn resolved. Body bytes and headers are
// neither captured nor logged (FWD-11 analog).
type accessWriter struct {
	http.ResponseWriter
	status             int
	code, owner, keyID string
}

// ErrorCode implements render.ErrorCodeWriter.
func (s *accessWriter) ErrorCode(code string) { s.code = code }

type accessKey struct{}

// noteCaller puts the resolved caller on the request's access line.
func noteCaller(ctx context.Context, info *keystore.KeyInfo) {
	if s, ok := ctx.Value(accessKey{}).(*accessWriter); ok {
		s.owner, s.keyID = info.OwnerEmail, info.KeyID
	}
}

func (s *accessWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *accessWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the inner writer's Flush and
// Hijack: the forwarder's ReverseProxy streams SSE/MCP/A2A through them and
// hijacks the connection for a WebSocket upgrade.
func (s *accessWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// AccessLog logs one "<service>: access" line per request: {method, path,
// status, code, owner, key_id, user_agent, latency_ms, request_id}. code is
// the error code answered, owner and key_id the caller Authn resolved; each is
// empty when there is none. NEVER reads or logs the x-ach-key header, request
// body, or response body (T-03-05-01 / FWD-11 invariant).
//
// opLogger is the operational logger (NOT the audit logger). Pass nil
// to disable access logging — useful for test fixtures that capture
// output via a custom logger.
func AccessLog(opLogger *slog.Logger, service string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &accessWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), accessKey{}, sw)))
			if opLogger == nil {
				return
			}
			opLogger.Info(service+": access",
				"method", r.Method,
				"path", r.URL.Path,
				"status", sw.status,
				"code", sw.code,
				"owner", sw.owner,
				"key_id", sw.keyID,
				"user_agent", r.UserAgent(),
				"latency_ms", time.Since(start).Milliseconds(),
				"request_id", RequestIDFromCtx(r.Context()),
			)
		})
	}
}

// contentTypeJSONWriter sets the application/json Content-Type the
// first time WriteHeader runs, if and only if the inner handler has
// not already set Content-Type. This preserves SSO 302 redirects (which
// set Location and Content-Type: text/html) and Content-Type-aware
// success handlers.
type contentTypeJSONWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (c *contentTypeJSONWriter) WriteHeader(code int) {
	if !c.wroteHeader {
		if c.Header().Get("Content-Type") == "" {
			c.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		c.wroteHeader = true
	}
	c.ResponseWriter.WriteHeader(code)
}

// Unwrap lets render.NoteErrorCode reach the access log's writer.
func (c *contentTypeJSONWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *contentTypeJSONWriter) Write(b []byte) (int, error) {
	if !c.wroteHeader {
		if c.Header().Get("Content-Type") == "" {
			c.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		c.wroteHeader = true
	}
	return c.ResponseWriter.Write(b)
}

// ContentTypeJSON ensures every response carries
// Content-Type: application/json; charset=utf-8 unless the inner
// handler has already set Content-Type explicitly. Idempotent — does
// NOT overwrite caller-set Content-Type values.
func ContentTypeJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&contentTypeJSONWriter{ResponseWriter: w}, r)
	})
}

// SecurityHeaders sets the browser protections every response carries: no
// MIME sniffing, no framing (clickjacking of the console and the OAuth
// pages), and no Referer sent to another origin (OAuth URLs carry codes).
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// Authn is the load-bearing middleware. It reads the credential from the
// first declared slot present (opts.Headers, in order) and either:
//
//   - mode resolve: resolves it via the Resolver (pk_/ek_ or an OAuth JWS),
//     injects a populated KeyContext into ctx and discards that header
//     before invoking next.ServeHTTP (D-19); 401 when missing/invalid/expired,
//     plus the opts.Challenge WWW-Authenticate pointer when set; or
//   - mode passthrough: the backend's own key — no ACH identity
//     (RawLiteLLMKeyFromCtx), header kept; or
//   - no declared slot present: Authorization: Bearer is resolved only as
//     ACH's own OAuth token (JWS that verifies); anything else there is not
//     ours — with opts.AllowForeign forwarded untouched with no ACH identity
//     (the upstream decides), otherwise 401;
//   - nothing at all: 401 (+ Challenge). There is no anonymous pass-through
//     (the forwarder's catch-all is gone, D-18);
//   - opts.Cookie set and the console cookie present: the session resolves
//     to the user's oauth pk_ row (same KeyContext as a bearer); a cookie
//     plus any API credential is 400 ambiguous_credentials; a non-safe
//     method must pass SameSite (403 csrf_rejected otherwise).
//
// allowlist is the admin-email map (D-22 / BLK-02). pk_ callers whose
// OwnerEmail appears in the map, or for whom opts.SSOAdmin answers true,
// receive KeyContext.IsAdmin=true; ek_
// callers ALWAYS receive false (admin endpoints reject ek_ upstream
// regardless, but Authn enforces the contract uniformly).
//
// auditLog receives audit emissions on internal_error paths only (401
// rejections are operational signals, not audit-worthy events).
func Authn(resolver keystore.Resolver, allowlist map[string]struct{}, auditLog *slog.Logger, opts AuthnOptions) func(http.Handler) http.Handler {
	unauthorized := func(w http.ResponseWriter, r *http.Request, code, msg, reqID string) {
		if opts.Challenge != nil {
			w.Header().Set("WWW-Authenticate", opts.Challenge(r))
		}
		render.Error(w, http.StatusUnauthorized, code, msg, reqID)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			reqID := RequestIDFromCtx(ctx)

			// finish is the shared tail: admin flag, KeyContext, audit meta.
			finish := func(w http.ResponseWriter, r *http.Request, info *keystore.KeyInfo) {
				noteCaller(r.Context(), info)
				// BLK-02: admin status is decided here, on pk_ only: the
				// allowlist, then the SSO admin record.
				isAdmin := false
				if info.KeyType == keys.PrefixPk {
					_, isAdmin = allowlist[info.OwnerEmail]
					if !isAdmin && opts.SSOAdmin != nil {
						var err error
						if isAdmin, err = opts.SSOAdmin(r.Context(), info.OwnerEmail); err != nil {
							render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "internal error", RequestIDFromCtx(r.Context()))
							return
						}
					}
				}
				ctx := WithKeyContext(r.Context(), info, isAdmin)
				// G20: the key-bound Environment is the governance dimension for
				// audit; handlers that operate on a different env (hydrate's
				// requested env) override the typed Event field explicitly.
				if info.Environment != "" {
					ctx = audit.WithRequestMeta(ctx, audit.RequestMeta{Environment: info.Environment})
				}
				next.ServeHTTP(w, r.WithContext(ctx))
			}

			plaintext, from, mode, foreign := credential(r, opts.Headers)
			var sid string
			if opts.Cookie != nil {
				if c, err := r.Cookie(opts.Cookie.Name); err == nil && c.Value != "" {
					sid = c.Value
				}
			}
			if sid != "" {
				// A session AND an API credential: nobody meant that (§5.3).
				if plaintext != "" || foreign {
					render.Error(w, http.StatusBadRequest, "ambiguous_credentials", "present the console session or an API credential, not both", reqID)
					return
				}
				if !safeMethod(r.Method) && !SameSite(r, opts.Cookie.Issuer) {
					render.Error(w, http.StatusForbidden, "csrf_rejected", "cross-site request refused", reqID)
					return
				}
				email, ok, err := opts.Cookie.Session(ctx, sid)
				if errors.Is(err, ErrTemporarilyUnavailable) {
					render.Error(w, http.StatusServiceUnavailable, "temporarily_unavailable", "identity provider unreachable", reqID)
					return
				}
				if err != nil {
					render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "internal error", reqID)
					return
				}
				if !ok {
					unauthorized(w, r, "session_expired", "sign in again", reqID)
					return
				}
				row, err := opts.Cookie.PK(ctx, email)
				if err != nil {
					render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "internal error", reqID)
					return
				}
				if row == nil {
					unauthorized(w, r, audit.OutcomeExpiredOrRevoked, "key expired or revoked", reqID)
					return
				}
				finish(w, r, keystore.KeyInfoFromPK(row))
				return
			}
			if plaintext == "" {
				if foreign && opts.AllowForeign {
					next.ServeHTTP(w, r) // no identity: the upstream decides
					return
				}
				unauthorized(w, r, "missing_key", "Not authorized: present an API key or a bearer token", reqID)
				return
			}

			// passthrough: the backend's own key, no ACH identity. The header
			// stays (the backend may read it by that name); the proxy mirrors
			// it to x-litellm-api-key.
			if mode == ModePassthrough {
				next.ServeHTTP(w, r.WithContext(WithRawLiteLLMKey(ctx, plaintext)))
				return
			}

			info, err := resolver.Resolve(ctx, plaintext)
			switch {
			case errors.Is(err, keystore.ErrLoginRequired):
				render.Error(w, http.StatusForbidden, "ach_login_required",
					"Your ACH access has expired or was never set up. Sign in once at "+opts.LoginURL+" to renew it, then retry.", reqID)
				return
			case errors.Is(err, keystore.ErrSetupPending):
				w.Header().Set("Retry-After", "5")
				render.Error(w, http.StatusServiceUnavailable, "account_setup_pending",
					"Your ACH account is being set up. Try again in a few seconds.", reqID)
				return
			case errors.Is(err, keystore.ErrIdPUnreachable):
				render.Error(w, http.StatusServiceUnavailable, "idp_unreachable", "identity provider unreachable", reqID)
				return
			}
			if err != nil {
				if auditLog != nil {
					audit.EmitAudit(ctx, auditLog, audit.Event{
						Action:    "platform.authn",
						Outcome:   audit.OutcomeInternalError,
						Actor:     ActorFromCtx(ctx),
						RequestID: reqID,
					})
				}
				render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "internal error", reqID)
				return
			}
			if info == nil {
				// Revoked / expired / unknown / bad JWT — indistinguishable
				// per KEY-04 / KEY-06.
				unauthorized(w, r, audit.OutcomeExpiredOrRevoked, "key expired or revoked", reqID)
				return
			}

			// D-19: discard the presented credential BEFORE invoking inner.
			// Only the slot that carried it: any other header — including an
			// Authorization that is the upstream provider's own credential —
			// passes as it came.
			r.Header.Del(from)
			finish(w, r, info)
		})
	}
}
