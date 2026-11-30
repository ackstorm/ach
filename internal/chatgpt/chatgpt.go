// SPDX-License-Identifier: Apache-2.0

// Package chatgpt speaks the ChatGPT subscription login that OpenAI's Codex
// CLI uses (openai/codex codex-rs/login): the device-code login, the code
// exchange and the refresh grant against auth.openai.com, and the claims of
// the access token. It holds no state; callers store the tokens.
//
// The endpoints are undocumented and can change without notice: they are
// copied from Codex, never from a published contract.
package chatgpt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// Issuer is OpenAI's auth server.
	Issuer = "https://auth.openai.com"
	// ClientID is the Codex CLI's OAuth client.
	ClientID = "app_EMoamEEZ73f0CkXaXp7hrann"

	deviceLoginTimeout = 15 * time.Minute // Codex gives up at the same point
	authClaim          = "https://api.openai.com/auth"
)

// ErrRefreshRejected means OpenAI refused the refresh token for good
// (expired, reused, revoked): only a new login recovers.
var ErrRefreshRejected = errors.New("chatgpt: refresh token rejected")

// Tokens is a login's token set.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

// Claims is what ACH reads from an access token.
type Claims struct {
	AccountID string
	Email     string // the ChatGPT account's, not necessarily the ACH user's
	Plan      string
	ExpiresAt time.Time
}

// ParseAccessToken reads the claims of a ChatGPT access token without
// verifying its signature: ACH only ever sends a token on behalf of the
// person who handed it over, and OpenAI verifies it on use.
func ParseAccessToken(token string) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("chatgpt: access token is not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return Claims{}, errors.New("chatgpt: access token payload is not base64url")
	}
	var p struct {
		Exp  int64 `json:"exp"`
		Auth *struct {
			AccountID string `json:"chatgpt_account_id"`
			Plan      string `json:"chatgpt_plan_type"`
		} `json:"https://api.openai.com/auth"`
		Profile struct {
			Email string `json:"email"`
		} `json:"https://api.openai.com/profile"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return Claims{}, errors.New("chatgpt: access token payload is not JSON")
	}
	if p.Auth == nil || p.Auth.AccountID == "" {
		return Claims{}, fmt.Errorf("chatgpt: access token has no %s chatgpt_account_id", authClaim)
	}
	if p.Exp == 0 {
		return Claims{}, errors.New("chatgpt: access token has no exp")
	}
	return Claims{AccountID: p.Auth.AccountID, Email: p.Profile.Email, Plan: p.Auth.Plan,
		ExpiresAt: time.Unix(p.Exp, 0).UTC()}, nil
}

// Client calls OpenAI's auth server. The zero value uses Issuer and
// http.DefaultClient.
type Client struct {
	HTTP   *http.Client
	Issuer string // tests point it at a fake
}

func (c Client) issuer() string {
	if c.Issuer != "" {
		return strings.TrimRight(c.Issuer, "/")
	}
	return Issuer
}

func (c Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// DeviceCode is a pending device login.
type DeviceCode struct {
	VerificationURL string
	UserCode        string
	deviceAuthID    string
	interval        time.Duration
}

// RequestDeviceCode starts a device login.
func (c Client) RequestDeviceCode(ctx context.Context) (DeviceCode, error) {
	var resp struct {
		DeviceAuthID string          `json:"device_auth_id"`
		UserCode     string          `json:"user_code"`
		UserCodeAlt  string          `json:"usercode"`
		Interval     json.RawMessage `json:"interval"`
	}
	status, err := c.postJSON(ctx, "/api/accounts/deviceauth/usercode", map[string]string{"client_id": ClientID}, &resp)
	if err != nil {
		return DeviceCode{}, err
	}
	if status != http.StatusOK {
		return DeviceCode{}, fmt.Errorf("chatgpt: device code request: HTTP %d", status)
	}
	code := resp.UserCode
	if code == "" {
		code = resp.UserCodeAlt
	}
	if resp.DeviceAuthID == "" || code == "" {
		return DeviceCode{}, errors.New("chatgpt: device code response is incomplete")
	}
	return DeviceCode{
		VerificationURL: c.issuer() + "/codex/device",
		UserCode:        code,
		deviceAuthID:    resp.DeviceAuthID,
		interval:        parseInterval(resp.Interval),
	}, nil
}

// parseInterval reads the poll interval OpenAI sends as a string ("5") or a
// number; anything else is 5 s.
func parseInterval(raw json.RawMessage) time.Duration {
	s := strings.Trim(string(raw), `" `)
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 5 * time.Second
}

// CompleteDeviceLogin polls until the user approves the code (at most 15
// minutes), then exchanges the authorization code for tokens.
func (c Client) CompleteDeviceLogin(ctx context.Context, dc DeviceCode) (Tokens, error) {
	ctx, cancel := context.WithTimeout(ctx, deviceLoginTimeout)
	defer cancel()
	var code struct {
		AuthorizationCode string `json:"authorization_code"`
		CodeVerifier      string `json:"code_verifier"`
	}
	for {
		status, err := c.postJSON(ctx, "/api/accounts/deviceauth/token",
			map[string]string{"device_auth_id": dc.deviceAuthID, "user_code": dc.UserCode}, &code)
		if err != nil {
			return Tokens{}, err
		}
		if status == http.StatusOK {
			break
		}
		if status != http.StatusForbidden && status != http.StatusNotFound { // both mean "not approved yet"
			return Tokens{}, fmt.Errorf("chatgpt: device login: HTTP %d", status)
		}
		select {
		case <-ctx.Done():
			return Tokens{}, errors.New("chatgpt: device login timed out")
		case <-time.After(dc.interval):
		}
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {ClientID},
		"code":          {code.AuthorizationCode},
		"redirect_uri":  {c.issuer() + "/deviceauth/callback"},
		"code_verifier": {code.CodeVerifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.issuer()+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t Tokens
	status, err := c.do(req, &t)
	if err != nil {
		return Tokens{}, err
	}
	if status != http.StatusOK || t.AccessToken == "" || t.RefreshToken == "" {
		return Tokens{}, fmt.Errorf("chatgpt: code exchange: HTTP %d", status)
	}
	return t, nil
}

// Refresh redeems a refresh token. OpenAI rotates it: the answer's refresh
// token replaces the old one, which is then spent; an answer without one
// keeps the old. A permanent refusal is ErrRefreshRejected; any other
// failure is transient.
func (c Client) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	var t Tokens
	var e refreshError
	body := map[string]string{"client_id": ClientID, "grant_type": "refresh_token", "refresh_token": refreshToken}
	buf, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.issuer()+"/oauth/token", bytes.NewReader(buf))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http().Do(req)
	if err != nil {
		return Tokens{}, fmt.Errorf("chatgpt: refresh: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Tokens{}, fmt.Errorf("chatgpt: refresh: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = json.Unmarshal(raw, &e)
		if permanentRefreshFailure(resp.StatusCode, e.code()) {
			return Tokens{}, fmt.Errorf("%w (HTTP %d %s)", ErrRefreshRejected, resp.StatusCode, e.code())
		}
		return Tokens{}, fmt.Errorf("chatgpt: refresh: HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, &t); err != nil || t.AccessToken == "" {
		return Tokens{}, errors.New("chatgpt: refresh: response has no access token")
	}
	if t.RefreshToken == "" {
		t.RefreshToken = refreshToken
	}
	return t, nil
}

// permanentRefreshFailure mirrors Codex's classification
// (codex-rs/login/src/auth/manager.rs request_chatgpt_token_refresh).
func permanentRefreshFailure(status int, code string) bool {
	switch strings.ToLower(code) {
	case "refresh_token_expired", "refresh_token_reused", "refresh_token_invalidated":
		return true
	}
	return status == http.StatusUnauthorized ||
		(status == http.StatusBadRequest && strings.EqualFold(code, "invalid_grant"))
}

// refreshError reads an error code sent as {"error":"x"},
// {"error":{"code":"x"}} or {"code":"x"}.
type refreshError struct {
	Error json.RawMessage `json:"error"`
	Code  string          `json:"code"`
}

func (e refreshError) code() string {
	var s string
	if json.Unmarshal(e.Error, &s) == nil && s != "" {
		return s
	}
	var o struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(e.Error, &o) == nil && o.Code != "" {
		return o.Code
	}
	return e.Code
}

func (c Client) postJSON(ctx context.Context, path string, body, out any) (int, error) {
	buf, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.issuer()+path, bytes.NewReader(buf))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}

// do sends req and decodes a 200 body into out; the status is returned
// either way. Error bodies are never surfaced: OpenAI may echo secrets.
func (c Client) do(req *http.Request, out any) (int, error) {
	resp, err := c.http().Do(req)
	if err != nil {
		return 0, fmt.Errorf("chatgpt: %s: %w", req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return resp.StatusCode, fmt.Errorf("chatgpt: %s: decode: %w", req.URL.Path, err)
	}
	return resp.StatusCode, nil
}
