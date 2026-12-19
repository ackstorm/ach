// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	oauthPendingTTL = 10 * time.Minute
	oauthCodeTTL    = 2 * time.Minute
	pkceS256        = "S256"
)

// oauthPending is an /authorize request parked while the browser is at Dex.
// Its id travels as Dex's `state`; the browser that started it is bound by
// a per-pending cookie (see bindingCookieName) whose SHA-256 is Binding.
// Per-pending names let two clients authorize concurrently in one browser.
//
// Without the binding, whoever completes the Dex login for a given `state`
// is the identity the code is minted for — an attacker could start
// /authorize for THEIR client, hand the Dex URL to a victim, and redeem the
// resulting code with their own PKCE verifier (login CSRF / code injection).
type oauthPending struct {
	ClientID      string `json:"client_id"`
	RedirectURI   string `json:"redirect_uri"`
	State         string `json:"state"`
	CodeChallenge string `json:"code_challenge"`
	DexVerifier   string `json:"dex_verifier"`
	Binding       string `json:"binding"` // hex(sha256(browser cookie value))
	MCPKey        string `json:"mcp_key,omitempty"`
	// LoginHint is the lower-cased account the client expects (OIDC
	// login_hint). It can only refuse a login whose Dex account differs,
	// never grant one.
	LoginHint string `json:"login_hint,omitempty"`
	// DeviceCode is set on a pending parked by the device verification page
	// (RFC 8628); it has no RedirectURI and no client PKCE — the outcome is
	// written to the device record for /token to pick up.
	DeviceCode string `json:"device_code,omitempty"`
	// Console marks a pending parked by the web console's login (D-27):
	// no client, no PKCE — the outcome is a cookie session, and
	// RedirectURI holds the local path to return to.
	Console bool `json:"console,omitempty"`
}

// bindingCookieName is the per-pending browser-binding cookie. __Host- on an
// https base (Path=/, Secure, no Domain, browser-enforced); the plain name on
// a plain-http base, like the SSO cookie (Deps.InsecureCookie). pendingID is
// base64url, so the name needs no escaping.
func bindingCookieName(pendingID string, insecure bool) string {
	if insecure {
		return "ach_oauth_" + pendingID
	}
	return "__Host-ach_oauth_" + pendingID
}

// bindingCookie builds the Set-Cookie for one pending authorization. Lax,
// not Strict: /as-callback is reached by a top-level GET redirected from
// Dex, which may live on another site; Lax still withholds the cookie from
// cross-site sub-requests and POSTs. maxAge<0 deletes it.
func bindingCookie(pendingID, value string, insecure bool, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     bindingCookieName(pendingID, insecure),
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   !insecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

func bindingHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// oauthUser is who Dex logged in: the lower-cased email and the LiteLLM
// user id from provisionUser.
type oauthUser struct {
	Sub    string `json:"sub"`
	UserID string `json:"user_id"`
	// Name is the IdP display name, shown by the console; empty when the
	// IdP sends none.
	Name string `json:"name,omitempty"`
	// SessionGen is the user's session generation when this login happened.
	// It rides every record that descends from the login: code, device,
	// refresh and console session. Absent reads as 0.
	SessionGen int64 `json:"session_gen,omitempty"`
}

// dexRefreshKind stores the user's Dex refresh token (offline_access) —
// ONE per user, keyed by email, shared by all their sessions, because Dex
// keeps one per (user, client) and a new login replaces it. It lives as
// long as ACH's own refresh window; idle that long, the user logs in again.
const dexRefreshKind = "dexrt"

// oauthCode is a single-use authorization code, bound to everything the
// token endpoint must re-check.
type oauthCode struct {
	oauthPending
	oauthUser
}

func clientRedirect(w http.ResponseWriter, r *http.Request, redirectURI string, params url.Values) {
	sep := "?"
	if strings.Contains(redirectURI, "?") {
		sep = "&"
	}
	http.Redirect(w, r, redirectURI+sep+params.Encode(), http.StatusFound)
}

func (d OAuthDeps) htmlError(w http.ResponseWriter, status int, msg string) {
	if msg == "" {
		msg = "internal error"
	}
	d.renderPage(w, status, page{Label: "FAILED", Cmd: "sign-in", Args: "--sso", Out: "error:", Title: "Authorization failed",
		Problem: msg, Error: true, Footer: "no credential was issued"})
}

//go:embed page.html
var pageHTML string

var pageTmpl = template.Must(template.New("page").Parse(pageHTML))

// page is one browser page of the AS (page.html); html/template escapes every
// field. Label is the footer status word; Cmd+Args+Out the decorative
// terminal transcript (Problem is appended to Out; without Cmd it is shown
// under the Form).
type page struct {
	Label, Cmd, Args, Out, Title, Sub, Code, Problem, Footer string
	// Done is a finished step, shown above Out.
	Done string
	// Refresh makes the page ask for its progress every that many seconds
	// (it reloads itself without JavaScript); 0 never. Waiting is the
	// Environments still missing when it was rendered.
	Refresh, Waiting int
	// Theme is the skin a browser with no stored choice gets; "" follows
	// its light/dark preference.
	Theme       string
	Form, Error bool
}

func (d OAuthDeps) renderPage(w http.ResponseWriter, status int, p page) {
	p.Theme = d.Auth.Theme
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, p)
}

func (d OAuthDeps) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	clientID := q.Get("client_id")
	if clientID == "" {
		d.htmlError(w, 400, "client_id required")
		return
	}
	// No client lookup (/register stores nothing): the redirect policy is the
	// check, so never bounce to an address it refuses.
	redirectURI := q.Get("redirect_uri")
	if !d.redirectAllowed(redirectURI) {
		d.htmlError(w, 400, "redirect_uri is not allowed")
		return
	}
	state := q.Get("state")
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != pkceS256 || q.Get("code_challenge") == "" {
		p := url.Values{"error": {"invalid_request"}, "error_description": {"response_type=code with PKCE S256 is required"}}
		if state != "" {
			p.Set("state", state)
		}
		clientRedirect(w, r, redirectURI, p)
		return
	}
	mcpKey := mcpKeyFromResource(q["resource"], d.Issuer)
	pendingID, err := NewSessionID()
	if err != nil {
		d.htmlError(w, 500, "")
		return
	}
	dexVerifier := oauth2.GenerateVerifier()
	binding, err := NewSessionID()
	if err != nil {
		d.htmlError(w, 500, "")
		return
	}
	dexURL, err := d.dexLogin(pendingID, dexVerifier)
	if err != nil {
		d.htmlError(w, 503, dexDownMessage)
		return
	}
	p := oauthPending{ClientID: clientID, RedirectURI: redirectURI, State: state,
		CodeChallenge: q.Get("code_challenge"), DexVerifier: dexVerifier, Binding: bindingHash(binding), MCPKey: mcpKey,
		LoginHint: normalizeEmail(q.Get("login_hint"))}
	if err := d.Store.Put(r.Context(), "pending", pendingID, p, oauthPendingTTL); err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	http.SetCookie(w, bindingCookie(pendingID, binding, d.Auth.InsecureCookie, int(oauthPendingTTL.Seconds())))
	http.Redirect(w, r, dexURL, http.StatusFound)
}

func (d OAuthDeps) asCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	pendingID := q.Get("state")
	var p oauthPending
	// Take first: the pending is burned whether or not the binding matches,
	// so a stolen Dex URL is spent by the first arrival either way.
	ok, err := d.Store.Take(r.Context(), "pending", pendingID, &p)
	if err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	if !ok {
		d.htmlError(w, 400, "no authorization request is pending — start again from your client")
		return
	}
	if !d.sameBrowser(w, r, p, pendingID, "as-callback") {
		return
	}
	if e := q.Get("error"); e != "" {
		if p.DeviceCode != "" {
			d.deviceFinish(w, r, p, pendingID, deviceStatusDenied, oauthUser{}, "")
			return
		}
		if p.Console {
			d.htmlError(w, 401, "the identity provider refused the login")
			return
		}
		pv := url.Values{"error": {"access_denied"}}
		if p.State != "" {
			pv.Set("state", p.State)
		}
		clientRedirect(w, r, p.RedirectURI, pv)
		return
	}
	email, name, groups, dexRefresh, err := d.dexExchange(r.Context(), q.Get("code"), p.DexVerifier)
	if err != nil || email == "" {
		d.Auth.Logger.Warn("oauth: dex callback failed", "err", err)
		d.htmlError(w, 400, "the identity provider did not complete the login")
		return
	}
	email = normalizeEmail(email)
	// One Dex refresh token per user, newest login wins — Dex itself keeps
	// one per (user, client) and replaces it on a new login, so a second
	// tool signing in must not strand the first tool's session. Stored
	// BEFORE provisioning: the exchange already killed the previous token
	// at Dex, so a LiteLLM failure here must not leave the dead one behind.
	if err := d.Store.Put(r.Context(), dexRefreshKind, email, dexRefresh, d.RefreshTTL); err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	if p.LoginHint != "" && p.LoginHint != email {
		d.Auth.Logger.Warn("oauth: signed-in account differs from login_hint", "client_id", p.ClientID, "user", email, "login_hint", p.LoginHint)
		d.refuse(w, r, p, pendingID, fmt.Sprintf("You are signed in as %s, but this sign-in was started for %s. "+
			"Sign out, or open the link in a private window and sign in as %s.", email, p.LoginHint, p.LoginHint))
		return
	}
	// The IdP accepted this login: lift an earlier refusal so the user's
	// ek_ keys resolve again.
	if err := d.idpRefusal(r.Context(), email, false); err != nil {
		d.Auth.Logger.Error("oauth: lifting the IdP refusal failed", "err", err)
		d.htmlError(w, 500, "store unavailable")
		return
	}
	gen, err := d.Store.SessionGen(r.Context(), email, d.sessionGenTTL())
	if err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	userID, err := d.provision(r.Context(), email, name, groups)
	if err != nil {
		_, status, msg := classifyProvisionError(err)
		d.Auth.Logger.Warn("oauth: user provisioning failed", "err", err)
		d.htmlError(w, status, msg)
		return
	}
	if err := d.recordSSOAdmin(r.Context(), email, groups); err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	u := oauthUser{Sub: email, UserID: userID, Name: name, SessionGen: gen}
	waiting, err := d.unattached(r.Context(), email)
	if err != nil {
		d.Auth.Logger.Warn("oauth: first sign-in setup failed", "sub", email, "err", err)
		d.htmlError(w, 503, "LiteLLM is unreachable; try again shortly")
		return
	}
	if len(waiting) > 0 {
		d.setupStart(w, r, p, pendingID, u)
		return
	}
	d.complete(w, r, p, pendingID, u)
}

// sameBrowser reports whether the request comes from the browser that started
// the authorization; it answers the request when it does not.
func (d OAuthDeps) sameBrowser(w http.ResponseWriter, r *http.Request, p oauthPending, pendingID, route string) bool {
	c, err := r.Cookie(bindingCookieName(pendingID, d.Auth.InsecureCookie))
	if err == nil && subtle.ConstantTimeCompare([]byte(bindingHash(c.Value)), []byte(p.Binding)) == 1 {
		return true
	}
	http.SetCookie(w, bindingCookie(pendingID, "", d.Auth.InsecureCookie, -1))
	d.Auth.Logger.Warn("oauth: "+route+" from a browser that did not start the authorization", "client_id", p.ClientID)
	d.htmlError(w, 400, "this browser did not start the authorization request — start again from your client")
	return false
}

// complete ends an authorization whose user is signed in and set up: the
// console session, the consent chain of an MCP server, or the code.
func (d OAuthDeps) complete(w http.ResponseWriter, r *http.Request, p oauthPending, pendingID string, u oauthUser) {
	if p.Console {
		d.consoleFinish(w, r, p, pendingID, u)
		return
	}
	if p.MCPKey != "" {
		bip, err := d.consentBIP(r.Context(), p.MCPKey)
		outcome := probeOK
		if err != nil {
			d.Auth.Logger.Warn("oauth: consent policy lookup failed", "err", err)
			outcome = probeOther
		} else if bip != nil {
			outcome = d.probe(r.Context(), u.Sub, u.UserID, p.MCPKey)
		}
		switch {
		case outcome == probeAuthRequired:
			d.chainStart(w, r, oauthChain{oauthPending: p, PendingID: pendingID, oauthUser: u, Broker: bip.ConsentBroker, Audience: bip.ConsentAudience})
			return
		case outcome == probeNoAccess:
			d.refuse(w, r, p, pendingID, fmt.Sprintf("%s has no access to the MCP server %s.", u.Sub, p.MCPKey))
			return
		case p.DeviceCode != "" && outcome != probeOK:
			d.deviceFinish(w, r, p, pendingID, deviceStatusDenied, oauthUser{}, "")
			return
		}
	}
	d.finish(w, r, p, pendingID, u)
}

// refuse ends an authorization without a code and says why: on the device
// page, on the console's error page, or to the client as access_denied with
// the reason as error_description.
func (d OAuthDeps) refuse(w http.ResponseWriter, r *http.Request, p oauthPending, pendingID, reason string) {
	if p.DeviceCode != "" {
		d.deviceFinish(w, r, p, pendingID, deviceStatusDenied, oauthUser{}, reason)
		return
	}
	http.SetCookie(w, bindingCookie(pendingID, "", d.Auth.InsecureCookie, -1))
	if p.Console {
		d.htmlError(w, http.StatusForbidden, reason)
		return
	}
	pv := url.Values{"error": {"access_denied"}, "error_description": {reason}}
	if p.State != "" {
		pv.Set("state", p.State)
	}
	clientRedirect(w, r, p.RedirectURI, pv)
}

func normalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

var mcpKeyRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func mcpKeyFromResource(resources []string, base string) string {
	prefix := strings.TrimRight(base, "/") + "/mcp/"
	for _, resource := range resources {
		if !strings.HasPrefix(resource, prefix) {
			continue
		}
		key, _, _ := strings.Cut(strings.TrimPrefix(resource, prefix), "/")
		if mcpKeyRe.MatchString(key) {
			return key
		}
	}
	return ""
}

// --- Dex leg: the real thing, behind the seams ------------------------------

func (d OAuthDeps) dexConfig() (*oauth2.Config, error) {
	cfg := *d.Auth.OAuth2Cfg // copy: only the redirect differs from the console's
	if d.Auth.DexEndpoint != nil {
		ep, err := d.Auth.DexEndpoint()
		if err != nil {
			return nil, err
		}
		cfg.Endpoint = ep
	}
	cfg.RedirectURL = strings.TrimRight(d.Issuer, "/") + "/platform/oauth/as-callback"
	// Explicit, because the go-oidc endpoint leaves it unset: x/oauth2 then
	// probes, and a refused token request is resent with the secret in the
	// body — the same Dex refresh token presented twice per failed refresh.
	cfg.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	return &cfg, nil
}

// dexDownMessage is what a login page says while Dex does not answer.
const dexDownMessage = "the identity provider is not answering; try again in a moment"

// dexLogin is the Dex address a login is sent to; it fails with
// ErrIdPUnreachable while Dex does not answer.
func (d OAuthDeps) dexLogin(state, verifier string) (string, error) {
	if d.DexLogin != nil {
		return d.DexLogin(state, verifier), nil
	}
	cfg, err := d.dexConfig()
	if err != nil {
		return "", err
	}
	return cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), nil
}

// dexExchange redeems the Dex code: the id_token names the user, and the
// refresh token (offline_access) is what every later ACH refresh hands back
// to Dex. A Dex that issues none (scope not granted, connector without
// refresh) fails the login here, loudly, instead of an hourly re-login.
func (d OAuthDeps) dexExchange(ctx context.Context, code, verifier string) (email, name string, groups []string, dexRefresh string, err error) {
	if d.DexExchange != nil {
		return d.DexExchange(ctx, code, verifier)
	}
	cfg, err := d.dexConfig()
	if err != nil {
		return "", "", nil, "", err
	}
	tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return "", "", nil, "", err
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" {
		return "", "", nil, "", errors.New("no id_token in the Dex response")
	}
	if tok.RefreshToken == "" {
		return "", "", nil, "", errors.New("no refresh_token in the Dex response (offline_access not granted)")
	}
	idt, err := d.Auth.IDTokenVerifier.Verify(ctx, rawID)
	if err != nil {
		return "", "", nil, "", err
	}
	var claims idTokenClaims
	if err := idt.Claims(&claims); err != nil {
		return "", "", nil, "", err
	}
	return claims.Email, strings.TrimSpace(claims.Name), claims.Groups, tok.RefreshToken, nil
}

// dexRefresh asks Dex — and through it the identity provider — whether
// the session still stands. Returns Dex's rotated refresh token and the
// `groups` claim of the refreshed id_token (Dex's Google connector re-reads
// the Directory API on every refresh). Once Dex answered, the token has
// rotated: an id_token that is missing or fails to verify yields nil
// groups, never an error — losing the rotated token would end every
// session of the user.
func (d OAuthDeps) dexRefresh(ctx context.Context, refresh string) (string, []string, error) {
	if d.DexRefresh != nil {
		return d.DexRefresh(ctx, refresh)
	}
	cfg, err := d.dexConfig()
	if err != nil {
		return "", nil, err
	}
	tok, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: refresh}).Token()
	if err != nil {
		return "", nil, err
	}
	rotated := tok.RefreshToken
	if rotated == "" {
		rotated = refresh
	}
	var claims idTokenClaims
	if rawID, _ := tok.Extra("id_token").(string); rawID != "" && d.Auth.IDTokenVerifier != nil {
		idt, verr := d.Auth.IDTokenVerifier.Verify(ctx, rawID)
		if verr == nil {
			verr = idt.Claims(&claims)
		}
		if verr != nil {
			d.Auth.Logger.Warn("oauth: refreshed id_token unusable; groups unknown", "err", verr)
		}
	}
	return rotated, claims.Groups, nil
}

// dexTokenRefused: Dex itself answered invalid_grant — the token is
// reused, expired or unknown, or the upstream IdP refused the user
// (dexUpstreamRejected). Any other refusal (a 400 from a proxy or WAF
// without Dex's error body, a 401 for a rotated client secret, 403/429,
// 404, 5xx) is our problem: retryable, never a verdict on the user.
func dexTokenRefused(err error) bool {
	var re *oauth2.RetrieveError
	return errors.As(err, &re) && re.ErrorCode == "invalid_grant"
}

// dexUncertain: Dex may have rotated the token without the answer reaching
// us — the connection failed or Dex answered 5xx. A 4xx is Dex refusing
// before it rotated.
func dexUncertain(err error) bool {
	var re *oauth2.RetrieveError
	return !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode >= http.StatusInternalServerError
}

// dexUpstreamRejection is the error_description Dex gives an invalid_grant
// when the upstream IdP refused the connector's refresh (dexidp/dex#5132):
// the user is gone at the IdP. Dex's other invalid_grant answers (a token
// reused or expired) are about the token, not the user.
const dexUpstreamRejection = "The upstream identity provider rejected the refresh token."

func dexUpstreamRejected(err error) bool {
	var re *oauth2.RetrieveError
	return errors.As(err, &re) && re.ErrorCode == "invalid_grant" && re.ErrorDescription == dexUpstreamRejection
}

func (d OAuthDeps) provision(ctx context.Context, email, name string, groups []string) (string, error) {
	if d.Provision != nil {
		return d.Provision(ctx, email, groups)
	}
	return provisionUser(ctx, d.Auth, email, name, groups)
}
