// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
)

// RFC 8628 Device Authorization Grant — the headless login (an SSH host
// with no browser): the CLI shows a code, the user enters it in a browser
// anywhere, Dex logs them in through the same as-callback leg the
// authorization-code flow uses, and the CLI polls /token for the same JWT +
// refresh pair every other grant issues.
const (
	deviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"
	deviceTTL       = 10 * time.Minute
	deviceInterval  = 5 * time.Second

	deviceStatusPending  = "pending"
	deviceStatusApproved = "approved"
	deviceStatusDenied   = "denied"
)

// userCodeAlphabet: 20 symbols with no look-alikes (no vowels, no 0/O, 1/I).
// 8 symbols ≈ 34.6 bits inside a 10-minute window.
const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

// oauthDevice is one device authorization, keyed by device_code. The
// user_code → device_code index lives under "device_user".
type oauthDevice struct {
	ClientID string `json:"client_id"`
	UserCode string `json:"user_code"`
	Status   string `json:"status"`
	MCPKey   string `json:"mcp_key,omitempty"`
	// LoginHint: see oauthPending.LoginHint.
	LoginHint string `json:"login_hint,omitempty"`
	// Reason says why a denied authorization was refused; /token returns
	// it as error_description.
	Reason string `json:"reason,omitempty"`
	oauthUser
}

func newUserCode() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	out := make([]byte, 0, 9)
	for i, x := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, userCodeAlphabet[int(x)%len(userCodeAlphabet)])
	}
	return string(out), nil
}

// normalizeUserCode: what the user typed → the stored form (upper-case,
// one dash). Lets "bcdfghjk" and "BCDF GHJK" both match.
func normalizeUserCode(raw string) string {
	s := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(raw)))
	if len(s) != 8 {
		return ""
	}
	return s[:4] + "-" + s[4:]
}

func (d OAuthDeps) deviceAuthorization(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "form body required")
		return
	}
	clientID := r.PostForm.Get("client_id")
	if clientID == "" {
		oauthError(w, 400, "invalid_request", "client_id required")
		return
	}
	deviceCode, err := NewSessionID()
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	userCode, err := newUserCode()
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	rec := oauthDevice{ClientID: clientID, UserCode: userCode, Status: deviceStatusPending,
		MCPKey: mcpKeyFromResource(r.PostForm["resource"], d.Issuer), LoginHint: normalizeEmail(r.PostForm.Get("login_hint"))}
	if err := d.Store.Put(r.Context(), "device", deviceCode, rec, deviceTTL); err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	if err := d.Store.Put(r.Context(), "device_user", userCode, deviceCode, deviceTTL); err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	uri := strings.TrimRight(d.Issuer, "/") + "/platform/oauth/device"
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"device_code":               deviceCode,
		"user_code":                 userCode,
		"verification_uri":          uri,
		"verification_uri_complete": uri + "?user_code=" + userCode,
		"expires_in":                int(deviceTTL / time.Second),
		"interval":                  int(deviceInterval / time.Second),
	})
}

// devicePage is the verification page. GET renders the form with the code
// prefilled from ?user_code (verification_uri_complete); the user confirms
// it matches the terminal before anything happens — a forwarded link never
// approves on its own (RFC 8628 §5.4). POST looks the code up and parks a
// pending authorization exactly as /authorize does, then sends the browser
// to Dex.
func (d OAuthDeps) devicePage(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		d.renderDevicePage(w, r.URL.Query().Get("user_code"), "")
		return
	}
	// RFC 8628 §5.4: a cross-site form POST (attacker's page auto-submits
	// THEIR user_code) would otherwise walk a logged-in browser into Dex and
	// approve the attacker's device as the victim. Browsers send Origin on
	// every form POST; a missing header is refused too.
	if !sameOrigin(d.Issuer, r) {
		d.htmlError(w, 403, "this page only accepts its own form")
		return
	}
	if err := r.ParseForm(); err != nil {
		d.renderDevicePage(w, "", "form body required")
		return
	}
	// Before the code is claimed: while Dex does not answer, the same code
	// still works on the next try.
	pendingID, err := NewSessionID()
	if err != nil {
		d.htmlError(w, 500, "")
		return
	}
	dexVerifier := oauth2.GenerateVerifier()
	dexURL, err := d.dexLogin(pendingID, dexVerifier)
	if err != nil {
		d.htmlError(w, 503, dexDownMessage)
		return
	}
	userCode := normalizeUserCode(r.PostForm.Get("user_code"))
	var deviceCode string
	var rec oauthDevice
	ok := false
	if userCode != "" {
		// Claim the verification code for a single browser, including the broker hop.
		ok, err = d.Store.Take(r.Context(), "device_user", userCode, &deviceCode)
		if err == nil && ok {
			ok, err = d.Store.Get(r.Context(), "device", deviceCode, &rec)
		}
		if err != nil {
			d.htmlError(w, 500, "store unavailable")
			return
		}
	}
	if !ok {
		d.renderDevicePage(w, r.PostForm.Get("user_code"), "code not found or expired — check it where you started signing in")
		return
	}
	binding, err := NewSessionID()
	if err != nil {
		d.htmlError(w, 500, "")
		return
	}
	p := oauthPending{DeviceCode: deviceCode, ClientID: rec.ClientID, MCPKey: rec.MCPKey, LoginHint: rec.LoginHint, DexVerifier: dexVerifier, Binding: bindingHash(binding)}
	if err := d.Store.Put(r.Context(), "pending", pendingID, p, oauthPendingTTL); err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	http.SetCookie(w, bindingCookie(pendingID, binding, d.Auth.InsecureCookie, int(oauthPendingTTL.Seconds())))
	http.Redirect(w, r, dexURL, http.StatusFound)
}

// sameOrigin reports whether the request's Origin (or, absent that,
// Referer) names the issuer's scheme://host[:port].
func sameOrigin(issuer string, r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	if src == "" {
		return false
	}
	iu, err := url.Parse(issuer)
	if err != nil {
		return false
	}
	su, err := url.Parse(src)
	if err != nil {
		return false
	}
	return su.Scheme == iu.Scheme && su.Host == iu.Host
}

// deviceFinish records the decision for the polling client and completes the browser flow.
func (d OAuthDeps) deviceFinish(w http.ResponseWriter, r *http.Request, p oauthPending, pendingID string, status string, u oauthUser, reason string) {
	http.SetCookie(w, bindingCookie(pendingID, "", d.Auth.InsecureCookie, -1))
	var rec oauthDevice
	ok, err := d.Store.Get(r.Context(), "device", p.DeviceCode, &rec)
	if err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	if !ok || rec.Status != deviceStatusPending {
		d.htmlError(w, 400, "this device code has expired — start signing in again")
		return
	}
	rec.Status, rec.oauthUser, rec.Reason = status, u, reason
	ok, err = d.Store.PutIfExists(r.Context(), "device", p.DeviceCode, rec, redis.KeepTTL)
	if err != nil {
		d.htmlError(w, 500, "store unavailable")
		return
	}
	if !ok {
		d.htmlError(w, 400, "this device code has expired — start signing in again")
		return
	}
	d.Auth.Logger.Info("oauth: device authorization "+status, "client_id", rec.ClientID)
	if status == deviceStatusApproved {
		d.signedIn(w, r)
		return
	}
	if reason != "" {
		d.renderPage(w, http.StatusForbidden, page{Label: "REFUSED",
			Title: "Sign-in refused", Sub: reason, Error: true, Footer: "no credential was issued"})
		return
	}
	d.renderPage(w, http.StatusOK, page{Label: "CANCELLED",
		Title: "Sign-in cancelled", Sub: "Nothing was granted. You can close this tab.", Error: true, Footer: "no credential was issued"})
}

// deviceToken is the /token branch for grant_type=…:device_code.
func (d OAuthDeps) deviceToken(w http.ResponseWriter, r *http.Request, clientID string) {
	deviceCode := r.PostForm.Get("device_code")
	var rec oauthDevice
	ok, err := d.Store.Get(r.Context(), "device", deviceCode, &rec)
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	if !ok {
		oauthError(w, 400, "expired_token", "")
		return
	}
	if rec.ClientID != clientID {
		oauthError(w, 400, "invalid_grant", "")
		return
	}
	switch rec.Status {
	case deviceStatusPending:
		oauthError(w, 400, "authorization_pending", "")
		return
	case deviceStatusDenied:
		_ = d.Store.Del(r.Context(), "device", deviceCode)
		oauthError(w, 400, "access_denied", rec.Reason)
		return
	}
	// approved: single redemption
	if ok, err := d.Store.Take(r.Context(), "device", deviceCode, &rec); err != nil || !ok {
		oauthError(w, 400, "expired_token", "")
		return
	}
	d.issue(w, r, rec.oauthUser, clientID, "", oauthRefresh{})
}

// signedIn is the page a sign-in from a terminal ends on: the device grant
// renders it, and ach-cli sends the browser to it (signed_in_uri in the AS
// metadata) after its loopback redirect.
func (d OAuthDeps) signedIn(w http.ResponseWriter, _ *http.Request) {
	d.renderPage(w, http.StatusOK, page{Label: "SIGNED IN",
		Title: "Signed in to ACH", Sub: "Go back to where you started signing in — you can close this tab.", Footer: "you can close this tab"})
}

func (d OAuthDeps) renderDevicePage(w http.ResponseWriter, code, problem string) {
	d.renderPage(w, http.StatusOK, page{Label: "READY", Title: "Sign in to ACH",
		Sub: "Confirm this is the code you were given, then continue.", Form: true, Code: code,
		Problem: problem, Footer: fmt.Sprintf("the code expires in %d minutes", int(deviceTTL.Minutes()))})
}
