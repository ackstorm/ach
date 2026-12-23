// SPDX-License-Identifier: Apache-2.0

package keystore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/ackstorm/ach/internal/keys"
)

var (
	// ErrIdPUnreachable: the trusted issuer's discovery or JWKS could not be
	// fetched. Authn renders 503 idp_unreachable — never a silent pass.
	ErrIdPUnreachable = errors.New("identity provider unreachable")
	// ErrIdPTokenInvalid: the token failed verification (401).
	ErrIdPTokenInvalid = errors.New("identity provider token invalid")
)

// IdPConfig is the forwarder's ONE trusted external issuer
// (forwarder.trustedIdP → ACH_TRUSTED_IDP_{ISSUER,AUDIENCES,CLAIM}).
type IdPConfig struct {
	Issuer    string
	Audiences []string
	Claim     string
}

// IdPVerifier verifies access tokens of one external OIDC issuer (Dex for
// LibreChat). Discovery is lazy and retried until it succeeds, so an
// unreachable issuer never stops the forwarder from starting — only this
// credential path fails. JWKS caching and the refetch on an unknown kid
// are go-oidc's RemoteKeySet.
type IdPVerifier struct {
	cfg    IdPConfig
	client *http.Client
	// down is set by the transport on a transport error or 5xx: go-oidc
	// flattens fetch errors with %v, so errors.Is cannot tell "issuer
	// down" from "bad token".
	down atomic.Bool

	mu       sync.Mutex
	ver      *oidc.IDTokenVerifier
	failedAt time.Time // last discovery failure; retried after discoveryBackoff
}

// discoveryBackoff: during an issuer outage, requests fail fast instead of
// queueing behind one 10 s discovery attempt each.
const discoveryBackoff = 5 * time.Second

type flagTransport struct{ down *atomic.Bool }

func (t flagTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	t.down.Store(err != nil || resp.StatusCode >= 500)
	return resp, err
}

func NewIdPVerifier(cfg IdPConfig) *IdPVerifier {
	v := &IdPVerifier{cfg: cfg}
	v.client = &http.Client{Timeout: 10 * time.Second, Transport: flagTransport{&v.down}}
	return v
}

func (v *IdPVerifier) Issuer() string { return v.cfg.Issuer }

func (v *IdPVerifier) verifier() (*oidc.IDTokenVerifier, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ver != nil {
		return v.ver, nil
	}
	if time.Since(v.failedAt) < discoveryBackoff {
		return nil, ErrIdPUnreachable
	}
	// Background, not the request ctx: RemoteKeySet keeps this ctx for
	// every later JWKS fetch.
	p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), v.client), v.cfg.Issuer)
	if err != nil {
		v.failedAt = time.Now()
		// Once per backoff window; the cause (unreachable, 404, issuer
		// mismatch) is otherwise invisible behind a 503. No token here.
		slog.Warn("trusted idp: discovery failed", "issuer", v.cfg.Issuer, "err", err)
		return nil, fmt.Errorf("%w: discovery: %v", ErrIdPUnreachable, err)
	}
	// The audience is checked below against a list; go-oidc takes one ClientID.
	v.ver = p.Verifier(&oidc.Config{SkipClientIDCheck: true, SupportedSigningAlgs: []string{oidc.RS256}})
	return v.ver, nil
}

// IdPIdentity is who a verified token names: Email is the identity claim,
// trimmed and lower-cased; Name and Groups are empty unless the client asked
// for the `profile` and `groups` scopes.
type IdPIdentity struct {
	Email   string
	Name    string
	Groups  []string
	Expires time.Time
}

// Verify checks signature (RS256 only), exact iss, exp, aud ∈ Audiences,
// email_verified not false and a non-empty identity claim.
func (v *IdPVerifier) Verify(ctx context.Context, raw string) (IdPIdentity, error) {
	ver, err := v.verifier()
	if err != nil {
		return IdPIdentity{}, err
	}
	// Reset first: only a fetch made during THIS verify may mark the issuer
	// down (a key already cached means no fetch, and a stale flag would turn
	// an expired token into a 503 the client never refreshes on).
	v.down.Store(false)
	tok, err := ver.Verify(ctx, raw)
	if err != nil {
		// ponytail: process-wide flag — during an outage a concurrent bad
		// token may read 503 instead of 401; both fail closed.
		if v.down.Load() {
			return IdPIdentity{}, ErrIdPUnreachable
		}
		return IdPIdentity{}, ErrIdPTokenInvalid
	}
	if !slices.ContainsFunc(tok.Audience, func(a string) bool { return slices.Contains(v.cfg.Audiences, a) }) {
		return IdPIdentity{}, ErrIdPTokenInvalid
	}
	var c map[string]any
	if err := tok.Claims(&c); err != nil {
		return IdPIdentity{}, ErrIdPTokenInvalid
	}
	// false = the upstream never proved the address, and the address IS
	// the ACH identity. Absent is accepted (some connectors omit it).
	if ev, ok := c["email_verified"].(bool); ok && !ev {
		return IdPIdentity{}, ErrIdPTokenInvalid
	}
	id, _ := c[v.cfg.Claim].(string)
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		return IdPIdentity{}, ErrIdPTokenInvalid
	}
	who := IdPIdentity{Email: id, Expires: tok.Expiry}
	who.Name, _ = c["name"].(string)
	groups, _ := c["groups"].([]any)
	for _, g := range groups {
		if g, ok := g.(string); ok {
			who.Groups = append(who.Groups, g)
		}
	}
	return who, nil
}

// ErrLoginRequired: a valid trusted-IdP token whose user has no live oauth
// pk_ — never signed in to ACH, row revoked, or past the 90-day cap. Authn
// renders 403 ach_login_required (no challenge: the caller already holds a
// valid IdP token, an ACH OAuth dance is not what it needs).
var ErrLoginRequired = errors.New("no live ACH oauth identity for this user")

// ErrSetupPending: platform-api has not finished setting up the user's ACH
// identity. Authn renders 503 account_setup_pending; a retry finds it done.
var ErrSetupPending = errors.New("the ACH account is being set up")

// IdPProvision has platform-api set up the ACH identity of the user a
// verified trusted-IdP token names. ErrLoginRequired: they must sign in to
// ACH themselves; ErrSetupPending: not done yet.
type IdPProvision func(ctx context.Context, email, token string) error

type trustedIdPResolver struct {
	inner  Resolver
	v      *IdPVerifier
	lookup OAuthPKLookup
	hook   PkExtendHook
	// provision is nil when only an ACH sign-in sets a user up.
	provision IdPProvision
}

// NewTrustedIdPResolver wraps the OAuth resolver: a JWS whose unverified
// iss equals the trusted issuer is verified here and mapped to the user's
// EXISTING oauth pk_ row (same KeyInfo an ACH OAuth token yields — budget
// tag, shell team, revocation identical); everything else goes to inner
// unchanged. It never mints: without a row it asks provision, and with no
// provision answers ErrLoginRequired. lookup slides the row
// (db.OAuthPKCheckAndExtend); hook mirrors a slide onto the LiteLLM key.
// Sits OUTSIDE the Redis cache: that cache is shared with platform-api and
// content-service, which must never accept an IdP token.
func NewTrustedIdPResolver(inner Resolver, v *IdPVerifier, lookup OAuthPKLookup, hook PkExtendHook, provision IdPProvision) Resolver {
	return &trustedIdPResolver{inner: inner, v: v, lookup: lookup, hook: hook, provision: provision}
}

func (r *trustedIdPResolver) Resolve(ctx context.Context, plaintext string) (*KeyInfo, error) {
	if !keys.LooksLikeJWS(plaintext) || peekIssuer(plaintext) != r.v.Issuer() {
		return r.inner.Resolve(ctx, plaintext)
	}
	who, err := r.v.Verify(ctx, plaintext)
	if errors.Is(err, ErrIdPUnreachable) {
		return nil, err
	}
	if err != nil {
		return nil, nil // 401 + challenge, like any bad bearer
	}
	row, err := r.lookup(ctx, who.Email)
	if err != nil {
		return nil, err
	}
	if row == nil && r.provision != nil {
		if err := r.provision(ctx, who.Email, plaintext); err != nil {
			return nil, err
		}
		if row, err = r.lookup(ctx, who.Email); err != nil {
			return nil, err
		}
	}
	if row == nil {
		return nil, ErrLoginRequired
	}
	if row.Extended && r.hook != nil && row.LiteLLMToken != nil {
		r.hook(context.WithoutCancel(ctx), *row.LiteLLMToken) // outlives the request ctx
	}
	info := KeyInfoFromPK(row)
	if who.Expires.Before(*info.ExpiresAt) {
		info.ExpiresAt = &who.Expires // never outlive the IdP token
	}
	return info, nil
}

// peekIssuer reads iss WITHOUT verifying it — routing only, never trust.
func peekIssuer(raw string) string {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return ""
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return c.Iss
}
