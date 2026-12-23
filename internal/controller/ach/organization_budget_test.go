// SPDX-License-Identifier: Apache-2.0

package ach

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/litellm/litellmtest"
	achmetrics "github.com/ackstorm/ach/internal/metrics"
)

type orgTagFake struct {
	tagReadFake
	written map[string]litellm.TagBudget
	err     error
}

func (f *orgTagFake) UpsertTagBudget(_ context.Context, name string, b litellm.TagBudget) error {
	if f.err == nil {
		f.written[name] = b
	}
	return f.err
}

func TestOrganizationBudget(t *testing.T) {
	budget := litellm.TagBudget{MaxBudget: 1000, BudgetDuration: litellm.NoBudgetReset}
	fake := &orgTagFake{written: map[string]litellm.TagBudget{}, tagReadFake: tagReadFake{
		NoopClient: &litellmtest.NoopClient{Log: logr.Discard()},
		info: map[string]*litellm.TagInfoEntry{"organization": {CreatedAt: "2026-10-01T00:00:00Z",
			Budget: &litellm.TagBudget{MaxBudget: 1000}}},
		spend: map[string]float64{"organization": 420},
	}}
	m := achmetrics.NewOperatorCollectors(prometheus.NewRegistry())
	o := &OrganizationBudget{Budget: budget, LiteLLM: fake, Metrics: m, Log: logr.Discard()}
	if err := o.sync(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if fake.written["organization"] != budget {
		t.Fatalf("written: %+v", fake.written)
	}
	gauges := func() [2]float64 {
		return [2]float64{testutil.ToFloat64(m.OrganizationBudgetSpend.WithLabelValues()), testutil.ToFloat64(m.OrganizationBudgetMax.WithLabelValues())}
	}
	if got := gauges(); got != [2]float64{420, 1000} {
		t.Fatalf("gauges = %v", got)
	}
	fake.err = errors.New("litellm down")
	if err := o.sync(context.Background(), time.Now()); err == nil || gauges() != [2]float64{420, 1000} {
		t.Fatalf("a failed pass keeps the last values: %v %v", err, gauges())
	}
}
