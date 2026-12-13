// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	core "github.com/ackstorm/ach/internal/observability/evidence"
)

// The organization view (admins only): who signed in, who uses the platform and
// how much, over every person's generations. Two reads: twelve rolling weeks of
// activity per person (cheap: no metadata), and the usage window per person and
// key (reads the key id from the metadata arrays, about 2.5 s and 0.5 GB for 30
// days of production traffic).
const (
	OrgWeeks = 12
	week     = 7 * 24 * time.Hour
)

// orgWeeksSQL counts each person's activity per rolling week, bucket 0 being
// the seven days that end at {end}. Agent (Environment-key) traffic is
// included: the gateway records the key only since 2026-11-16.
const orgWeeksSQL = `
SELECT toUInt32(intDiv(dateDiff('second', source.start_time, parseDateTime64BestEffort({end:String}, 6, 'UTC')), 604800)) AS bucket,
       lower(user_id) AS user_id,
       uniqExactIf(ifNull(session_id, ''), ifNull(session_id, '') != '') AS sessions,
       count() AS requests,
       formatDateTime(max(source.start_time), '%Y-%m-%dT%H:%i:%SZ', 'UTC') AS last_seen
FROM default.events_full AS source FINAL
WHERE is_deleted = 0 AND (__SCOPE__)
  AND source.start_time >= parseDateTime64BestEffort({start:String}, 6, 'UTC')
  AND source.start_time < parseDateTime64BestEffort({end:String}, 6, 'UTC')
  AND type = 'GENERATION' AND position(user_id, '@') > 0
GROUP BY bucket, user_id
FORMAT JSON`

// orgUsageSQL sums the window per person and key: key_id is the Environment
// key (ekid_) for agent traffic and ” for the person's own. Maps are read
// through subquery aliases (the column grants miss the subcolumn rewrite).
const orgUsageSQL = `
SELECT user_id, key_id,
       formatDateTime(max(t), '%Y-%m-%dT%H:%i:%SZ', 'UTC') AS last_seen,
       arraySort(groupUniqArray(toString(toDate(t)))) AS active_dates,
       uniqExactIf(sid, sid != '') AS sessions,
       count() AS requests,
       countIf(spend = 0) AS zero_cost_requests,
       sum(inp) AS input_tokens, sum(cached) AS cached_tokens, sum(outp) AS output_tokens, sum(spend) AS cost
FROM (
  SELECT lower(user_id) AS user_id, ifNull(session_id, '') AS sid, start_time AS t,
         if(startsWith(alias, 'ekid_'), alias, '') AS key_id,
         if(mapContains(u, 'total'), toInt64(u['total']) - toInt64(u['output']) - toInt64(u['output_reasoning_tokens']), toInt64(u['input'])) AS inp,
         toInt64(u['input_cached_tokens']) AS cached, toInt64(u['output']) AS outp, toFloat64(c['total']) AS spend
  FROM (SELECT user_id, session_id, start_time, usage_details AS u, cost_details AS c,
               metadata_values[indexOf(metadata_names, 'attributes.litellm.metadata.user_api_key_alias')] AS alias
        FROM default.events_full AS source FINAL
        WHERE is_deleted = 0 AND (__SCOPE__)
          AND source.start_time >= parseDateTime64BestEffort({start:String}, 6, 'UTC')
          AND source.start_time < parseDateTime64BestEffort({end:String}, 6, 'UTC')
          AND type = 'GENERATION' AND position(user_id, '@') > 0))
GROUP BY user_id, key_id
FORMAT JSON`

// OrgWeekRow is one person's activity in one rolling week.
type OrgWeekRow struct {
	Bucket   int    `json:"bucket"`
	UserID   string `json:"user_id"`
	Sessions int    `json:"sessions"`
	Requests int    `json:"requests"`
	LastSeen string `json:"last_seen"`
}

// OrgUsageRow is one person's (KeyID "") or one Environment key's usage in the window.
type OrgUsageRow struct {
	UserID           string   `json:"user_id"`
	KeyID            string   `json:"key_id"`
	LastSeen         string   `json:"last_seen"`
	ActiveDates      []string `json:"active_dates"`
	Sessions         int      `json:"sessions"`
	Requests         int      `json:"requests"`
	ZeroCostRequests int      `json:"zero_cost_requests"`
	InputTokens      int64    `json:"input_tokens"`
	CachedTokens     int64    `json:"cached_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	Cost             float64  `json:"cost"`
}

// OrgActivity is what ClickHouse knows about everyone; BuildOrganization joins it to the members.
type OrgActivity struct {
	Weeks []OrgWeekRow
	Usage []OrgUsageRow
}

const orgRowCap = 20000

// OrgActivity reads the twelve weeks ending at weeksEnd and the usage window.
// It refuses any scope but an organization or team one.
func (r *Reader) OrgActivity(ctx context.Context, s core.Scope, weeksEnd time.Time, usage core.Window) (OrgActivity, error) {
	if !s.Org() {
		return OrgActivity{}, core.ErrNoScope
	}
	if len(r.Projects()) == 0 {
		return OrgActivity{}, core.ErrProjectNotAllowed
	}
	var out OrgActivity
	params := map[string]string{}
	core.WindowParams(core.Window{Start: weeksEnd.Add(-OrgWeeks * week), End: weeksEnd}, params)
	if err := r.CH().Query(ctx, core.Scoped(orgWeeksSQL, r.Projects(), s, params), params, orgRowCap, &out.Weeks); err != nil {
		return OrgActivity{}, err
	}
	params = map[string]string{}
	core.WindowParams(usage, params)
	if err := r.CH().Query(ctx, core.Scoped(orgUsageSQL, r.Projects(), s, params), params, orgRowCap, &out.Usage); err != nil {
		return OrgActivity{}, err
	}
	return out, nil
}

// OrgMember is one person who signed in to ACH.
type OrgMember struct {
	Email           string
	Joined          time.Time
	EnvironmentKeys int
}

// OrgEnvironmentKey names the Environment of an environment key.
type OrgEnvironmentKey struct{ Environment, Owner string }

// OrgTeam is a LiteLLM team and its member emails.
type OrgTeam struct {
	Name    string
	Members []string
}

// Member states by the age of their last model call.
const (
	StateHour     = "hour"     // within the last hour
	StateDay      = "day"      // within the last 24 hours
	StateWeek     = "week"     // within 7 days
	StateMonth    = "month"    // within 30 days
	StateOlder    = "older"    // 31 days to 12 weeks
	StateInactive = "inactive" // nothing in 12 weeks
)

type OrganizationReport struct {
	GeneratedAt string           `json:"generated_at"`
	UsageWindow core.Window      `json:"usage_window"`
	Summary     OrgSummary       `json:"summary"`
	Weeks       []OrgWeek        `json:"weeks"`
	Teams       []OrgTeamSummary `json:"teams"`        // null when the teams could not be read
	TeamsReason *string          `json:"teams_reason"` // why teams is null
	People      []OrgPerson      `json:"people"`
	Agents      []OrgAgent       `json:"agents"`
	// OtherUsers counts emails with gateway traffic in the usage window that never signed in to ACH.
	OtherUsers int `json:"other_users"`
}

// OrgSummary counts members by state: each member in exactly one.
type OrgSummary struct {
	Members    int `json:"members"`
	NewMembers int `json:"new_members"` // joined in the last 12 weeks
	Hour       int `json:"hour"`
	Day        int `json:"day"`
	Week       int `json:"week"`
	Month      int `json:"month"`
	Older      int `json:"older"`
	Inactive   int `json:"inactive"`
}

// OrgWeek is one rolling week, oldest first: members signed in by its end, how many were active.
type OrgWeek struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Members  int    `json:"members"`
	Active   int    `json:"active"`
	Sessions int    `json:"sessions"`
	Requests int    `json:"requests"`
}

type OrgTeamSummary struct {
	Name    string `json:"name"`
	Members int    `json:"members"`
	Active  int    `json:"active"` // active within 7 days (hour, day or week)
}

// OrgPerson is one member: adoption fields, then their own (personal-key) usage in the window.
type OrgPerson struct {
	Email            string   `json:"email"`
	Joined           string   `json:"joined"`
	LastActive       *string  `json:"last_active"` // any of their keys, Environment keys included; last 12 weeks
	State            string   `json:"state"`
	Teams            []string `json:"teams"`
	PrimaryTeam      string   `json:"primary_team"` // the one team their spend is charged to; "" when unknown
	EnvironmentKeys  int      `json:"environment_keys"`
	ActiveDates      []string `json:"active_dates"`
	Sessions         int      `json:"sessions"`
	Requests         int      `json:"requests"`
	ZeroCostRequests int      `json:"zero_cost_requests"`
	InputTokens      int64    `json:"input_tokens"`
	CachedTokens     int64    `json:"cached_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	Cost             float64  `json:"cost"`
}

// OrgAgent is the Environment-key traffic of one Environment in the window.
type OrgAgent struct {
	Environment      string   `json:"environment"` // "" when the key is not in ACH
	Keys             int      `json:"keys"`
	Owners           []string `json:"owners"`
	LastActive       string   `json:"last_active"`
	Sessions         int      `json:"sessions"`
	Requests         int      `json:"requests"`
	ZeroCostRequests int      `json:"zero_cost_requests"`
	InputTokens      int64    `json:"input_tokens"`
	CachedTokens     int64    `json:"cached_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	Cost             float64  `json:"cost"`
}

// BuildOrganization joins the members to their activity. Traffic from an email
// that never signed in (a raw LiteLLM key) is counted in OtherUsers, never listed.
// teams nil means the team read failed: Teams stays null with teamsReason.
// States are measured from now; the weeks end at weeksEnd; usage covers the usage window.
func BuildOrganization(now, weeksEnd time.Time, usage core.Window, members []OrgMember, keys map[string]OrgEnvironmentKey, teams []OrgTeam, teamsReason string, act OrgActivity) OrganizationReport {
	now = now.UTC()
	rep := OrganizationReport{GeneratedAt: now.Format(time.RFC3339), UsageWindow: usage, People: []OrgPerson{}, Agents: []OrgAgent{}}
	byEmail := make(map[string]*OrgPerson, len(members))
	joined := make(map[string]time.Time, len(members))
	for _, m := range members {
		e := strings.ToLower(m.Email)
		rep.People = append(rep.People, OrgPerson{Email: e, Joined: m.Joined.UTC().Format(time.DateOnly), EnvironmentKeys: m.EnvironmentKeys, Teams: []string{}, ActiveDates: []string{}, State: StateInactive})
		joined[e] = m.Joined
	}
	for i := range rep.People {
		byEmail[rep.People[i].Email] = &rep.People[i]
	}
	rep.Weeks = orgWeeks(weeksEnd, joined, byEmail, act.Weeks)
	rep.Agents, rep.OtherUsers = orgUsage(byEmail, keys, act.Usage)

	rep.Summary.Members = len(rep.People)
	for i := range rep.People {
		p := &rep.People[i]
		if now.Sub(joined[p.Email]) <= OrgWeeks*week {
			rep.Summary.NewMembers++
		}
		if p.LastActive != nil {
			last, _ := time.Parse(time.RFC3339, *p.LastActive)
			p.State = memberState(now.Sub(last))
		}
		rep.Summary.count(p.State)
	}

	if teams == nil {
		rep.TeamsReason = &teamsReason
		return rep
	}
	rep.Teams = orgTeams(teams, byEmail)
	return rep
}

// orgWeeks counts each of the twelve weeks to weeksEnd, oldest first, and sets
// each member's last activity over them.
func orgWeeks(weeksEnd time.Time, joined map[string]time.Time, byEmail map[string]*OrgPerson, rows []OrgWeekRow) []OrgWeek {
	type wk struct {
		active             map[string]bool
		sessions, requests int
	}
	weeks := make([]wk, OrgWeeks)
	for i := range weeks {
		weeks[i].active = map[string]bool{}
	}
	for _, row := range rows {
		p := byEmail[row.UserID]
		if p == nil || row.Bucket < 0 || row.Bucket >= OrgWeeks {
			continue
		}
		w := &weeks[OrgWeeks-1-row.Bucket]
		w.active[row.UserID] = true
		w.sessions += row.Sessions
		w.requests += row.Requests
		if p.LastActive == nil || row.LastSeen > *p.LastActive {
			p.LastActive = &row.LastSeen
		}
	}
	out := make([]OrgWeek, 0, OrgWeeks)
	for i, w := range weeks {
		end := weeksEnd.Add(-time.Duration(OrgWeeks-1-i) * week)
		n := 0
		for _, t := range joined {
			if !t.After(end) {
				n++
			}
		}
		out = append(out, OrgWeek{Start: end.Add(-week).Format(time.RFC3339), End: end.Format(time.RFC3339), Members: n, Active: len(w.active), Sessions: w.sessions, Requests: w.requests})
	}
	return out
}

// orgUsage puts each person's own usage on their row and groups Environment-key
// usage by Environment. It returns the agents, most tokens first, and how many
// emails with traffic never signed in.
func orgUsage(byEmail map[string]*OrgPerson, keys map[string]OrgEnvironmentKey, rows []OrgUsageRow) ([]OrgAgent, int) {
	others := map[string]bool{}
	agents := map[string]*OrgAgent{}
	agentKeys := map[string]map[string]bool{}
	for _, u := range rows {
		if u.KeyID != "" {
			ref := keys[u.KeyID]
			a := agents[ref.Environment]
			if a == nil {
				a = &OrgAgent{Environment: ref.Environment, Owners: []string{}}
				agents[ref.Environment] = a
				agentKeys[ref.Environment] = map[string]bool{}
			}
			agentKeys[ref.Environment][u.KeyID] = true
			if !slices.Contains(a.Owners, u.UserID) {
				a.Owners = append(a.Owners, u.UserID)
			}
			a.LastActive = max(a.LastActive, u.LastSeen)
			a.Sessions += u.Sessions
			a.Requests += u.Requests
			a.ZeroCostRequests += u.ZeroCostRequests
			a.InputTokens += u.InputTokens
			a.CachedTokens += u.CachedTokens
			a.OutputTokens += u.OutputTokens
			a.Cost += u.Cost
			continue
		}
		p := byEmail[u.UserID]
		if p == nil {
			others[u.UserID] = true
			continue
		}
		p.ActiveDates, p.Sessions, p.Requests, p.ZeroCostRequests = u.ActiveDates, u.Sessions, u.Requests, u.ZeroCostRequests
		p.InputTokens, p.CachedTokens, p.OutputTokens, p.Cost = u.InputTokens, u.CachedTokens, u.OutputTokens, u.Cost
	}
	out := []OrgAgent{}
	for env, a := range agents {
		a.Keys = len(agentKeys[env])
		slices.Sort(a.Owners)
		out = append(out, *a)
	}
	slices.SortFunc(out, func(a, b OrgAgent) int {
		return cmp.Compare(b.InputTokens+b.OutputTokens, a.InputTokens+a.OutputTokens)
	})
	return out, len(others)
}

// memberState names how long ago a member's last model call was.
func memberState(age time.Duration) string {
	switch {
	case age <= time.Hour:
		return StateHour
	case age <= 24*time.Hour:
		return StateDay
	case age <= week:
		return StateWeek
	case age <= 30*24*time.Hour:
		return StateMonth
	}
	return StateOlder
}

// count adds a member in state to the summary.
func (s *OrgSummary) count(state string) {
	switch state {
	case StateHour:
		s.Hour++
	case StateDay:
		s.Day++
	case StateWeek:
		s.Week++
	case StateMonth:
		s.Month++
	case StateOlder:
		s.Older++
	default:
		s.Inactive++
	}
}

// orgTeams lists the members of each LiteLLM team who signed in to ACH, and
// how many are active this week; it also records each member's teams.
func orgTeams(teams []OrgTeam, byEmail map[string]*OrgPerson) []OrgTeamSummary {
	out := []OrgTeamSummary{}
	for _, t := range teams {
		s := OrgTeamSummary{Name: t.Name}
		for _, e := range t.Members {
			p := byEmail[strings.ToLower(e)]
			if p == nil {
				continue
			}
			s.Members++
			p.Teams = append(p.Teams, t.Name)
			if p.State == StateHour || p.State == StateDay || p.State == StateWeek {
				s.Active++
			}
		}
		if s.Members > 0 {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b OrgTeamSummary) int { return strings.Compare(a.Name, b.Name) })
	return out
}
