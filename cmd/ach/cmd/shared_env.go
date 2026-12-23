// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/ackstorm/ach/internal/keystore"
	"github.com/ackstorm/ach/internal/litellm"
)

// trustedIdPFromEnv reads ACH_TRUSTED_IDP_{ISSUER,AUDIENCES,CLAIM}, nil when
// there is no issuer, and ACH_TRUSTED_IDP_PROVISION_URL: the platform-api base
// URL where the forwarder has a user without an ACH identity set up, empty
// when only an ACH sign-in does that.
func trustedIdPFromEnv() (*keystore.IdPConfig, string, error) {
	provision := strings.TrimSpace(os.Getenv("ACH_TRUSTED_IDP_PROVISION_URL"))
	iss := strings.TrimSpace(os.Getenv("ACH_TRUSTED_IDP_ISSUER"))
	if iss == "" {
		if provision != "" {
			return nil, "", errors.New("ACH_TRUSTED_IDP_PROVISION_URL needs ACH_TRUSTED_IDP_ISSUER")
		}
		return nil, "", nil
	}
	if provision != "" && !strings.HasPrefix(provision, "http://") && !strings.HasPrefix(provision, "https://") {
		return nil, "", errors.New("ACH_TRUSTED_IDP_PROVISION_URL must be http(s)://")
	}
	var auds []string
	raw := cmp.Or(os.Getenv("ACH_TRUSTED_IDP_AUDIENCES"), "[]")
	if err := json.Unmarshal([]byte(raw), &auds); err != nil || len(auds) == 0 {
		return nil, "", errors.New("ACH_TRUSTED_IDP_AUDIENCES: a non-empty JSON list is required " +
			"when ACH_TRUSTED_IDP_ISSUER is set")
	}
	claim := cmp.Or(strings.TrimSpace(os.Getenv("ACH_TRUSTED_IDP_CLAIM")), "email")
	if provision != "" && claim != "email" {
		// The value becomes a new account's email: any other claim would give one
		// person a second identity, past a revoke of the first.
		return nil, "", fmt.Errorf("ACH_TRUSTED_IDP_PROVISION_URL needs ACH_TRUSTED_IDP_CLAIM email, not %q", claim)
	}
	return &keystore.IdPConfig{Issuer: iss, Audiences: auds, Claim: claim}, provision, nil
}

// organizationBudgetFromEnv reads ACH_ORGANIZATION_{MAX_BUDGET,BUDGET_DURATION}:
// the ceiling on the whole install's spend, nil when unset. It never resets
// unless a duration says so.
func organizationBudgetFromEnv() (*litellm.TagBudget, error) {
	raw := strings.TrimSpace(os.Getenv("ACH_ORGANIZATION_MAX_BUDGET"))
	if raw == "" {
		return nil, nil
	}
	limit, err := strconv.ParseFloat(raw, 64)
	if err != nil || limit < 0 || math.IsNaN(limit) || math.IsInf(limit, 0) {
		return nil, fmt.Errorf("ACH_ORGANIZATION_MAX_BUDGET %q: want a non-negative amount in USD", raw)
	}
	duration := cmp.Or(strings.TrimSpace(os.Getenv("ACH_ORGANIZATION_BUDGET_DURATION")), litellm.NoBudgetReset)
	if !litellm.ValidBudgetDuration(duration) {
		return nil, fmt.Errorf("ACH_ORGANIZATION_BUDGET_DURATION %q: want a period such as 30d, or none", duration)
	}
	return &litellm.TagBudget{MaxBudget: limit, BudgetDuration: duration}, nil
}
