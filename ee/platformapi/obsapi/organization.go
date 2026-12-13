// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/observability/evidence"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/obsapi"
	"github.com/ackstorm/ach/internal/platformapi/render"

	eeevidence "github.com/ackstorm/ach/ee/observability/evidence"
)

// The organization routes, admins only. Every one takes the window
// (?start=&end=, YYYY-MM-DD, default the last 30 days, at most 31) and ?team=
// (a department: a LiteLLM team people join through SSO). With a team, a row
// counts when its user, the key's owner, is a member.
const (
	pathOrganization               = "/platform/observability/organization"
	pathOrganizationTeams          = "/platform/observability/organization/teams"
	pathOrganizationUsage          = "/platform/observability/organization/usage"
	pathOrganizationPatterns       = "/platform/observability/organization/patterns"
	pathOrganizationContext        = "/platform/observability/organization/context"
	pathOrganizationWorkloads      = "/platform/observability/organization/workloads"
	pathOrganizationLatency        = "/platform/observability/organization/latency"
	pathOrganizationClassification = "/platform/observability/organization/classification"
	pathOrganizationBudgets        = "/platform/observability/organization/budgets"
)

var organizationPaths = []string{pathOrganization, pathOrganizationTeams, pathOrganizationUsage, pathOrganizationPatterns,
	pathOrganizationContext, pathOrganizationWorkloads, pathOrganizationLatency, pathOrganizationClassification, pathOrganizationBudgets}

// orgDeps are the organization view's sources; a nil ClickHouse reader leaves
// its funcs nil (not configured).
type orgDeps struct {
	Activity func(context.Context, evidence.Scope, time.Time, evidence.Window) (eeevidence.OrgActivity, error)
	Members  func(context.Context) ([]Member, error)
	KeyRefs  func(context.Context) ([]EnvironmentKeyRef, error)
	Teams    func(context.Context) ([]litellm.TeamListEntry, error) // nil: teams unavailable
	// DefaultTeams every user joins at login; they are not departments.
	DefaultTeams []string
	// Usage reads the gateway metrics from Thanos; a nil *Thanos answers not_instrumented.
	Usage    func(context.Context, evidence.Scope, evidence.Window, time.Time) (eeevidence.OrgUsageReport, error)
	Patterns func(context.Context, evidence.Scope, evidence.Window) (eeevidence.OrgPatternsReport, error)
	// The caller's own reports, read at organization (or team) scope.
	Context        func(context.Context, evidence.Scope, evidence.Window) (eeevidence.ContextReport, error)
	Workloads      func(context.Context, evidence.Scope, evidence.Window) (eeevidence.WorkloadReport, error)
	Latency        func(context.Context, evidence.Scope, evidence.Window) (eeevidence.LatencyReport, error)
	Classification func(context.Context, evidence.Scope, evidence.Window) (eeevidence.ClassificationReport, error)
	budgetDeps
}

func (d orgDeps) mount(r interface {
	Get(string, http.HandlerFunc)
}) {
	cached := (&reportCache{}).cached
	r.Get(pathOrganization, cached(d.organization))
	r.Get(pathOrganizationTeams, cached(d.teams))
	r.Get(pathOrganizationUsage, cached(orgReport(d, d.Usage != nil, func(ctx context.Context, s evidence.Scope, w evidence.Window) (eeevidence.OrgUsageReport, error) {
		return d.Usage(ctx, s, w, time.Now())
	})))
	r.Get(pathOrganizationPatterns, cached(orgReport(d, d.Patterns != nil, d.Patterns)))
	r.Get(pathOrganizationContext, cached(orgReport(d, d.Context != nil, d.Context)))
	r.Get(pathOrganizationWorkloads, cached(orgReport(d, d.Workloads != nil, d.Workloads)))
	r.Get(pathOrganizationLatency, cached(orgReport(d, d.Latency != nil, d.Latency)))
	r.Get(pathOrganizationClassification, cached(orgReport(d, d.Classification != nil, d.Classification)))
	// Budgets keeps its own cache: only its spend read may be old.
	r.Get(pathOrganizationBudgets, d.budgets)
}

// departments lists the teams that stand for a department: not ACH's own
// per-user and per-Environment shell teams, nor the default teams every user
// joins. Members are people (emails): LiteLLM's default_user_id is no one, and
// a team without people is left out.
func (d orgDeps) departments(teams []litellm.TeamListEntry) []eeevidence.OrgTeam {
	out := []eeevidence.OrgTeam{}
	for _, t := range teams {
		if t.TeamAlias == "" || strings.HasPrefix(t.TeamAlias, litellm.UserShellPrefix) || strings.HasPrefix(t.TeamAlias, litellm.ShellTeamPrefix) || slices.Contains(d.DefaultTeams, t.TeamAlias) {
			continue
		}
		people := slices.DeleteFunc(t.MemberEmails(), func(m string) bool { return !strings.Contains(m, "@") })
		if len(people) > 0 {
			out = append(out, eeevidence.OrgTeam{Name: t.TeamAlias, Members: people})
		}
	}
	return out
}

// request applies the admin guard and reads the window and the team. With
// ?team=, the scope narrows to its members, returned too. It writes the
// rejection itself and reports whether to go on.
func (d orgDeps) request(w http.ResponseWriter, r *http.Request, configured bool) (evidence.Scope, evidence.Window, []string, bool) {
	reqID := middleware.RequestIDFromCtx(r.Context())
	s, ok := obsapi.OrgScopeFrom(w, r, configured)
	if !ok {
		return s, evidence.Window{}, nil, false
	}
	win, err := obsapi.ParseWindow(r, time.Now())
	if err != nil {
		render.Error(w, http.StatusBadRequest, "invalid_argument", err.Error(), reqID)
		return s, win, nil, false
	}
	name := r.URL.Query().Get("team")
	if name == "" {
		return s, win, nil, true
	}
	if d.Teams == nil {
		render.Error(w, http.StatusServiceUnavailable, audit.OutcomeNotReady, "teams are not available", reqID)
		return s, win, nil, false
	}
	teams, err := d.Teams(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "organization: team read failed", "request_id", reqID, "err", err)
		render.Error(w, http.StatusServiceUnavailable, audit.OutcomeNotReady, "teams are not available", reqID)
		return s, win, nil, false
	}
	for _, t := range d.departments(teams) {
		if t.Name == name {
			return evidence.NewTeamScope(t.Members), win, t.Members, true
		}
	}
	render.Error(w, http.StatusBadRequest, "invalid_argument", "unknown team", reqID)
	return s, win, nil, false
}

// orgReport serves one window report at organization or team scope.
func orgReport[T any](d orgDeps, configured bool, get func(context.Context, evidence.Scope, evidence.Window) (T, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, win, _, ok := d.request(w, r, configured)
		if !ok {
			return
		}
		out, err := get(r.Context(), s, win)
		if err != nil {
			reqID := middleware.RequestIDFromCtx(r.Context())
			slog.ErrorContext(r.Context(), "organization report: read failed", "path", r.URL.Path, "request_id", reqID, "err", err)
			obsapi.WriteErr(w, err, reqID)
			return
		}
		render.JSON(w, http.StatusOK, out)
	}
}

// teams lists the departments a page can filter by, with their sizes.
func (d orgDeps) teams(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.RequestIDFromCtx(r.Context())
	if _, ok := obsapi.OrgScopeFrom(w, r, true); !ok {
		return
	}
	type team struct {
		Name    string `json:"name"`
		Members int    `json:"members"`
	}
	out := []team{}
	if d.Teams != nil {
		teams, err := d.Teams(r.Context())
		if err != nil {
			slog.ErrorContext(r.Context(), "organization: team read failed", "request_id", reqID, "err", err)
			render.Error(w, http.StatusServiceUnavailable, audit.OutcomeNotReady, "teams are not available", reqID)
			return
		}
		for _, t := range d.departments(teams) {
			out = append(out, team{Name: t.Name, Members: len(t.Members)})
		}
	}
	slices.SortFunc(out, func(a, b team) int { return strings.Compare(a.Name, b.Name) })
	render.JSON(w, http.StatusOK, out)
}

// organization serves the admin view of every member: Postgres says who signed
// in, ClickHouse what they did, LiteLLM which teams they belong to. A failed
// team read only nulls the teams; any other failure is 503. With a team, only
// its members are listed.
func (d orgDeps) organization(w http.ResponseWriter, r *http.Request) {
	reqID := middleware.RequestIDFromCtx(r.Context())
	s, win, team, ok := d.request(w, r, d.Activity != nil && d.Members != nil)
	if !ok {
		return
	}
	now := time.Now()
	weeksEnd := eeevidence.Earlier(win.End, now)
	var (
		act                             eeevidence.OrgActivity
		members                         []Member
		refs                            []EnvironmentKeyRef
		teams                           []litellm.TeamListEntry
		users                           []litellm.UserInfo
		actErr, memErr, refErr, teamErr error
		wg                              sync.WaitGroup
	)
	ctx := r.Context()
	wg.Go(func() { act, actErr = d.Activity(ctx, s, weeksEnd, win) })
	wg.Go(func() { members, memErr = d.Members(ctx) })
	wg.Go(func() { refs, refErr = d.KeyRefs(ctx) })
	if d.Teams != nil && d.Users != nil {
		wg.Go(func() {
			if teams, teamErr = d.Teams(ctx); teamErr == nil {
				users, teamErr = d.Users(ctx)
			}
		})
	}
	wg.Wait()
	if err := errors.Join(actErr, memErr, refErr); err != nil {
		slog.ErrorContext(ctx, "organization: a source failed", "request_id", reqID, "err", err)
		render.Error(w, http.StatusServiceUnavailable, audit.OutcomeNotReady, "organization sources unavailable", reqID)
		return
	}
	in := make([]eeevidence.OrgMember, 0, len(members))
	for _, m := range members {
		if team == nil || slices.Contains(team, m.Email) {
			in = append(in, eeevidence.OrgMember{Email: m.Email, Joined: m.Joined, EnvironmentKeys: m.EnvironmentKeys})
		}
	}
	keys := make(map[string]eeevidence.OrgEnvironmentKey, len(refs))
	for _, k := range refs {
		keys[k.KeyID] = eeevidence.OrgEnvironmentKey{Environment: k.Environment, Owner: k.Owner}
	}
	var orgTeams []eeevidence.OrgTeam
	reason := ""
	switch {
	case d.Teams == nil || d.Users == nil:
		reason = "not_configured"
	case teamErr != nil:
		reason = "unavailable"
		w.Header().Set("Cache-Control", "no-store")
	default:
		orgTeams = d.departments(teams)
	}
	rep := eeevidence.BuildOrganization(now, weeksEnd, win, in, keys, orgTeams, reason, act)
	primary := map[string]string{}
	for _, c := range charges(users, teams, d.Departments) {
		primary[c.Email] = c.Primary
	}
	for i := range rep.People {
		rep.People[i].PrimaryTeam = primary[rep.People[i].Email]
	}
	render.JSON(w, http.StatusOK, rep)
}
