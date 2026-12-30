// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/jwt"
)

type deviceAuthzBody struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Complete        string `json:"verification_uri_complete"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

func startDevice(t *testing.T, f *asFixture, cid string, resource ...string) deviceAuthzBody {
	t.Helper()
	form := url.Values{"client_id": {cid}, "resource": resource}
	w := f.do(t, "POST", "/platform/oauth/device_authorization", form.Encode(), formHdr)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("device_authorization: %d %s", w.Code, w.Body)
	}
	var b deviceAuthzBody
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	return b
}

func deviceTokenForm(cid, deviceCode string) string {
	return url.Values{"grant_type": {deviceGrantType}, "device_code": {deviceCode}, "client_id": {cid}}.Encode()
}

// confirmCode drives the verification page: POST the code, expect the Dex
// redirect, return the pending state + binding cookie like startAuthorize.
func confirmCode(t *testing.T, f *asFixture, userCode string) (state string, cookie map[string]string) {
	t.Helper()
	w := f.do(t, "POST", "/platform/oauth/device", "user_code="+url.QueryEscape(userCode), sameOriginForm)
	if w.Code != 302 {
		t.Fatalf("confirm %q: %d %s", userCode, w.Code, w.Body)
	}
	state = strings.TrimPrefix(w.Header().Get("Location"), "http://dex.test/auth?state=")
	cs := w.Result().Cookies()
	if len(cs) != 1 || cs[0].Name != "__Host-ach_oauth_"+state {
		t.Fatalf("binding cookie: %+v", cs)
	}
	return state, map[string]string{"Cookie": cs[0].Name + "=" + cs[0].Value}
}

func TestDeviceGrant_EndToEnd(t *testing.T) {
	f := withFakeDex(newAS(t), "U@X.com")
	pks := installFakePKs(f)
	cid := registerClient(t, f)

	b := startDevice(t, f, cid)
	if b.VerificationURI != "https://ach.test/platform/oauth/device" || b.Complete != b.VerificationURI+"?user_code="+b.UserCode ||
		b.ExpiresIn != 600 || b.Interval != 5 || len(b.UserCode) != 9 || b.UserCode[4] != '-' {
		t.Fatalf("body: %+v", b)
	}

	// GET renders the form with the code prefilled — nothing happens yet.
	w := f.do(t, "GET", "/platform/oauth/device?user_code="+b.UserCode, nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `value="`+b.UserCode+`"`) || !strings.Contains(w.Body.String(), "Confirm") {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}

	// The CLI polls before the user is done.
	w = f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, b.DeviceCode), formHdr)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "authorization_pending") {
		t.Fatalf("before approval: %d %s", w.Code, w.Body)
	}

	// Lower-case, no dash: same code.
	state, cookie := confirmCode(t, f, strings.ToLower(strings.ReplaceAll(b.UserCode, "-", "")))
	w = f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Go back to where you started signing in") {
		t.Fatalf("callback: %d %s", w.Code, w.Body)
	}
	if cs := w.Result().Cookies(); len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Fatalf("binding cookie not cleared: %+v", cs)
	}
	// user_code index is gone: a second confirm of the same code fails.
	if w := f.do(t, "POST", "/platform/oauth/device", "user_code="+b.UserCode, sameOriginForm); w.Code != 200 || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("code reuse: %d %s", w.Code, w.Body)
	}

	w = f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, b.DeviceCode), formHdr)
	if w.Code != 200 {
		t.Fatalf("token: %d %s", w.Code, w.Body)
	}
	var tb tokenBody
	_ = json.Unmarshal(w.Body.Bytes(), &tb)
	if sub, err := f.deps.Signer.Verify(tb.AccessToken, "https://ach.test", "ach"); err != nil || sub != "u@x.com" || tb.RefreshToken == "" {
		t.Fatalf("sub=%q err=%v body=%+v", sub, err, tb)
	}
	if pks.minted != 1 {
		t.Fatalf("oauth pk_ row: minted=%d", pks.minted)
	}
	// single redemption
	if w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, b.DeviceCode), formHdr); w.Code != 400 || !strings.Contains(w.Body.String(), "expired_token") {
		t.Fatalf("replay: %d %s", w.Code, w.Body)
	}
}

// sameOriginForm is what a browser sends when the verification page's own
// form is submitted: a form POST always carries Origin.
var sameOriginForm = map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://ach.test"}

// TestDevicePage_RefusesACrossSiteConfirmation is the RFC 8628 §5.4 remote
// phishing regression: an attacker's page auto-submits the user_code of
// THEIR device to /oauth/device; the victim's browser must not be walked
// into Dex — no cookie, no redirect, the code stays pending.
func TestDevicePage_RefusesACrossSiteConfirmation(t *testing.T) {
	f := withFakeDex(newAS(t), "u@x.com")
	d := startDevice(t, f, registerClient(t, f))
	body := "user_code=" + url.QueryEscape(d.UserCode)
	for name, hdr := range map[string]map[string]string{
		"no origin":       formHdr,
		"foreign origin":  {"Content-Type": "application/x-www-form-urlencoded", "Origin": "https://evil.test"},
		"foreign referer": {"Content-Type": "application/x-www-form-urlencoded", "Referer": "https://evil.test/x"},
	} {
		w := f.do(t, "POST", "/platform/oauth/device", body, hdr)
		if w.Code != 403 || w.Header().Get("Location") != "" || len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s: %d loc=%q cookies=%d", name, w.Code, w.Header().Get("Location"), len(w.Result().Cookies()))
		}
	}
	var deviceCode string
	if ok, _ := f.store.Get(context.Background(), "device_user", d.UserCode, &deviceCode); !ok {
		t.Fatal("user_code index must survive a refused confirmation")
	}
	// Referer alone (no Origin) from our own page is accepted.
	if w := f.do(t, "POST", "/platform/oauth/device", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Referer": "https://ach.test/platform/oauth/device"}); w.Code != 302 {
		t.Fatalf("same-origin referer: %d %s", w.Code, w.Body)
	}
}

func TestDeviceGrant_Rejects(t *testing.T) {
	f := withFakeDex(newAS(t), "u@x.com")
	installFakePKs(f)
	a, b := registerClient(t, f), registerClient(t, f)

	if w := f.do(t, "POST", "/platform/oauth/device_authorization", "client_id=", formHdr); w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_request") {
		t.Fatalf("empty client_id: %d %s", w.Code, w.Body)
	}
	// /register stores nothing: a client_id it never issued, or one issued
	// before the store was lost, starts a device grant all the same.
	if w := f.do(t, "POST", "/platform/oauth/device_authorization", "client_id=never-registered", formHdr); w.Code != 200 || !strings.Contains(w.Body.String(), "device_code") {
		t.Fatalf("unregistered client: %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "POST", "/platform/oauth/device", "user_code=ZZZZ-ZZZZ", sameOriginForm); w.Code != 200 || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("unknown code: %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(a, "never-issued"), formHdr); w.Code != 400 || !strings.Contains(w.Body.String(), "expired_token") {
		t.Fatalf("unknown device_code: %d %s", w.Code, w.Body)
	}

	// approved for a, redeemed by b
	d := startDevice(t, f, a)
	state, cookie := confirmCode(t, f, d.UserCode)
	f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie)
	if w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(b, d.DeviceCode), formHdr); w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_grant") {
		t.Fatalf("other client: %d %s", w.Code, w.Body)
	}

	// denied at Dex
	d = startDevice(t, f, a)
	state, cookie = confirmCode(t, f, d.UserCode)
	if w := f.do(t, "GET", "/platform/oauth/as-callback?error=access_denied&state="+state, nil, cookie); w.Code != 200 || !strings.Contains(w.Body.String(), "cancelled") {
		t.Fatalf("denied callback: %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(a, d.DeviceCode), formHdr); w.Code != 400 || !strings.Contains(w.Body.String(), "access_denied") {
		t.Fatalf("denied token: %d %s", w.Code, w.Body)
	}
	var rec oauthDevice
	if ok, _ := f.store.Get(context.Background(), "device", d.DeviceCode, &rec); ok {
		t.Fatal("denied record must be gone after the client saw access_denied")
	}

	// the callback binding still applies to a device pending
	d = startDevice(t, f, a)
	state, _ = confirmCode(t, f, d.UserCode)
	if w := f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, nil); w.Code != 400 {
		t.Fatalf("no binding cookie: %d", w.Code)
	}
}

func TestNormalizeUserCode(t *testing.T) {
	for in, want := range map[string]string{
		"BCDF-GHJK": "BCDF-GHJK", "bcdfghjk": "BCDF-GHJK", " bcdf ghjk ": "BCDF-GHJK", "BCDF": "", "": "",
	} {
		if got := normalizeUserCode(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestDeviceMCPBrokerConsent(t *testing.T) {
	for _, outcome := range []string{"approved", "refused", "unverified", "expired"} {
		t.Run(outcome, func(t *testing.T) {
			f, broker := chainFixture(t, probeAuthRequired)
			if outcome == "unverified" {
				f.deps.Probe = func(context.Context, string, string, string) probeOutcome { return probeAuthRequired }
			}
			installFakePKs(f)
			cid := registerClient(t, f)
			device := startDevice(t, f, cid, f.deps.Issuer+"/mcp/demo")
			state, cookie := confirmCode(t, f, device.UserCode)
			w := f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie)
			loc := w.Header().Get("Location")
			if w.Code != http.StatusFound || !strings.HasPrefix(loc, broker.srv.URL+"/broker/authorize?") {
				t.Fatalf("Dex callback did not start broker consent: status %d", w.Code)
			}
			tokenForm := deviceTokenForm(cid, device.DeviceCode)
			w = f.do(t, "POST", "/platform/oauth/token", tokenForm, formHdr)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "authorization_pending") {
				t.Fatalf("poll before consent: %d", w.Code)
			}
			w = f.do(t, "POST", "/platform/oauth/device", "user_code="+device.UserCode, sameOriginForm)
			if w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "not found") {
				t.Fatal("another browser could confirm the same user code")
			}

			params := url.Values{"state": {mustQuery(t, loc, "state")}}
			ctx := context.Background()
			key := oauthKey("device", device.DeviceCode)
			switch outcome {
			case "refused":
				params.Set("error", "access_denied")
			case "expired":
				if err := f.store.Del(ctx, "device", device.DeviceCode); err != nil {
					t.Fatal(err)
				}
			case "approved":
				if err := f.store.RDB.Expire(ctx, key, time.Minute).Err(); err != nil {
					t.Fatal(err)
				}
			}
			w = f.do(t, "GET", "/platform/oauth/broker-callback?"+params.Encode(), nil, cookie)
			if w.Header().Get("Location") != "" {
				t.Fatal("device grant redirected to a client callback")
			}
			if outcome == "approved" {
				if w.Code != 200 || !strings.Contains(w.Body.String(), "Go back to where you started signing in") {
					t.Fatalf("completion: %d", w.Code)
				}
				if ttl := f.store.RDB.TTL(ctx, key).Val(); ttl <= 0 || ttl > time.Minute {
					t.Fatalf("device expiration changed: %v", ttl)
				}
			}
			w = f.do(t, "POST", "/platform/oauth/token", tokenForm, formHdr)
			if outcome == "approved" {
				if w.Code != 200 || !strings.Contains(w.Body.String(), "access_token") {
					t.Fatalf("poll after consent: %d", w.Code)
				}
				return
			}
			want := "access_denied"
			if outcome == "expired" {
				want = "expired_token"
			}
			if w.Code != 400 || !strings.Contains(w.Body.String(), want) {
				t.Fatalf("poll after %s: %d %s", outcome, w.Code, w.Body)
			}
		})
	}
}

func TestDeviceMCPConsentSetup(t *testing.T) {
	for _, outcome := range []string{"existing consent", "no broker policy", "unavailable broker", "unavailable policy", "unverified access"} {
		t.Run(outcome, func(t *testing.T) {
			f, broker := chainFixture(t, probeAuthRequired)
			switch outcome {
			case "existing consent":
				f.deps.Probe = func(context.Context, string, string, string) probeOutcome { return probeOK }
			case "no broker policy":
				f.deps.ConsentBIP = func(context.Context, string) (*db.BIPRow, error) { return nil, nil }
			case "unavailable broker":
				broker.srv.Close()
			case "unavailable policy":
				f.deps.ConsentBIP = func(context.Context, string) (*db.BIPRow, error) { return nil, errors.New("unavailable") }
			case "unverified access":
				f.deps.Probe = func(context.Context, string, string, string) probeOutcome { return probeOther }
			}
			installFakePKs(f)
			cid := registerClient(t, f)
			device := startDevice(t, f, cid, f.deps.Issuer+"/mcp/demo")
			state, cookie := confirmCode(t, f, device.UserCode)
			f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie)
			w := f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, device.DeviceCode), formHdr)
			if outcome == "existing consent" || outcome == "no broker policy" {
				if w.Code != 200 {
					t.Fatalf("poll: %d %s", w.Code, w.Body)
				}
			} else if w.Code != 400 || !strings.Contains(w.Body.String(), "access_denied") {
				t.Fatalf("poll for %s: %d", outcome, w.Code)
			}
		})
	}
}

func TestDeviceGrant_RefusesAnotherAccount(t *testing.T) {
	f := withFakeDex(newAS(t), "u@x.com")
	cid := registerClient(t, f)
	form := url.Values{"client_id": {cid}, "login_hint": {"agent@x.com"}}
	w := f.do(t, "POST", "/platform/oauth/device_authorization", form.Encode(), formHdr)
	var device deviceAuthzBody
	_ = json.Unmarshal(w.Body.Bytes(), &device)
	state, cookie := confirmCode(t, f, device.UserCode)
	w = f.do(t, "GET", "/platform/oauth/as-callback?code=dexcode&state="+state, nil, cookie)
	const want = "You are signed in as u@x.com, but this sign-in was started for agent@x.com."
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), want) {
		t.Fatalf("page: %d %s", w.Code, w.Body)
	}
	w = f.do(t, "POST", "/platform/oauth/token", deviceTokenForm(cid, device.DeviceCode), formHdr)
	var body struct {
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"access_denied"`) || !strings.HasPrefix(body.ErrorDescription, want) {
		t.Fatalf("poll: %d %s", w.Code, w.Body)
	}
}

// The page a terminal sign-in ends on is the AS's own, at the address its
// metadata names.
func TestSignedInPage(t *testing.T) {
	f := newAS(t)
	if uri := jwt.ASMetadata("https://ach.test")["signed_in_uri"]; uri != "https://ach.test/platform/oauth/signed-in" {
		t.Fatalf("signed_in_uri = %v", uri)
	}
	w := f.do(t, "GET", "/platform/oauth/signed-in", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Signed in to ACH") || !strings.Contains(w.Body.String(), "Go back to where you started signing in") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
