// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// DexDiscovery reads Dex's endpoints and signing keys from its issuer URL.
// Discovery is lazy and retried until it succeeds, so an issuer that does not
// answer never stops platform-api from starting: login answers 503 until it
// does.
type DexDiscovery struct {
	issuer   string
	clientID string
	client   *http.Client
	log      *slog.Logger

	mu       sync.Mutex
	endpoint oauth2.Endpoint
	verifier *oidc.IDTokenVerifier
	failedAt time.Time // last discovery failure; retried after dexDiscoveryBackoff
}

// dexDiscoveryBackoff: while Dex does not answer, requests fail fast instead
// of queueing behind one 10 s discovery attempt each.
const dexDiscoveryBackoff = 5 * time.Second

func NewDexDiscovery(issuer, clientID string, log *slog.Logger) *DexDiscovery {
	return &DexDiscovery{issuer: issuer, clientID: clientID, log: log, client: &http.Client{Timeout: 10 * time.Second}}
}

func (x *DexDiscovery) discover() (oauth2.Endpoint, *oidc.IDTokenVerifier, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.verifier != nil {
		return x.endpoint, x.verifier, nil
	}
	if time.Since(x.failedAt) < dexDiscoveryBackoff {
		return oauth2.Endpoint{}, nil, ErrIdPUnreachable
	}
	// Background, not the request ctx: the verifier keeps this ctx for every
	// later JWKS fetch.
	p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), x.client), x.issuer)
	if err != nil {
		x.failedAt = time.Now()
		// Once per backoff window; the cause (unreachable, 404, issuer
		// mismatch) is otherwise invisible behind a 503.
		x.log.Warn("dex: discovery failed; login answers 503 until it succeeds", "issuer", x.issuer, "err", err)
		return oauth2.Endpoint{}, nil, fmt.Errorf("%w: dex discovery: %v", ErrIdPUnreachable, err)
	}
	x.log.Info("dex: discovery succeeded", "issuer", x.issuer)
	x.endpoint, x.verifier = p.Endpoint(), p.Verifier(&oidc.Config{ClientID: x.clientID})
	return x.endpoint, x.verifier, nil
}

// Endpoint is Dex's authorization and token endpoints.
func (x *DexDiscovery) Endpoint() (oauth2.Endpoint, error) {
	ep, _, err := x.discover()
	return ep, err
}

// Verify implements IDTokenVerifier.
func (x *DexDiscovery) Verify(ctx context.Context, rawIDToken string) (*oidc.IDToken, error) {
	_, v, err := x.discover()
	if err != nil {
		return nil, err
	}
	return v.Verify(ctx, rawIDToken)
}
