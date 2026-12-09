// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	core "github.com/ackstorm/ach/internal/observability/evidence"
)

// Coding reads the caller's own coding-tool metrics from Thanos: what Claude
// Code exports over OTLP (`ach-cli environment hydrate -g --telemetry`) and the
// forwarder relays with user.email stamped from the caller's credential.
// Prometheus stores those exports as raw deltas, so every query sums samples
// with sum_over_time; rate and increase would read them as cumulative. Cost and
// tokens are Claude Code's own estimates, not the gateway's accounting.

// CodingReport is the caller's coding-tool activity over the window.
type CodingReport struct {
	Sessions     Metric    `json:"sessions"`
	ActiveTime   Metric    `json:"active_time"`
	LinesAdded   Metric    `json:"lines_added"`
	LinesRemoved Metric    `json:"lines_removed"`
	Commits      Metric    `json:"commits"`
	PullRequests Metric    `json:"pull_requests"`
	Cost         Metric    `json:"cost"`
	Tokens       Metric    `json:"tokens"`
	Edits        Breakdown `json:"edits"`        // by tool_name, decision, language
	ModelCost    Breakdown `json:"model_cost"`   // by model
	ModelTokens  Breakdown `json:"model_tokens"` // by model, type
}

// Breakdown is one query's series, each with the labels it was grouped by.
type Breakdown struct {
	State  string         `json:"state"` // derived | partial | not_instrumented
	Reason *string        `json:"reason"`
	Rows   []BreakdownRow `json:"rows"`
}

type BreakdownRow struct {
	Labels map[string]string `json:"labels"`
	Value  float64           `json:"value"`
}

// %[1]s is the quoted email, %[2]s the range. Each query names the caller's
// label alone, like performanceQueries.
var codingQueries = []struct{ name, unit, promql string }{
	{"sessions", "count", `sum(sum_over_time(claude_code_session_count_total{user_email=%[1]s}[%[2]s]))`},
	{"active_time", "seconds", `sum(sum_over_time(claude_code_active_time_seconds_total{user_email=%[1]s}[%[2]s]))`},
	{"lines_added", "count", `sum(sum_over_time(claude_code_lines_of_code_count_total{user_email=%[1]s,type="added"}[%[2]s]))`},
	{"lines_removed", "count", `sum(sum_over_time(claude_code_lines_of_code_count_total{user_email=%[1]s,type="removed"}[%[2]s]))`},
	{"commits", "count", `sum(sum_over_time(claude_code_commit_count_total{user_email=%[1]s}[%[2]s]))`},
	{"pull_requests", "count", `sum(sum_over_time(claude_code_pull_request_count_total{user_email=%[1]s}[%[2]s]))`},
	{"cost", "usd", `sum(sum_over_time(claude_code_cost_usage_USD_total{user_email=%[1]s}[%[2]s]))`},
	{"tokens", "tokens", `sum(sum_over_time(claude_code_token_usage_tokens_total{user_email=%[1]s}[%[2]s]))`},
}

var codingBreakdowns = []string{
	`sum by (tool_name, decision, language) (sum_over_time(claude_code_code_edit_tool_decision_total{user_email=%[1]s}[%[2]s]))`,
	`sum by (model) (sum_over_time(claude_code_cost_usage_USD_total{user_email=%[1]s}[%[2]s]))`,
	`sum by (model, type) (sum_over_time(claude_code_token_usage_tokens_total{user_email=%[1]s}[%[2]s]))`,
}

// Coding reads the caller's coding-tool metrics (see Thanos.Coding).
func (r *Reader) Coding(ctx context.Context, s core.Scope, w core.Window) (CodingReport, error) {
	return r.metrics.Coding(ctx, s, w)
}

func (t *Thanos) Coding(ctx context.Context, s core.Scope, w core.Window) (CodingReport, error) {
	at, window, err := metricsWindow(s, w)
	if err != nil {
		return CodingReport{}, err
	}
	subject := strconv.Quote(s.Email())
	metrics := make([]Metric, len(codingQueries))
	breakdowns := make([]Breakdown, len(codingBreakdowns))
	var wg sync.WaitGroup
	for i, q := range codingQueries {
		metrics[i] = Metric{Unit: q.unit, Window: window, Source: "thanos", EvaluatedAt: at.Format(time.RFC3339), State: "not_instrumented", Reason: core.Ptr("not_configured")}
		if t == nil {
			continue
		}
		wg.Go(func() {
			m := &metrics[i]
			m.Value, m.State, m.Reason = t.instant(ctx, fmt.Sprintf(q.promql, subject, window), at)
		})
	}
	for i, q := range codingBreakdowns {
		breakdowns[i] = Breakdown{State: "not_instrumented", Reason: core.Ptr("not_configured"), Rows: []BreakdownRow{}}
		if t == nil {
			continue
		}
		wg.Go(func() { breakdowns[i] = t.breakdown(ctx, fmt.Sprintf(q, subject, window), at) })
	}
	wg.Wait()
	return CodingReport{
		Sessions: metrics[0], ActiveTime: metrics[1], LinesAdded: metrics[2], LinesRemoved: metrics[3],
		Commits: metrics[4], PullRequests: metrics[5], Cost: metrics[6], Tokens: metrics[7],
		Edits: breakdowns[0], ModelCost: breakdowns[1], ModelTokens: breakdowns[2],
	}, nil
}

// breakdown reads one grouped query, largest first. No series is partial with
// a reason, never an empty "nothing happened": a missing metric looks the same.
func (t *Thanos) breakdown(ctx context.Context, query string, at time.Time) Breakdown {
	res, warned, err := t.query(ctx, query, at)
	if err != nil {
		return Breakdown{State: core.StatePartial, Reason: core.Ptr(core.SourceUnavailable), Rows: []BreakdownRow{}}
	}
	out := Breakdown{State: stateDerived, Rows: []BreakdownRow{}}
	if warned {
		out.State, out.Reason = core.StatePartial, core.Ptr("source_partial")
	}
	for _, r := range res {
		if v, ok := sampleValue(r.Value); ok && v > 0 {
			out.Rows = append(out.Rows, BreakdownRow{Labels: r.Metric, Value: v})
		}
	}
	if len(out.Rows) == 0 {
		out.State, out.Reason = core.StatePartial, core.Ptr("no_series")
	}
	sort.Slice(out.Rows, func(i, j int) bool { return out.Rows[i].Value > out.Rows[j].Value })
	return out
}

// metricsWindow validates the scope and window and returns the evaluation
// time (the window end, capped at now) and the PromQL range covering it.
func metricsWindow(s core.Scope, w core.Window) (time.Time, string, error) {
	if !s.Valid() {
		return time.Time{}, "", core.ErrNoScope
	}
	if !w.Valid() {
		return time.Time{}, "", core.ErrInvalidArgument
	}
	// A quote or backslash would let the subject escape its label matcher.
	if strings.ContainsAny(s.Email(), "\"\\\n") {
		return time.Time{}, "", core.ErrNoScope
	}
	at := w.End
	if now := time.Now().UTC(); now.Before(at) {
		at = now
	}
	span := at.Sub(w.Start)
	if span <= 0 {
		return time.Time{}, "", core.ErrInvalidArgument
	}
	return at, strconv.Itoa(int(span.Seconds())) + "s", nil
}
