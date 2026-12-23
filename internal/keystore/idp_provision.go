// SPDX-License-Identifier: Apache-2.0

package keystore

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

// NewIdPProvision asks platform-api (its base URL) for the user's identity at
// POST /platform/oauth/provision, authenticated by the user's own token. One
// request per user is in flight: a chat page opens several at once. It outlives
// the caller, so a client that hangs up finds the account ready when it retries.
func NewIdPProvision(platformAPI string) IdPProvision {
	url := strings.TrimRight(platformAPI, "/") + "/platform/oauth/provision"
	client := &http.Client{Timeout: 40 * time.Second}
	var flight singleflight.Group
	return func(ctx context.Context, email, token string) error {
		done := flight.DoChan(email, func() (any, error) {
			req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodPost, url, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := client.Do(req)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrSetupPending, err)
			}
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusNoContent:
				return nil, nil
			case http.StatusForbidden:
				return nil, ErrLoginRequired
			}
			return nil, fmt.Errorf("%w: platform-api answered %d", ErrSetupPending, resp.StatusCode)
		})
		select {
		case r := <-done:
			return r.Err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
