// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/ackstorm/ach/internal/cli/config"
	"github.com/ackstorm/ach/internal/cli/exit"
	"github.com/ackstorm/ach/internal/cli/lock"
	"github.com/ackstorm/ach/internal/cli/oauthlogin"
	"github.com/ackstorm/ach/internal/keys"
)

// profileBearer returns the profile's own credential: its Key, or a current
// OAuth access token. A token near expiry is refreshed under the token lock
// and the rotated pair saved to path. The profile is re-read inside the lock,
// so a process that waited takes the pair the first one saved and does not
// present the refresh token that one spent. Refresh and save outlive ctx: the
// AS spends the refresh token as it answers, so a refresh abandoned halfway
// (the tool dropped the request that triggered it) would strand the profile.
func profileBearer(ctx context.Context, path, name string, dep *config.Profile, insecure bool) (string, error) {
	if dep.OAuth == nil {
		return dep.Key, nil
	}
	if time.Until(dep.OAuth.ExpiresAt) > oauthlogin.RefreshSkew {
		return dep.OAuth.AccessToken, nil
	}
	release, err := acquireTokenLock(ctx, path)
	if err != nil {
		return "", err
	}
	defer release()
	file, err := config.LoadWithInsecure(path, nil, insecure)
	if err != nil {
		return "", &exit.CodedError{Code: exit.ConfigFile, Msg: err.Error(), Wrapped: err}
	}
	var cur *config.Profile
	if file != nil {
		cur = file.Profiles[name]
	}
	if cur == nil || cur.OAuth == nil {
		return "", &exit.CodedError{
			Code: exit.General, Msg: fmt.Sprintf("profile %q has no login; run `ach-cli login`", name),
		}
	}
	tok, updated, err := (&oauthlogin.Client{BaseURL: cur.URL}).CurrentAccessToken(context.WithoutCancel(ctx), cur.OAuth)
	if err != nil {
		// Only a dead session needs a login: a login replaces the user's
		// token at the identity provider for every other tool too.
		msg := fmt.Sprintf("oauth session: %v", err)
		var te *oauthlogin.TokenError
		switch {
		case oauthlogin.LoginRequired(err):
			msg += "; run `ach-cli login`"
		case !errors.As(err, &te) || te.Description == "":
			msg += "; retry"
		}
		return "", &exit.CodedError{Code: exit.General, Msg: msg, Wrapped: err}
	}
	if updated != nil {
		cur.OAuth = updated
		if err := config.SaveInsecure(path, file, insecure); err != nil {
			return "", &exit.CodedError{Code: exit.ConfigFile, Msg: err.Error(), Wrapped: err}
		}
	}
	dep.OAuth = cur.OAuth
	return tok, nil
}

// tokenLockTimeout bounds the wait for a concurrent refresh.
const tokenLockTimeout = 30 * time.Second

// acquireTokenLock takes the lock every token refresh runs under, beside the
// profile file at path.
func acquireTokenLock(ctx context.Context, path string) (func(), error) {
	lease, err := lock.NewLocker(filepath.Join(filepath.Dir(path), "token.lock")).
		Acquire(ctx, lock.AcquireWithTimeout, tokenLockTimeout)
	if err != nil {
		return nil, &exit.CodedError{Code: exit.General, Msg: fmt.Sprintf("token: %v", err), Wrapped: err}
	}
	return func() { _ = lease.Release() }, nil
}

// classifyBearer is keys.ClassifyBearer with an OAuth access token (a JWS)
// reading as a pk_: it is the user's personal credential on every path
// (x-ach-environment on content GETs, the --environment gate, whoami's
// /platform/whoami branch).
func classifyBearer(bearer string) (keys.BearerPrefix, error) {
	if keys.LooksLikeJWS(bearer) {
		return keys.PrefixPk, nil
	}
	return keys.ClassifyBearer(bearer)
}
