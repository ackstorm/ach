// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"time"

	"github.com/go-logr/logr"

	"github.com/ackstorm/ach/internal/litellm"
	achmetrics "github.com/ackstorm/ach/internal/metrics"
)

const (
	organizationBudgetInterval = time.Minute
	// After a failed pass: at start the LiteLLM connection takes a few seconds.
	organizationBudgetRetry = 5 * time.Second
)

// OrganizationBudget keeps the install-wide ceiling on LiteLLM's
// "organization" tag, which the forwarder stamps on every ACH caller's
// request, and exports its spend. The configured value is written again on
// every pass, so a budget edited in LiteLLM goes back to it.
//
// A failed pass is logged and leaves the last gauge values in place.
type OrganizationBudget struct {
	Budget  litellm.TagBudget
	LiteLLM litellm.Client
	Metrics *achmetrics.OperatorCollectors
	Log     logr.Logger
}

// Start syncs at once, then every organizationBudgetInterval, or sooner after
// a failure.
func (o *OrganizationBudget) Start(ctx context.Context) error {
	for {
		wait := organizationBudgetInterval
		if err := o.sync(ctx, time.Now()); err != nil {
			o.Log.Error(err, "sync the organization budget")
			wait = organizationBudgetRetry
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func (o *OrganizationBudget) sync(ctx context.Context, now time.Time) error {
	if err := o.LiteLLM.UpsertTagBudget(ctx, litellm.OrganizationBudgetTag, o.Budget); err != nil {
		return err
	}
	o.Metrics.OrganizationBudgetMax.WithLabelValues().Set(o.Budget.MaxBudget)
	entry, err := o.LiteLLM.TagInfo(ctx, litellm.OrganizationBudgetTag)
	if err != nil || entry == nil {
		return err
	}
	start, ok := entry.SpendWindowStart()
	if !ok {
		o.Log.Info("organization budget spend window unreadable")
		return nil
	}
	spend, _, err := o.LiteLLM.TagSpend(ctx, litellm.OrganizationBudgetTag, start, now)
	if err != nil {
		return err
	}
	o.Metrics.OrganizationBudgetSpend.WithLabelValues().Set(spend)
	return nil
}
