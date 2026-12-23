// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keystore"
)

const (
	// provisionWait is how long one request waits for the operator to attach a
	// new user's Environments; the caller retries past it. It ends before the
	// server's 30 s write timeout.
	provisionWait = 15 * time.Second
	provisionPoll = time.Second
)

// provisionTrusted sets up the ACH identity of the user a trusted-IdP access
// token names, as an ACH sign-in does: LiteLLM user, teams, budget, and the
// oauth pk_ once their Environments are attached. The token is the only
// credential, verified here.
//
//	204 ready · 401 token refused · 403 they must sign in to ACH · 503 retry
//
// A trusted client renews its tokens without its user, so a revoked user is
// refused whatever the age of the token: only an ACH sign-in restores them.
func (d OAuthDeps) provisionTrusted(w http.ResponseWriter, r *http.Request) {
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	who, err := d.TrustedIdP.Verify(r.Context(), raw)
	if errors.Is(err, keystore.ErrIdPUnreachable) {
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "identity provider unreachable")
		return
	}
	if err != nil {
		oauthError(w, http.StatusUnauthorized, "invalid_token", "")
		return
	}
	// Uncancelable: a mint cut short leaves the user with no row.
	ctx := context.WithoutCancel(r.Context())
	switch ready, err := d.setUpTrusted(ctx, who); {
	case errors.Is(err, keystore.ErrLoginRequired):
		oauthError(w, http.StatusForbidden, "login_required", "sign in to ACH")
	case err != nil:
		d.Auth.Logger.Warn("oauth: trusted sign-in setup failed", "sub", who.Email, "err", err)
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
	case !ready:
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the account is being set up")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (d OAuthDeps) setUpTrusted(ctx context.Context, who keystore.IdPIdentity) (bool, error) {
	email := normalizeEmail(who.Email)
	if err := d.renewable(ctx, email); err != nil {
		return false, err
	}
	userID, err := d.provision(ctx, email, who.Name, who.Groups)
	if err != nil {
		return false, err
	}
	waiting, err := d.unattached(ctx, email)
	if err != nil {
		return false, err
	}
	if len(waiting) > 0 {
		d.Auth.refreshEnvironments(ctx, email)
	}
	for deadline := time.Now().Add(provisionWait); len(waiting) > 0; {
		if time.Now().After(deadline) {
			return false, nil
		}
		time.Sleep(provisionPoll)
		if waiting, err = d.unattached(ctx, email); err != nil {
			return false, err
		}
	}
	// Again: a revoke may have landed during the wait.
	allowed := func() error { return d.renewable(ctx, email) }
	if err := allowed(); err != nil {
		return false, err
	}
	if err := d.ensureOAuthPK(ctx, email, userID, allowed); err != nil {
		return false, err
	}
	d.Auth.Logger.Info("oauth: account set up from a trusted identity provider token", "sub", email)
	return true, nil
}

// renewable is ErrLoginRequired for a user only an ACH sign-in may restore.
func (d OAuthDeps) renewable(ctx context.Context, email string) error {
	check := d.OAuthPKRenew
	if check == nil {
		check = func(ctx context.Context, email string) (bool, error) {
			return db.OAuthPKRenewable(ctx, d.Auth.Pool, email)
		}
	}
	ok, err := check(ctx, email)
	if err == nil && !ok {
		return keystore.ErrLoginRequired
	}
	return err
}
