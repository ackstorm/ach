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

// oauthPKMinRemaining: an OAuth row this close to expiry is replaced at the
// next grant, so a 1h access token never outlives the row behind it.
const oauthPKMinRemaining = 2 * time.Hour

type oauthRefresh struct {
	oauthUser
	ClientID string `json:"client_id"`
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
		d.issue(w, r, c.oauthUser, clientID, "")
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
// a new pair. A refusal ends every session of that user — the Dex token
// and the oauth pk_ go, so each JWT dies at its own expiry and each other
// session fails its next refresh without asking Dex — and the client is
// told invalid_grant, which sends it back to login (where the IdP says
// no). Dex unreachable is a 503 and the presented token stays valid; so
// does any failure to issue the new pair (LiteLLM down, pk_ ensure, store).
//
// The token is taken BEFORE Dex is asked: racing refreshes of one token
// (several opencode processes waking up together) must not each replay the
// user's single Dex token — one landing outside Dex's reuse interval reads
// as "claimed twice" and ends every session. Losers get invalid_grant
// without reaching Dex; the taken token is put back on any outcome that
// does not hand out a new pair.
//
// While a grant holds the token, a racer is told so (errRotating) instead
// of a bare invalid_grant: its client waits for the winner's tokens (the
// opencode plugin's rotation.json) as long as Dex may take, while a dead
// token still fails at once.
//
// Once the grant has answered, the spent token gets the same pair again for
// rotatingTTL: the answer may never have reached the client (killed, or the
// connection dropped, before it saved the pair), and its retry would
// otherwise find a dead token and force a login.
func (d OAuthDeps) refreshToken(w http.ResponseWriter, r *http.Request, clientID string) {
	presented := r.PostForm.Get("refresh_token")
	var rf oauthRefresh
	ok, err := d.Store.Take(r.Context(), "refresh", presented, &rf)
	if err != nil {
		oauthError(w, 500, "server_error", "")
		return
	}
	if !ok {
		var rot rotation
		rotating, _ := d.Store.Get(r.Context(), rotatingKind, presented, &rot)
		switch {
		case rotating && rot.Refresh == "":
			d.Auth.Logger.Info("oauth: refresh refused: a concurrent refresh is rotating the token", "client_id", clientID)
			oauthError(w, 400, "invalid_grant", errRotating)
		case rotating && rot.ClientID == clientID && d.liveSession(r.Context(), rot.oauthUser) == nil:
			d.Auth.Logger.Info("oauth: spent refresh token presented again; answering with the pair it was rotated to",
				"sub", rot.Sub, "client_id", clientID)
			writeTokenPair(w, rot.Access, rot.Refresh, time.Until(rot.Expires))
		default:
			d.Auth.Logger.Info("oauth: refresh refused: unknown refresh token", "client_id", clientID)
			oauthError(w, 400, "invalid_grant", "")
		}
		return
	}
	// restore hands the taken token back. Uncancelable: the client may have
	// hung up during a slow Dex call, and its retry still needs the token.
	restore := func() {
		if err := d.Store.Put(context.WithoutCancel(r.Context()), "refresh", presented, rf, d.RefreshTTL); err != nil {
			d.Auth.Logger.Error("oauth: restoring the refresh token after a failed grant failed", "err", err)
		}
	}
	if rf.ClientID != clientID {
		restore() // another client's token: refuse it without spending it
		d.Auth.Logger.Info("oauth: refresh refused: token of another client", "client_id", clientID)
		oauthError(w, 400, "invalid_grant", "")
		return
	}
	if err := d.Store.Put(r.Context(), rotatingKind, presented, rotation{}, rotatingTTL); err != nil {
		d.Auth.Logger.Warn("oauth: rotation marker not stored; a racer is told invalid_grant", "err", err)
	}
	// A record of an ended session never reaches Dex: the replay would rotate
	// the Dex token of the user's current login, and a Dex refusal would end
	// that login too.
	err = d.liveSession(r.Context(), rf.oauthUser)
	if err == nil {
		_, err = d.revalidateAtIdP(r.Context(), rf.Sub)
	}
	if err != nil {
		if errors.Is(err, errIdPRefused) {
			d.Auth.Logger.Info("oauth: refresh refused: session ended", "sub", rf.Sub, "client_id", clientID)
			_ = d.Store.Del(context.WithoutCancel(r.Context()), rotatingKind, presented) // racers: the session is over, fail now
			oauthError(w, 400, "invalid_grant", "the identity provider no longer honours this session")
			return
		}
		restore()
		if errors.Is(err, ErrIdPUnreachable) {
			oauthError(w, 503, "temporarily_unavailable", "identity provider unreachable")
			return
		}
		oauthError(w, 500, "server_error", "")
		return
	}
	if !d.issue(w, r, rf.oauthUser, clientID, presented) {
		// No new pair went out: the client's retry works instead of
		// forcing a fresh login.
		restore()
	}
}

// errRotating is the invalid_grant error_description a racer gets while a
// concurrent grant holds its refresh token. A contract with the client
// (opencode-oidc-provider matches it verbatim): keep it byte-stable.
const errRotating = "refresh token rotation in progress"

// rotatingKind marks a refresh token a grant has taken. rotatingTTL
// outlives the slowest grant: the wait for the Dex replay (dexCallerWait)
// plus issue.
const (
	rotatingKind = "rotating"
	rotatingTTL  = 2 * dexCallerWait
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

// dexCallerWait is how long a caller waits for the user's Dex replay before
// it answers ErrIdPUnreachable. The replay itself goes on (dexReplayBudget):
// Dex may already have rotated the token, and only the replay can store it.
const dexCallerWait = 30 * time.Second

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
	replay := dexReplays.DoChan(sub, func() (any, error) {
		dexReplaysRunning.Add(1)
		defer dexReplaysRunning.Done()
		return d.replayDexTokenLocked(context.WithoutCancel(ctx), sub)
	})
	wait := time.NewTimer(dexCallerWait)
	defer wait.Stop()
	select {
	case res := <-replay:
		groups, _ := res.Val.([]string)
		return groups, res.Err
	case <-wait.C:
	case <-ctx.Done():
	}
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
// errIdPRefused: sessions ended (oauth pk_ revoked; the Dex token deleted,
// unless an upstream rejection could not be recorded in idp_refusals).
// ErrIdPUnreachable: Dex did not answer — nothing changed, retry later.
//
// No caller can cut it short: Dex rotates the token even when our caller
// hangs up mid-call, and a rotated token we never stored is "claimed twice"
// at the next replay — which ends every session of the user (incident
// 2026-10-08: a 15 s Dex answer, client gone). It waits for Dex's answer
// (dexReplayBudget) and retries an unknown outcome with the same token.
func (d OAuthDeps) replayDexToken(ctx context.Context, sub string) (groups []string, err error) {
	ctx, cancel := context.WithTimeout(ctx, dexReplayBudget)
	defer cancel()
	var dexRefresh string
	if ok, err := d.Store.Get(ctx, dexRefreshKind, sub, &dexRefresh); err != nil {
		return nil, err
	} else if !ok {
		d.Auth.Logger.Info("oauth: no Dex refresh token stored for the user; sessions ended", "sub", sub)
		return nil, errIdPRefused
	}
	var rotated string
	started := time.Now()
	for attempt := 1; ; attempt++ {
		rotated, groups, err = d.dexRefresh(ctx, dexRefresh)
		if err == nil || !dexUncertain(err) || attempt == dexReplayAttempts || ctx.Err() != nil {
			break
		}
		d.Auth.Logger.Warn("oauth: dex refresh outcome unknown; retrying the same token", "sub", sub, "attempt", attempt, "err", err)
	}
	if took := time.Since(started); took > dexCallerWait {
		d.Auth.Logger.Warn("oauth: dex refresh outlived its caller", "sub", sub, "took", took.String(), "err", err)
	}
	if err != nil {
		if !dexDenied(err) {
			d.Auth.Logger.Warn("oauth: dex refresh unreachable", "err", err)
			return nil, fmt.Errorf("%w: %v", ErrIdPUnreachable, err)
		}
		d.Auth.Logger.Info("oauth: identity provider refused the refresh; sessions ended", "sub", sub, "err", err)
		recorded := true
		if dexUpstreamRejected(err) {
			if rerr := d.idpRefusal(ctx, sub, true); rerr != nil {
				// The Dex token stays so the next replay meets the same
				// rejection and records it.
				recorded = false
				d.Auth.Logger.Error("oauth: recording the IdP refusal failed; the user's ek_ keys still resolve", "sub", sub, "err", rerr)
			}
		}
		if recorded {
			_ = d.Store.Del(ctx, dexRefreshKind, sub)
		}
		if cur, lerr := d.lookupOAuthPK(ctx, sub); lerr == nil && cur != nil {
			if rerr := d.revokeOAuthPK(ctx, cur.KeyID); rerr != nil {
				d.Auth.Logger.Error("oauth: revoke of the oauth pk_ after IdP refusal failed", "key_id", cur.KeyID, "err", rerr)
			}
		}
		return nil, errIdPRefused
	}
	// PutIfExists: an EndSessions (pk_ revoke) landing during the Dex call
	// must stay ended, not be undone by this rotation.
	stored, err := d.Store.PutIfExists(ctx, dexRefreshKind, sub, rotated, d.RefreshTTL)
	if err != nil {
		return nil, err
	}
	if !stored {
		d.Auth.Logger.Info("oauth: sessions ended during the Dex refresh; refusing", "sub", sub)
		return nil, errIdPRefused
	}
	if err := d.recordSSOAdmin(ctx, sub, groups); err != nil {
		return nil, err
	}
	return groups, nil
}

// issue answers the grant with a new token pair; false when it answered
// an error instead and no pair went out. spent is the refresh token the grant
// consumed ("" for a login): it keeps answering with this pair for rotatingTTL. Every grant crosses it, so a code or
// device approval from before an EndSessions buys nothing.
func (d OAuthDeps) issue(w http.ResponseWriter, r *http.Request, u oauthUser, clientID, spent string) bool {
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
	if err := d.ensureOAuthPK(r.Context(), sub, userID); err != nil {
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
	if err := d.Store.Put(r.Context(), "refresh", refresh, oauthRefresh{oauthUser: u, ClientID: clientID}, d.RefreshTTL); err != nil {
		oauthError(w, 500, "server_error", "")
		return false
	}
	if spent != "" {
		// Uncancelable: the client this record exists for is the one that is gone.
		rot := rotation{oauthUser: u, ClientID: clientID, Access: access, Refresh: refresh, Expires: time.Now().Add(d.AccessTTL)}
		if err := d.Store.Put(context.WithoutCancel(r.Context()), rotatingKind, spent, rot, rotatingTTL); err != nil {
			d.Auth.Logger.Warn("oauth: rotated pair not kept; a retry with the spent token is told invalid_grant", "err", err)
		}
	}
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

// ensureOAuthPK guarantees one live purpose='oauth' row for sub: reuse it
// when LiteLLM still has its key, or revoke the old and mint a fresh one —
// in THAT order, because the partial unique index (migration 000020)
// allows one active oauth row per owner. If the mint then fails the user
// has no row until the next grant, which is the same state as a first
// login. The pk_ plaintext is discarded — the forwarder resolves the row by
// owner_email, never by presenting it.
//
// The LiteLLM check is one GET /key/list per token issue (login and each
// refresh): a row whose key vanished from LiteLLM (deleted in its UI, a
// second release on another LiteLLM sharing this DB, a reset) would
// otherwise be replayed forever as "Invalid proxy server token".
func (d OAuthDeps) ensureOAuthPK(ctx context.Context, sub, userID string) error {
	d.seedUserBudgetTag(ctx, sub)
	cur, err := d.lookupOAuthPK(ctx, sub)
	if err != nil {
		return err
	}
	if cur != nil && cur.ExpiresAt.After(d.now().Add(oauthPKMinRemaining)) {
		live, err := d.liteLLMHasKey(ctx, cur)
		if err != nil {
			return err
		}
		if live {
			return nil
		}
		d.Auth.Logger.Warn("oauth: litellm no longer has the oauth pk_ key; re-minting", "key_id", cur.KeyID)
	}
	if cur != nil {
		if err := d.revokeOAuthPK(ctx, cur.KeyID); err != nil {
			return err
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

func (d OAuthDeps) revokeOAuthPK(ctx context.Context, keyID string) error {
	if d.OAuthPKRevoke != nil {
		return d.OAuthPKRevoke(ctx, keyID)
	}
	info, err := db.RevokePersonalKey(ctx, d.Auth.Pool, keyID)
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
