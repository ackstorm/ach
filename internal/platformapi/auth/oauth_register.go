// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

// /register is anonymous DCR for public clients (RFC 7591). It checks the
// metadata and returns a fresh client_id but stores nothing: /authorize and
// /device_authorization never look a client up, so an id stays valid for
// good. The redirect policy (redirectAllowed) is checked again on every
// /authorize, and /token binds a code and a refresh token to the client_id
// that started the flow.
const (
	// A real registration is a few hundred bytes: ach-cli sends 113, the
	// OpenCode plugin 187.
	registerMaxBody       = 4 << 10
	registerMaxClientName = 256
)

func (d OAuthDeps) register(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, registerMaxBody)
	var body struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	// client_name is the caller's own text and a redirect can carry user data:
	// only the redirect's host is logged.
	refuse := func(status int, code, desc, redirect string) {
		host := ""
		if u, err := url.Parse(redirect); err == nil {
			host = u.Host
		}
		d.Auth.Logger.Info("oauth: registration refused", "code", code, "reason", desc,
			"redirect_host", host, "client_name", body.ClientName, "user_agent", r.UserAgent())
		oauthError(w, status, code, desc)
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			refuse(http.StatusRequestEntityTooLarge, "invalid_client_metadata", "body too large", "")
			return
		}
		refuse(400, "invalid_client_metadata", "body must be JSON", "")
		return
	}
	if len(body.ClientName) > registerMaxClientName {
		refuse(400, "invalid_client_metadata", "client_name too long", "")
		return
	}
	if len(body.RedirectURIs) == 0 {
		refuse(400, "invalid_redirect_uri", "redirect_uris required", "")
		return
	}
	for _, u := range body.RedirectURIs {
		if !d.redirectAllowed(u) {
			refuse(400, "invalid_redirect_uri", "redirect_uris must be loopback http or https on an allowed host", u)
			return
		}
	}
	if body.AuthMethod != "" && body.AuthMethod != "none" {
		refuse(400, "invalid_client_metadata", "only public clients are registered here", "")
		return
	}
	id, err := NewSessionID()
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(201)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"client_id": id, "client_name": body.ClientName, "redirect_uris": body.RedirectURIs,
		"client_id_issued_at": d.Now().Unix(), "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token", deviceGrantType}, "response_types": []string{"code"},
	})
}
