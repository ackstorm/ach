// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ackstorm/ach/internal/litellm"
	core "github.com/ackstorm/ach/internal/observability/evidence"
)

// OrgUsage reads everyone's LiteLLM gateway metrics from Thanos for the
// organization view: tokens, prompt-cache reads and writes, spend and requests
// over the last N complete UTC days. LiteLLM labels each series with the key's
// team alias, which tells people (their ach-user-<email> shell team) from
// Environment keys (ach-env-<name>); other traffic has no ACH team. Values are
// extrapolated counter increases, so they are estimates, never a bill. Thanos
// keeps about 35 days, so a window stops at 31.

// The kinds of gateway traffic.
const (
	kindPeople = "people"
	kindAgents = "agents"
	kindOther  = "other"
)

// notMCP keeps MCP tool calls, which LiteLLM labels model="MCP: ...", out of every query.
const notMCP = `{model!~"MCP: .*"}`

// Earlier returns the earlier of two times.
func Earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// OrgUsageMaxDays is the widest window Thanos retention allows.
const OrgUsageMaxDays = 31

// usageMetrics are the LiteLLM counters each report sums, in UsageTotals order.
// LiteLLM also files MCP tool calls under model "MCP: <server>.<tool>"; they
// are not model traffic (notMCP keeps them out).
var usageMetrics = []string{
	"litellm_input_tokens_metric_total",
	"litellm_provider_cache_read_input_tokens_metric_total",
	"litellm_provider_cache_creation_input_tokens_metric_total",
	"litellm_output_tokens_metric_total",
	"litellm_spend_metric_total",
	"litellm_request_total_latency_metric_count",
}

// UsageTotals sums one slice of traffic. Input includes the cache reads and writes.
type UsageTotals struct {
	InputTokens      float64 `json:"input_tokens"`
	CacheReadTokens  float64 `json:"cache_read_tokens"`
	CacheWriteTokens float64 `json:"cache_write_tokens"`
	OutputTokens     float64 `json:"output_tokens"`
	Cost             float64 `json:"cost"`
	Requests         float64 `json:"requests"`
}

// add adds v to the field of usageMetrics[metric].
func (u *UsageTotals) add(metric int, v float64) {
	switch metric {
	case 0:
		u.InputTokens += v
	case 1:
		u.CacheReadTokens += v
	case 2:
		u.CacheWriteTokens += v
	case 3:
		u.OutputTokens += v
	case 4:
		u.Cost += v
	case 5:
		u.Requests += v
	}
}

// of returns the totals of one kind of traffic.
func (d *UsageDay) of(kind string) *UsageTotals {
	switch kind {
	case kindPeople:
		return &d.People
	case kindAgents:
		return &d.Agents
	}
	return &d.Other
}

// UsageDay is one complete UTC day, by kind of traffic.
type UsageDay struct {
	Date   string      `json:"date"`
	People UsageTotals `json:"people"`
	Agents UsageTotals `json:"agents"`
	Other  UsageTotals `json:"other"`
}

type UsageModel struct {
	Model string `json:"model"`
	UsageTotals
}

type UsageEnvironment struct {
	Environment string `json:"environment"`
	UsageTotals
}

type OrgUsageReport struct {
	Days  int    `json:"days"`
	Start string `json:"start"` // first day, YYYY-MM-DD
	End   string `json:"end"`   // last day, YYYY-MM-DD
	// State is derived, partial (a read failed or Thanos warned) or not_instrumented.
	State        string             `json:"state"`
	Reason       *string            `json:"reason"`
	People       UsageTotals        `json:"people"`
	Agents       UsageTotals        `json:"agents"`
	Other        UsageTotals        `json:"other"`
	Daily        []UsageDay         `json:"daily"`
	Models       []UsageModel       `json:"models"`
	Environments []UsageEnvironment `json:"environments"`
}

// kind sorts a team alias into people, agents or other.
func kind(alias string) string {
	switch {
	case strings.HasPrefix(alias, litellm.UserShellPrefix):
		return kindPeople
	case strings.HasPrefix(alias, litellm.ShellTeamPrefix):
		return kindAgents
	}
	return kindOther
}

// OrgUsage sums the window of whole UTC days, up to now when it ends later:
// totals include today so far, the daily series complete days only. A team
// scope keeps the series whose key owner (label user) is a member. It refuses
// any scope but an organization or team one; a nil *Thanos reports not_instrumented.
func (t *Thanos) OrgUsage(ctx context.Context, s core.Scope, w core.Window, now time.Time) (OrgUsageReport, error) {
	if !s.Org() {
		return OrgUsageReport{}, core.ErrNoScope
	}
	days := int(w.End.Sub(w.Start).Hours() / 24)
	if !w.Valid() || days < 1 || days > OrgUsageMaxDays {
		return OrgUsageReport{}, core.ErrInvalidArgument
	}
	first, at := w.Start.UTC(), Earlier(w.End, now).UTC()
	lastDay := Earlier(w.End, now.UTC().Truncate(24*time.Hour)) // the last midnight a daily point may end on
	rep := OrgUsageReport{Days: days, Start: first.Format(time.DateOnly), End: w.End.AddDate(0, 0, -1).Format(time.DateOnly),
		State: stateDerived, Daily: make([]UsageDay, days), Models: []UsageModel{}, Environments: []UsageEnvironment{}}
	for i := range rep.Daily {
		rep.Daily[i].Date = first.AddDate(0, 0, i).Format(time.DateOnly)
	}
	if t == nil {
		rep.State, rep.Reason = stateNotInstrumented, core.Ptr("not_configured")
		return rep, nil
	}
	matcher := notMCP
	if members, team := s.Members(); team {
		if len(members) == 0 {
			return rep, nil
		}
		quoted := make([]string, len(members))
		for i, m := range members {
			quoted[i] = regexp.QuoteMeta(m)
		}
		matcher = `{model!~"MCP: .*",user=~` + strconv.Quote("^(?:"+strings.Join(quoted, "|")+")$") + `}`
	}
	span := strconv.Itoa(int(at.Sub(first).Seconds())) + "s"

	type result struct {
		res    []promSample
		warned bool
		err    error
	}
	totals := make([]result, len(usageMetrics))
	daily := make([]result, len(usageMetrics))
	var wg sync.WaitGroup
	for i, m := range usageMetrics {
		wg.Go(func() {
			r := &totals[i]
			r.res, r.warned, r.err = t.query(ctx, fmt.Sprintf("sum by (team_alias, model) (increase(%s%s[%s]))", m, matcher, span), at)
		})
		// Each point is the 24 h ending at a midnight: the point at day i+1 is day i.
		if lastDay.After(first) {
			wg.Go(func() {
				r := &daily[i]
				r.res, r.warned, r.err = t.queryRange(ctx, fmt.Sprintf("sum by (team_alias) (increase(%s%s[1d]))", m, matcher), first.AddDate(0, 0, 1), lastDay, 24*time.Hour)
			})
		}
	}
	wg.Wait()

	models := map[string]*UsageModel{}
	envs := map[string]*UsageEnvironment{}
	for i, r := range totals {
		if r.err != nil {
			rep.State, rep.Reason = core.StatePartial, core.Ptr(core.SourceUnavailable)
			continue
		}
		if r.warned {
			rep.State, rep.Reason = core.StatePartial, core.Ptr("source_partial")
		}
		for _, smp := range r.res {
			v, ok := sampleValue(smp.Value)
			if !ok {
				continue
			}
			alias := smp.Metric["team_alias"]
			switch kind(alias) {
			case "people":
				rep.People.add(i, v)
			case "agents":
				rep.Agents.add(i, v)
				name := strings.TrimPrefix(alias, litellm.ShellTeamPrefix)
				if envs[name] == nil {
					envs[name] = &UsageEnvironment{Environment: name}
				}
				envs[name].add(i, v)
			default:
				rep.Other.add(i, v)
			}
			name := smp.Metric["model"]
			if models[name] == nil {
				models[name] = &UsageModel{Model: name}
			}
			models[name].add(i, v)
		}
	}
	for i, r := range daily {
		if r.err != nil {
			rep.State, rep.Reason = core.StatePartial, core.Ptr(core.SourceUnavailable)
			continue
		}
		for _, smp := range r.res {
			for _, pt := range smp.Values {
				ts, _ := pt[0].(float64)
				v, ok := sampleValue(pt)
				day := int(time.Unix(int64(ts), 0).UTC().Sub(first).Hours()/24) - 1
				if !ok || day < 0 || day >= days {
					continue
				}
				rep.Daily[day].of(kind(smp.Metric["team_alias"])).add(i, v)
			}
		}
	}
	for _, m := range models {
		rep.Models = append(rep.Models, *m)
	}
	for _, e := range envs {
		rep.Environments = append(rep.Environments, *e)
	}
	slices.SortFunc(rep.Models, func(a, b UsageModel) int { return cmp.Compare(b.Cost, a.Cost) })
	slices.SortFunc(rep.Environments, func(a, b UsageEnvironment) int { return cmp.Compare(b.Cost, a.Cost) })
	return rep, nil
}
