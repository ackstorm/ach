// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package obsapi

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/litellm"
	"github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/obsapi"
	"github.com/ackstorm/ach/internal/platformapi/render"
	achteams "github.com/ackstorm/ach/internal/platformapi/teams"
)

// budgetDeps are what the Budgets page reads: LiteLLM's users, tags and tag
// spend, and ACH's per-person key ceilings. The page writes through the
// /platform/admin routes.
type budgetDeps struct {
	Users     func(context.Context) ([]litellm.UserInfo, error) // Teams are team ids, in join order
	Tags      func(context.Context) ([]litellm.TagInfoEntry, error)
	TagsSpend func(context.Context, map[string]time.Time, time.Time) (map[string]float64, error)
	MaxKeys   func(context.Context) (map[string]int, error)
	// Departments is the ordered list teams.Primary reads (ACH_TEAMS_DEPARTMENTS).
	Departments    []string
	DefaultMaxKeys int
	spend          *spendCache
}

// spendTTL is how long a tag spend read is served again. Spend moves slowly
// and its read is the page's expensive one; what an admin edits on the page
// (budgets, primary teams, key ceilings) is read live.
const spendTTL = 5 * time.Minute

// spendCache keeps the last spend read with the question it answered: each
// tag's first counted day. A budget set on the page moves that day, so the
// next read is a fresh one.
type spendCache struct {
	mu    sync.Mutex
	at    time.Time
	since map[string]string
	spend map[string]float64
}

func (c *spendCache) get(now time.Time, since map[string]string, read func() (map[string]float64, error)) (map[string]float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.spend != nil && now.Sub(c.at) < spendTTL && maps.Equal(c.since, since) {
		return c.spend, nil
	}
	s, err := read()
	if err != nil {
		return nil, err
	}
	c.spend, c.since, c.at = s, since, now
	return s, nil
}

// charge is one person and the team their spend is charged to.
type charge struct {
	Email   string
	Teams   []string // aliases in join order, ACH's shell teams left out
	Primary string   // "" when they belong to no team
	Fixed   bool     // an admin fixed Primary; false: the automatic rule chose it
}

// charges applies teams.Primary to every LiteLLM user that is a person, the
// way the forwarder does per request.
func charges(users []litellm.UserInfo, teams []litellm.TeamListEntry, departments []string) []charge {
	alias := make(map[string]string, len(teams))
	for _, t := range teams {
		alias[t.TeamID] = cmp.Or(t.TeamAlias, t.TeamID)
	}
	out := []charge{}
	for _, u := range users {
		email := litellm.NormalizeEmail(u.UserID)
		if !strings.Contains(email, "@") {
			continue
		}
		c := charge{Email: email, Teams: []string{}}
		for _, id := range u.Teams {
			if a := alias[id]; a != "" && !isShellTeam(a) {
				c.Teams = append(c.Teams, a)
			}
		}
		c.Primary = achteams.Primary(u.PrimaryTeam(), departments, c.Teams)
		c.Fixed = c.Primary != "" && c.Primary == u.PrimaryTeam()
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b charge) int { return strings.Compare(a.Email, b.Email) })
	return out
}

func isShellTeam(alias string) bool {
	return strings.HasPrefix(alias, litellm.UserShellPrefix) || strings.HasPrefix(alias, litellm.ShellTeamPrefix)
}

type budgetState struct {
	MaxBudget      *float64 `json:"max_budget"` // null: no budget
	BudgetDuration string   `json:"budget_duration"`
	BudgetResetAt  string   `json:"budget_reset_at"`
	Spend          float64  `json:"spend"`
	SpendSince     string   `json:"spend_since"` // YYYY-MM-DD, UTC
}

type teamBudget struct {
	Name   string `json:"name"`
	People int    `json:"people"` // people whose spend is charged to it
	budgetState
}

type personBudget struct {
	Email       string   `json:"email"`
	Teams       []string `json:"teams"`
	PrimaryTeam string   `json:"primary_team"`
	Fixed       bool     `json:"fixed"`
	MaxKeys     *int     `json:"max_keys"` // null: the default applies
	budgetState
}

type budgetsReport struct {
	GeneratedAt    string         `json:"generated_at"`
	Departments    []string       `json:"departments"`
	DefaultMaxKeys int            `json:"default_max_keys"`
	Teams          []teamBudget   `json:"teams"`
	People         []personBudget `json:"people"`
}

// budgets serves the Budgets page: every team and every person with the
// budget on their tag, what they spent since that budget last reset (since
// the 1st of the month for a tag without one) and, per person, the team their
// spend is charged to and their key ceiling. Spend is up to spendTTL old.
func (d orgDeps) budgets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	reqID := middleware.RequestIDFromCtx(ctx)
	if _, ok := obsapi.OrgScopeFrom(w, r, d.Users != nil && d.MaxKeys != nil); !ok {
		return
	}
	var (
		users                              []litellm.UserInfo
		teams                              []litellm.TeamListEntry
		tags                               []litellm.TagInfoEntry
		maxKeys                            map[string]int
		userErr, teamErr, tagErr, limitErr error
		wg                                 sync.WaitGroup
	)
	wg.Go(func() { users, userErr = d.Users(ctx) })
	wg.Go(func() { teams, teamErr = d.Teams(ctx) })
	wg.Go(func() { tags, tagErr = d.Tags(ctx) })
	wg.Go(func() { maxKeys, limitErr = d.MaxKeys(ctx) })
	wg.Wait()
	unavailable := func(err error) {
		slog.ErrorContext(ctx, "organization budgets: a source failed", "request_id", reqID, "err", err)
		render.Error(w, http.StatusServiceUnavailable, audit.OutcomeNotReady, "budget sources unavailable", reqID)
	}
	if err := errors.Join(userErr, teamErr, tagErr, limitErr); err != nil {
		unavailable(err)
		return
	}

	now := time.Now()
	month := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	byName := make(map[string]litellm.TagInfoEntry, len(tags))
	for _, t := range tags {
		byName[t.Name] = t
	}
	starts, since := map[string]time.Time{}, map[string]string{}
	state := func(tag string) budgetState {
		s := budgetState{}
		start := month
		if e := byName[tag]; e.Budget != nil {
			s.MaxBudget, s.BudgetDuration, s.BudgetResetAt = &e.Budget.MaxBudget, e.Budget.BudgetDuration, e.Budget.BudgetResetAt
			if at, ok := e.SpendWindowStart(); ok {
				start = at
			}
		}
		s.SpendSince = litellm.SpendStartDay(start, now)
		starts[tag], since[tag] = start, s.SpendSince
		return s
	}

	rep := budgetsReport{
		GeneratedAt: now.UTC().Format(time.RFC3339), Departments: append([]string{}, d.Departments...),
		DefaultMaxKeys: d.DefaultMaxKeys, Teams: []teamBudget{}, People: []personBudget{},
	}
	charged := map[string]int{}
	for _, c := range charges(users, teams, d.Departments) {
		p := personBudget{Email: c.Email, Teams: c.Teams, PrimaryTeam: c.Primary, Fixed: c.Fixed,
			budgetState: state(litellm.UserBudgetTag(c.Email))}
		if n, ok := maxKeys[c.Email]; ok {
			p.MaxKeys = &n
		}
		charged[c.Primary]++
		rep.People = append(rep.People, p)
	}
	for _, t := range teams {
		if t.TeamAlias != "" && !isShellTeam(t.TeamAlias) {
			rep.Teams = append(rep.Teams, teamBudget{Name: t.TeamAlias, People: charged[t.TeamAlias],
				budgetState: state(litellm.TeamBudgetTag(t.TeamAlias))})
		}
	}
	slices.SortFunc(rep.Teams, func(a, b teamBudget) int { return strings.Compare(a.Name, b.Name) })

	spend, err := d.spend.get(now, since, func() (map[string]float64, error) { return d.TagsSpend(ctx, starts, now) })
	if err != nil {
		unavailable(err)
		return
	}
	for i := range rep.Teams {
		rep.Teams[i].Spend = spend[litellm.TeamBudgetTag(rep.Teams[i].Name)]
	}
	for i := range rep.People {
		rep.People[i].Spend = spend[litellm.UserBudgetTag(rep.People[i].Email)]
	}
	render.JSON(w, http.StatusOK, rep)
}
