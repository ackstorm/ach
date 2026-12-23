// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/sync/singleflight"

	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/forwarder/jwt"
)

// oauthPKMinRemaining: an OAuth row that still ends this soon after its slide
// (the 90-day cap) is replaced, so a 1h access token never outlives the row behind it.
const oauthPKMinRemaining = 2 * time.Hour

type oauthRefresh struct {
	oauthUser
	ClientID string `json:"client_id"`
	// Prev is the token this one was rotated from, Next the one it was
	// rotated to (see rotateRefresh).
	Prev string `json:"prev,omitempty"`
	Next string `json:"next,omitempty"`
}

func pkceOK(challenge, verifier string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func (d OAuthDeps) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "form body required")
		return
	}
	clientID := r.PostForm.Get("client_id")
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		var c oauthCode
		ok, err := d.Store.Take(r.Context(), "code", r.PostForm.Get("code"), &c) // burned whatever follows
		if err != nil {
			oauthError(w, 500, "server_error", "")
			return
		}
		if !ok || c.ClientID != clientID || !redirectMatches(c.RedirectURI, r.PostForm.Get("redirect_uri")) ||
			!pkceOK(c.CodeChallenge, r.PostForm.Get("code_verifier")) {
			oauthError(w, 400, "invalid_grant", "")
			return
		}
		d.issue(w, r, c.oauthUser, clientID, "", oauthRefresh{})
	case "refresh_token":
		d.refreshToken(w, r, clientID)
	case deviceGrantType:
		d.deviceToken(w, r, clientID)
	default:
		oauthError(w, 400, "unsupported_grant_type", "")
	}
}

// refreshToken is the refresh_token grant. The identity provider is asked
// first: the user's Dex refresh token (one per user, shared by all their
// sessions) is replayed at Dex, and only a user the IdP still honours gets
// a new pair. A refusal by the IdP ends every session of that user and the
// client is told invalid_grant, which sends it back to login (where the IdP
// says no). Dex unreachable is a 503 and the presented token stays valid;
// so does any failure to issue the new pair (LiteLLM down, pk_ ensure,
// store), and so does a Dex token ACH lost (errDexTokenLost): the 503 tells
// the user to sign in again, and that one login restores every session.
//
// The token is claimed BEFORE Dex is asked: racing refreshes of one token
// (several opencode processes waking up together) must not each replay the
// user's single Dex token. Claiming sets the token's rotating marker and
// spends nothing: the record changes only in the transaction that stores
// the new pair (rotateRefresh), so a grant that fails, or a replica killed
// mid-grant, leaves it valid once the marker is gone.
//
// While a grant holds the token, a racer is told so (errRotating) instead
// of a bare invalid_grant: its client waits for the winner's tokens (the
// opencode plugin's rotation.json) as long as Dex may take, while a dead
// token still fails at once.
//
// The answer may never reach the client (killed, or the connection dropped,
// before it saved the pair), so the spent token works until the token it was
// rotated to is used. For rotatingTTL it gets the same pair again, which is
// what concurrent presenters of one token share; after that it is a grant
// like any other, and the pair nobody saved is replaced.
func (d OAuthDeps) refreshToken(w http.ResponseWriter, r *http.Request, clientID string) {
	presented := r.PostForm.Get("refresh_token")
	var rf oauthRefresh
	var rot rotation
	claimed, found, err := d.Store.claimRefresh(r.Context(), presented, &rf, &rot)
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	if !claimed {
		switch {
		case found && rot.Refresh == "":
			d.Auth.Logger.Info("oauth: refresh refused: a concurrent refresh is rotating the token", "client_id", clientID)
			oauthError(w, 400, "invalid_grant", errRotating)
		case found && rot.ClientID == clientID && d.liveSession(r.Context(), rot.oauthUser) == nil:
			d.Auth.Logger.Info("oauth: spent refresh token presented again; answering with the pair it was rotated to",
				"sub", rot.Sub, "client_id", clientID)
			writeTokenPair(w, rot.Access, rot.Refresh, time.Until(rot.Expires))
		default:
			d.Auth.Logger.Info("oauth: refresh refused: unknown refresh token", "client_id", clientID)
			oauthError(w, 400, "invalid_grant", "")
		}
		return
	}
	// release drops the rotating marker: the token is valid again.
	// Uncancelable: the client may have hung up during a slow Dex call, and
	// its retry still needs the token.
	release := func() {
		if err := d.Store.Del(context.WithoutCancel(r.Context()), rotatingKind, presented); err != nil {
			d.Auth.Logger.Warn("oauth: releasing the refresh token failed; it is valid again once the marker expires", "err", err)
		}
	}
	if rf.ClientID != clientID {
		release() // another client's token: refuse it without spending it
		d.Auth.Logger.Info("oauth: refresh refused: token of another client", "client_id", clientID)
		oauthError(w, 400, "invalid_grant", "")
		return
	}
	// A record of an ended session never reaches Dex: the replay would rotate
	// the Dex token of the user's current login, and a Dex refusal would end
	// that login too.
	err = d.liveSession(r.Context(), rf.oauthUser)
	if err == nil {
		_, err = d.revalidateAtIdP(r.Context(), rf.Sub)
	}
	if err != nil {
		switch {
		case errors.Is(err, errIdPRefused):
			d.Auth.Logger.Info("oauth: refresh refused: session ended", "sub", rf.Sub, "client_id", clientID)
			ctx := context.WithoutCancel(r.Context())
			_ = d.Store.Del(ctx, "refresh", presented)
			_ = d.Store.Del(ctx, rotatingKind, presented) // racers: the session is over, fail now
			oauthError(w, 400, "invalid_grant", "the identity provider no longer honours this session")
		case errors.Is(err, errDexTokenLost):
			release()
			oauthError(w, 503, "temporarily_unavailable", errDexTokenLostDescription)
		case errors.Is(err, ErrIdPUnreachable):
			release()
			oauthError(w, 503, "temporarily_unavailable", "identity provider unreachable")
		default:
			release()
			oauthError(w, 500, "server_error", "")
		}
		return
	}
	if !d.issue(w, r, rf.oauthUser, clientID, presented, rf) {
		// No new pair went out: the client's retry works instead of
		// forcing a fresh login.
		release()
	}
}

// errRotating is the invalid_grant error_description a racer gets while a
// concurrent grant holds its refresh token. A contract with the client
// (opencode-oidc-provider matches it verbatim): keep it byte-stable.
const errRotating = "refresh token rotation in progress"

// rotatingKind marks a refresh token a grant has claimed. rotatingTTL
// outlives the slowest grant: the wait for the Dex replay (dexCallerWait)
// plus issue.
const (
	rotatingKind = "rotating"
	rotatingTTL  = time.Minute
)

// rotation is the rotating record of a refresh token: empty while the grant
// that took it runs, then the pair that grant issued and whom it was for.
type rotation struct {
	oauthUser
	ClientID string    `json:"client_id,omitempty"`
	Access   string    `json:"access,omitempty"`
	Refresh  string    `json:"refresh,omitempty"`
	Expires  time.Time `json:"expires,omitzero"` // of the access token
}

// errIdPRefused: the identity provider no longer honours the user — every
// session of that user is over (the Dex token and the oauth pk_ are gone) —
// or the record in hand belongs to a session EndSessions ended.
var errIdPRefused = errors.New("oauth: identity provider refused the user")

// errDexTokenLost: ACH holds no usable Dex token for a user whose sessions
// were not ended — Dex refused the token itself (reused, expired, unknown)
// or Valkey lost it. The IdP gave no verdict on the user, so nothing is
// ended: no token is issued until the user signs in again, and that login
// stores a new Dex token every session then replays.
var errDexTokenLost = errors.New("oauth: no usable Dex refresh token for the user")

// errDexTokenLostDescription is what a client is told on errDexTokenLost.
const errDexTokenLostDescription = "the sign-in with the identity provider was lost; sign in again from any client (ach-cli login) and every session resumes"

// dexCallerWait is how long a caller waits for the user's Dex replay before
// it answers ErrIdPUnreachable. The replay itself goes on (dexReplayBudget):
// Dex may already have rotated the token, and only the replay can store it.
// Well under platform-api's 30 s WriteTimeout (internal/platformapi/runnable.go),
// which cuts any answer written later — the grant still has to issue the
// pair (LiteLLM) after Dex answered.
const dexCallerWait = 20 * time.Second

// dexReplayBudget bounds a whole replay, retries included. It waits for
// Dex's answer instead of giving up on it: a replay abandoned after Dex
// rotated leaves a spent token in Valkey, the next replay is "claimed
// twice", and every session of the user ends (2026-12-08: Dex took over
// 30 s, the then 30 s limit gave up). Only a Dex silent for the whole
// budget, or a replica killed mid-replay, can still lose the token.
const dexReplayBudget = 5 * time.Minute

// dexReplayAttempts: a replay whose outcome is unknown (dexUncertain) is
// retried at once with the same token. Dex answers a token presented again
// within its reuseInterval (30 s in prod) with the pair it rotated to.
const dexReplayAttempts = 3

// ErrIdPUnreachable: Dex did not answer; the presented credential stays valid.
var ErrIdPUnreachable = errors.New("identity provider unreachable")

// dexReplays makes the concurrent revalidations of one user on this replica
// share a single Dex call; replayDexTokenLocked makes replicas take turns.
// Each of the user's tools holds its own ACH refresh token but all of them
// replay the same Dex token, and Dex answers overlapping replays of one
// token with a 500 serialization failure: a 503 here for every refresh but
// one. dexReplaysRunning counts the replays still running, callers gone or
// not, so shutdown waits for them (WaitDexReplays).
var (
	dexReplays        singleflight.Group
	dexReplaysRunning sync.WaitGroup
)

func (d OAuthDeps) revalidateAtIdP(ctx context.Context, sub string) ([]string, error) {
	// Counted before the replay can start, and until it ends whether this
	// caller waits for it or not: shutdown must never miss one.
	dexReplaysRunning.Add(1)
	replay := dexReplays.DoChan(sub, func() (any, error) {
		return d.replayDexTokenLocked(context.WithoutCancel(ctx), sub)
	})
	wait := time.NewTimer(dexCallerWait)
	defer wait.Stop()
	select {
	case res := <-replay:
		dexReplaysRunning.Done()
		groups, _ := res.Val.([]string)
		return groups, res.Err
	case <-wait.C:
	case <-ctx.Done():
	}
	go func() { <-replay; dexReplaysRunning.Done() }()
	return nil, fmt.Errorf("%w: the Dex replay of %s is still running", ErrIdPUnreachable, sub)
}

// WaitDexReplays waits up to timeout for the Dex replays still running, so
// a shutdown stores the tokens Dex rotated before Valkey closes; false
// when some were still running.
func WaitDexReplays(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { dexReplaysRunning.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// dexReplayKind is the per-user lock replicas hold around a Dex replay. Its
// TTL outlives the replay, which dexReplayBudget bounds, so the holder
// always deletes its own lock and a plain DEL is safe.
const (
	dexReplayKind    = "dex_replay"
	dexReplayLockTTL = dexReplayBudget + time.Minute
	dexReplayPoll    = 100 * time.Millisecond
)

// replayDexTokenLocked runs replayDexToken under the user's dex_replay lock.
// A replica that finds the lock taken waits up to dexCallerWait, then
// replays the token the holder rotated; past that it answers
// ErrIdPUnreachable and the presented refresh token stays valid.
func (d OAuthDeps) replayDexTokenLocked(ctx context.Context, sub string) ([]string, error) {
	deadline := time.Now().Add(dexCallerWait)
	for {
		took, err := d.Store.Claim(ctx, dexReplayKind, sub, dexReplayLockTTL)
		if err != nil {
			return nil, err
		}
		if took {
			break
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%w: another replica holds the Dex replay of %s", ErrIdPUnreachable, sub)
		}
		time.Sleep(dexReplayPoll)
	}
	defer func() {
		if err := d.Store.Del(ctx, dexReplayKind, sub); err != nil {
			d.Auth.Logger.Warn("oauth: releasing the Dex replay lock failed; it expires on its own", "sub", sub, "err", err)
		}
	}()
	return d.replayDexToken(ctx, sub)
}

// replayDexToken replays the user's shared Dex refresh token (D-22) — the
// one check both the /token refresh grant and the console session run.
// nil: the IdP still honours the user, the rotated token is stored and
// the SSO admin record follows the refreshed groups (recordSSOAdmin);
// groups is the refreshed `groups` claim (nil when Dex sent none).
// errIdPRefused: the IdP refused the user (sessions ended: generation
// bumped, oauth pk_ revoked, the Dex token deleted unless the refusal could
// not be recorded in idp_refusals), or EndSessions ended them meanwhile.
// errDexTokenLost: no usable Dex token, nothing ended (see its doc).
// ErrIdPUnreachable: Dex did not answer — nothing changed, retry later.
//
// No caller can cut it short: Dex rotates the token even when our caller
// hangs up mid-call, and a rotated token we never stored is "claimed twice"
// at the next replay (incidents 2026-10-08 and 2026-12-08). It waits for
// Dex's answer (dexReplayBudget) and retries an unknown outcome with the
// same token.
//
// A login stores the user's new Dex token without this lock (and Dex
// deletes the old one), so every write here compares against the token
// this replay presented: a replay of a superseded token neither overwrites
// nor deletes the login's, and a Dex refusal of it is retried with the
// login's.
func (d OAuthDeps) replayDexToken(ctx context.Context, sub string) (groups []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, dexReplayBudget)
	defer cancel()
	var presented, rotated string
	for superseded := 0; ; superseded++ {
		if ok, err := d.Store.Get(ctx, dexRefreshKind, sub, &presented); err != nil {
			return nil, err
		} else if !ok {
			d.Auth.Logger.Warn("oauth: no Dex refresh token stored for the user; a login restores it", "sub", sub)
			return nil, errDexTokenLost
		}
		rotated, groups, err = d.replayDexRefresh(ctx, sub, presented)
		if err == nil || !dexTokenRefused(err) || superseded == 1 {
			break
		}
		var cur string
		if ok, gerr := d.Store.Get(ctx, dexRefreshKind, sub, &cur); gerr != nil || !ok || cur == presented {
			break
		}
		d.Auth.Logger.Info("oauth: a login replaced the Dex token during the replay; replaying the new one", "sub", sub)
	}
	switch {
	case err == nil:
	case dexUpstreamRejected(err):
		return nil, d.endSessionsOnRefusal(ctx, sub, presented, err)
	case dexTokenRefused(err):
		d.Auth.Logger.Warn("oauth: Dex refused the user's Dex refresh token; a login restores it", "sub", sub, "err", err)
		if _, derr := d.Store.DelIf(ctx, dexRefreshKind, sub, presented); derr != nil {
			d.Auth.Logger.Warn("oauth: dropping the refused Dex token failed", "sub", sub, "err", derr)
		}
		return nil, errDexTokenLost
	default:
		d.Auth.Logger.Warn("oauth: dex refresh unreachable", "err", err)
		return nil, fmt.Errorf("%w: %v", ErrIdPUnreachable, err)
	}
	swapped, err := d.Store.Swap(ctx, dexRefreshKind, sub, presented, rotated, d.RefreshTTL)
	if err != nil {
		return nil, err
	}
	if !swapped {
		var cur string
		if ok, err := d.Store.Get(ctx, dexRefreshKind, sub, &cur); err != nil {
			return nil, err
		} else if !ok {
			// EndSessions (pk_ revoke) landed during the Dex call: it stays ended.
			d.Auth.Logger.Info("oauth: sessions ended during the Dex refresh; refusing", "sub", sub)
			return nil, errIdPRefused
		}
		// A login stored a newer token; Dex honoured the user all the same.
		d.Auth.Logger.Info("oauth: a login replaced the Dex token during the replay; keeping the login's", "sub", sub)
	}
	if err := d.recordSSOAdmin(ctx, sub, groups); err != nil {
		return nil, err
	}
	return groups, nil
}

// replayDexRefresh asks Dex once, retrying an unknown outcome with the same
// token: Dex answers a token presented again within its reuseInterval
// (30 s in prod) with the pair it rotated to.
func (d OAuthDeps) replayDexRefresh(ctx context.Context, sub, presented string) (rotated string, groups []string, err error) {
	started := time.Now()
	for attempt := 1; ; attempt++ {
		rotated, groups, err = d.dexRefresh(ctx, presented)
		if err == nil || !dexUncertain(err) || attempt == dexReplayAttempts || ctx.Err() != nil {
			break
		}
		d.Auth.Logger.Warn("oauth: dex refresh outcome unknown; retrying the same token", "sub", sub, "attempt", attempt, "err", err)
	}
	if took := time.Since(started); took > dexCallerWait {
		d.Auth.Logger.Warn("oauth: dex refresh outlived its caller", "sub", sub, "took", took.String(), "err", err)
	}
	return rotated, groups, err
}

// endSessionsOnRefusal ends every session of a user the upstream IdP
// refused: the generation moves on (every refresh record and console
// session is refused from then on), the oauth pk_ is revoked, and the Dex
// token goes once the refusal is recorded for the ek_ keys. Unrecorded, the
// token stays so the next replay meets the same rejection and records it.
func (d OAuthDeps) endSessionsOnRefusal(ctx context.Context, sub, presented string, refusal error) error {
	// A login since the replay read the token answered the IdP afresh: its
	// sessions are not the refused ones. The next replay asks about its token.
	var cur string
	if ok, err := d.Store.Get(ctx, dexRefreshKind, sub, &cur); err == nil && ok && cur != presented {
		d.Auth.Logger.Info("oauth: a login replaced the refused Dex token; ending nothing", "sub", sub)
		return fmt.Errorf("%w: a login replaced the Dex token of %s", ErrIdPUnreachable, sub)
	}
	d.Auth.Logger.Info("oauth: identity provider refused the refresh; sessions ended", "sub", sub, "err", refusal)
	if err := d.Store.BumpSessionGen(ctx, sub, d.sessionGenTTL()); err != nil {
		d.Auth.Logger.Error("oauth: ending the sessions after an IdP refusal failed", "sub", sub, "err", err)
	}
	if err := d.idpRefusal(ctx, sub, true); err != nil {
		d.Auth.Logger.Error("oauth: recording the IdP refusal failed; the user's ek_ keys still resolve", "sub", sub, "err", err)
	} else {
		_, _ = d.Store.DelIf(ctx, dexRefreshKind, sub, presented)
	}
	if cur, lerr := d.lookupOAuthPK(ctx, sub); lerr == nil && cur != nil {
		if rerr := d.revokeOAuthPK(ctx, cur.KeyID); rerr != nil {
			d.Auth.Logger.Error("oauth: revoke of the oauth pk_ after IdP refusal failed", "key_id", cur.KeyID, "err", rerr)
		}
	}
	return errIdPRefused
}

// issue answers the grant with a new token pair; false when it answered
// an error instead and no pair went out. spent is the refresh token the grant
// presented and was its record ("" and empty for a login): rotateRefresh says
// what becomes of it. Every grant crosses it, so a code or device approval
// from before an EndSessions buys nothing.
func (d OAuthDeps) issue(w http.ResponseWriter, r *http.Request, u oauthUser, clientID, spent string, was oauthRefresh) bool {
	sub, userID := u.Sub, u.UserID
	if err := d.liveSession(r.Context(), u); err != nil {
		if errors.Is(err, errIdPRefused) {
			oauthError(w, 400, "invalid_grant", "the identity provider no longer honours this session")
			return false
		}
		oauthError(w, 500, "server_error", "")
		return false
	}
	var err error
	// Uncancelable: a re-mint revokes the old pk_ before it mints the new
	// one, and a client hanging up in between must not leave the user with
	// none.
	if err := d.ensureOAuthPK(context.WithoutCancel(r.Context()), sub, userID, nil); err != nil {
		if errors.Is(err, ErrMintLiteLLM) {
			oauthError(w, 503, "temporarily_unavailable", "litellm unreachable")
			return false
		}
		d.Auth.Logger.Error("oauth: ensure pk_ failed", "err", err)
		oauthError(w, 500, "server_error", "")
		return false
	}
	access, err := d.Signer.Sign(r.Context(), jwt.Claims{Iss: d.Issuer, Sub: sub, Aud: d.Audience, Email: sub, TTL: d.AccessTTL})
	if err != nil {
		oauthError(w, 500, "server_error", "signer not loaded")
		return false
	}
	refresh, err := NewSessionID()
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return false
	}
	rec := oauthRefresh{oauthUser: u, ClientID: clientID, Prev: spent}
	rotated := true
	if spent == "" {
		err = d.Store.Put(r.Context(), "refresh", refresh, rec, d.RefreshTTL)
	} else {
		// Uncancelable: the client the rotated pair is kept for is the one
		// that may be gone.
		rot := rotation{oauthUser: u, ClientID: clientID, Access: access, Refresh: refresh, Expires: time.Now().Add(d.AccessTTL)}
		rotated, err = d.Store.rotateRefresh(context.WithoutCancel(r.Context()), spent, refresh, was, rec, d.RefreshTTL, rot)
	}
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return false
	}
	if !rotated {
		d.Auth.Logger.Info("oauth: refresh refused: the token was replaced during the grant", "sub", sub, "client_id", clientID)
		oauthError(w, 400, "invalid_grant", "")
		return false
	}
	if was.Next != "" {
		d.Auth.Logger.Info("oauth: refresh token presented again after its rotation; the pair nobody used is replaced", "sub", sub, "client_id", clientID)
	}
	d.Auth.Logger.Info("oauth: token pair issued", "sub", sub, "client_id", clientID, "grant", r.PostForm.Get("grant_type"))
	writeTokenPair(w, access, refresh, d.AccessTTL)
	return true
}

func writeTokenPair(w http.ResponseWriter, access, refresh string, expiresIn time.Duration) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(expiresIn / time.Second),
		"refresh_token": refresh,
	})
}

// ensureOAuthPK guarantees one live purpose='oauth' row for sub: slide it
// (7 days, up to 90 from its creation) when LiteLLM still has its key, or
// revoke the old and mint a fresh one —
// in THAT order, because the partial unique index (migration 000020)
// allows one active oauth row per owner. If the mint then fails the user
// has no row until the next grant, which is the same state as a first
// login. The pk_ plaintext is discarded — the forwarder resolves the row by
// owner_email, never by presenting it.
//
// Replacing the row changes the user's LiteLLM key, which ends their running
// streams (proxy.KeyWatch) and orphans their open MCP sessions (LiteLLM binds
// a session to the key that opened it), so a key in use is never replaced
// before its cap. Each replacement logs its reason.
//
// The LiteLLM check is one GET /key/list per token issue (login and each
// refresh): a row whose key vanished from LiteLLM (deleted in its UI, a
// second release on another LiteLLM sharing this DB, a reset) would
// otherwise be replayed forever as "Invalid proxy server token".
//
// allowed, when not nil, is asked again once the old row is out of the way: a
// caller whose user has not just signed in must not mint over a revoke that
// landed since it checked.
func (d OAuthDeps) ensureOAuthPK(ctx context.Context, sub, userID string, allowed func() error) error {
	d.seedUserBudgetTag(ctx, sub)
	cur, err := d.lookupOAuthPK(ctx, sub)
	if err != nil {
		return err
	}
	if cur != nil {
		reason := "idle"
		if cur.ExpiresAt.After(d.now()) {
			live, err := d.liteLLMHasKey(ctx, cur)
			if err != nil {
				return err
			}
			reason = "litellm_missing"
			if live {
				row, err := d.extendOAuthPK(ctx, sub)
				if err != nil {
					return err
				}
				if row != nil && row.ExpiresAt.After(d.now().Add(oauthPKMinRemaining)) {
					return nil
				}
				reason = "max_age"
			}
		}
		d.Auth.Logger.Info("oauth: replacing the oauth pk_", "reason", reason, "key_id", cur.KeyID, "sub", sub)
		if err := d.revokeOAuthPK(ctx, cur.KeyID); err != nil {
			return err
		}
		if allowed != nil {
			if err := allowed(); err != nil {
				return err
			}
		}
	}
	_, _, err = d.mint(ctx, sub, userID, "oauth")
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == db.OAuthPKOneActiveConstraint {
		// A concurrent grant of the same user minted first: its row serves.
		if cur, lerr := d.lookupOAuthPK(ctx, sub); lerr == nil && cur != nil {
			return nil
		}
	}
	return err
}

// seedUserBudgetTag applies the chart-configured default spend ceiling to
// the caller's user:<email> tag if that tag carries no budget yet.
//
// WHY it lives here and not only in the SSO callback: provisionUser seeds
// at the Dex code exchange, which a user reaches once and then not again
// for as long as their refresh token keeps rotating. Anyone who first
// logged in before this feature shipped — or before the chart set a
// default — would never be seeded at all, and would run with no ceiling
// indefinitely. ensureOAuthPK is the single funnel every grant crosses:
// login, /token refresh, the device grant, and console revalidation.
//
// Best-effort ON PURPOSE, unlike the callback's fail-loud seeding. This
// path carries token refresh, so failing the request on a LiteLLM blip
// would sign out every active user at once. What is missing on failure is
// a ceiling, not a credential: the grant is still sound, and the next
// refresh retries within the access-token lifetime. The no-clobber guard
// (an existing budget is never overwritten) lives inside
// upsertUserBudgetTag, so an admin-set ceiling is safe here too.
func (d OAuthDeps) seedUserBudgetTag(ctx context.Context, email string) {
	if err := upsertUserBudgetTag(ctx, d.Auth, email); err != nil {
		d.Auth.Logger.Warn("oauth: user budget tag not seeded", "err", err)
	}
}

// liteLLMHasKey reports whether LiteLLM still lists the row's key under
// its user. A LiteLLM failure is ErrMintLiteLLM: the grant answers 503
// like a failed mint.
func (d OAuthDeps) liteLLMHasKey(ctx context.Context, row *db.PkKeyInfo) (bool, error) {
	if row.LiteLLMUserID == nil || row.LiteLLMToken == nil {
		return false, nil
	}
	keys, err := d.Auth.LiteLLM.ListUserKeys(ctx, *row.LiteLLMUserID)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrMintLiteLLM, err)
	}
	for _, k := range keys {
		if k.Token == *row.LiteLLMToken {
			return true, nil
		}
	}
	return false, nil
}

// lookupOAuthPK returns the active oauth row whatever its expiry — the row
// the unique index counts — so an expired one is revoked, not collided with.
func (d OAuthDeps) lookupOAuthPK(ctx context.Context, email string) (*db.PkKeyInfo, error) {
	if d.OAuthPKLookup != nil {
		return d.OAuthPKLookup(ctx, email)
	}
	return db.ActiveOAuthPKAnyExpiry(ctx, d.Auth.Pool, email)
}

// extendOAuthPK slides the row and mirrors the slide onto its LiteLLM key.
// nil, nil when the row is past its cap.
func (d OAuthDeps) extendOAuthPK(ctx context.Context, email string) (*db.PkKeyInfo, error) {
	extend := d.OAuthPKExtend
	if extend == nil {
		extend = func(ctx context.Context, email string) (*db.PkKeyInfo, error) {
			return db.OAuthPKCheckAndExtend(ctx, d.Auth.Pool, email)
		}
	}
	row, err := extend(ctx, email)
	if err == nil && row != nil && row.Extended && row.LiteLLMToken != nil && d.ExtendHook != nil {
		d.ExtendHook(context.WithoutCancel(ctx), *row.LiteLLMToken)
	}
	return row, err
}

func (d OAuthDeps) revokeOAuthPK(ctx context.Context, keyID string) error {
	if d.OAuthPKRevoke != nil {
		return d.OAuthPKRevoke(ctx, keyID)
	}
	info, err := db.ReplacePersonalKey(ctx, d.Auth.Pool, keyID)
	if err != nil || info == nil || info.LiteLLMToken == nil {
		return err
	}
	if err := d.Auth.LiteLLM.RevokeKey(ctx, *info.LiteLLMToken); err != nil {
		// The row is revoked (fail-closed for ACH); the LiteLLM key lingers
		// until its own expiry. Log, don't block the grant.
		d.Auth.Logger.Warn("oauth: litellm revoke of the previous oauth pk_ failed", "key_id", keyID, "err", err)
	}
	return nil
}

func (d OAuthDeps) mint(ctx context.Context, email, userID, purpose string) (string, db.PkInsertRow, error) {
	if d.Mint != nil {
		return d.Mint(ctx, email, userID, purpose)
	}
	return d.Auth.MintPK(ctx, email, userID, purpose)
}

// EndSessions ends every OAuth session of the user: the session generation
// moves on, so each refresh record and console session stamped with an
// earlier one is refused from then on (liveSession), and the shared Dex
// refresh token goes. Each access JWT dies with its revoked pk_ row. A pk_
// revoke calls it — without it the next refresh re-minted the revoked
// credential. A refresh in flight cannot undo it: the rotated Dex token is
// stored only while the key still exists (OAuthStore.PutIfExists). Logging in
// again starts new sessions and restores none of the old ones: the Dex token
// comes back, the generation does not.
func (d OAuthDeps) EndSessions(ctx context.Context, email string) error {
	return errors.Join(
		d.Store.BumpSessionGen(ctx, email, d.sessionGenTTL()),
		d.Store.Del(ctx, dexRefreshKind, email),
	)
}

// sessionGenTTL is the refresh window plus the rotatingTTL a taken refresh
// token can spend away before a failed grant puts it back with a full
// RefreshTTL: the counter must outlive that record too.
func (d OAuthDeps) sessionGenTTL() time.Duration { return d.RefreshTTL + rotatingTTL }

// liveSession is nil while u's record belongs to the user's current session
// generation, errIdPRefused once EndSessions moved past it. The comparison is
// strict: a counter that does not match for any reason refuses.
func (d OAuthDeps) liveSession(ctx context.Context, u oauthUser) error {
	gen, err := d.Store.SessionGen(ctx, u.Sub, d.sessionGenTTL())
	if err != nil {
		return err
	}
	if gen != u.SessionGen {
		d.Auth.Logger.Info("oauth: record of an ended session refused", "sub", u.Sub)
		return errIdPRefused
	}
	return nil
}
