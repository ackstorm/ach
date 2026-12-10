// SPDX-License-Identifier: LicenseRef-ACKstorm-EE

package evidence

import (
	"context"
	"sync"

	core "github.com/ackstorm/ach/internal/observability/evidence"
)

// OrgPatterns describes how people work with the models over a window:
// session length and peak context, how large sessions start, prompt-cache
// misses and compactions. People's own traffic only (Environment keys, ekid_,
// are left out). Measured on production 2026-12-10: about 3 s and 0.5 GB per
// query, as each re-reads the key id from the metadata arrays.
//
// A session id is not one thread: a coding tool's sub-agents share it, so the
// rules never compare a call with the previous one of the session alone.
//   - cache miss: a call (not the session's first) over 20K input that read
//     less than half of it from cache, on a model that reports cache use.
//     The cause is the gap since the session's previous call, or a model change.
//   - compaction: input drops under 60% of the previous call of the same model
//     (over 50K) and none of the next 5 calls of that model gets back above it.
//   - resumed: a gap of 8 hours or more between two calls of the session.
//   - session start: the first call's input, for sessions whose first call is
//     after the window's first day (earlier ones may have started before it).
//
// ponytail: the two queries scan the same rows; one pass when the page is slow.

// patternsBaseSQL is the per-session table both queries read. Aggregates never
// reuse a column name of the level below: ClickHouse would resolve it to the
// aggregate (ILLEGAL_AGGREGATION).
const patternsBaseSQL = `
WITH calls AS (
  SELECT user_id, sid, model, t, inp, cached, outp, has_cache,
         lagInFrame(t, 1, t) OVER s AS prev_t,
         lagInFrame(model, 1, model) OVER s AS prev_model,
         row_number() OVER s AS n,
         lagInFrame(inp, 1, 0) OVER m AS prev_inp,
         max(inp) OVER (PARTITION BY sid, model ORDER BY t ROWS BETWEEN 1 FOLLOWING AND 5 FOLLOWING) AS next_max,
         count() OVER (PARTITION BY sid, model ORDER BY t ROWS BETWEEN 1 FOLLOWING AND 5 FOLLOWING) AS next_n
  FROM (
    SELECT lower(user_id) AS user_id, session_id AS sid, provided_model_name AS model, start_time AS t,
           if(mapContains(u, 'total'), toInt64(u['total']) - toInt64(u['output']) - toInt64(u['output_reasoning_tokens']), toInt64(u['input'])) AS inp,
           toInt64(u['input_cached_tokens']) AS cached, toInt64(u['output']) AS outp, mapContains(u, 'input_cached_tokens') AS has_cache
    FROM (SELECT user_id, ifNull(session_id, '') AS session_id, provided_model_name, start_time, usage_details AS u,
                 metadata_values[indexOf(metadata_names, 'attributes.litellm.metadata.user_api_key_alias')] AS alias
          FROM default.events_full AS source FINAL
          WHERE is_deleted = 0 AND (__SCOPE__)
            AND source.start_time >= parseDateTime64BestEffort({start:String}, 6, 'UTC')
            AND source.start_time < parseDateTime64BestEffort({end:String}, 6, 'UTC')
            AND type = 'GENERATION' AND position(user_id, '@') > 0 AND ifNull(session_id, '') != '')
    WHERE NOT startsWith(alias, 'ekid_') AND mapContains(u, 'input'))
  WINDOW s AS (PARTITION BY sid ORDER BY t ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW),
         m AS (PARTITION BY sid, model ORDER BY t ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
),
sessions AS (
  SELECT user_id, sid, count() AS requests, max(inp) AS peak, argMin(inp, t) AS start_inp, min(t) AS first_t,
         groupUniqArray(toDate(t)) AS days,
         sum(inp) AS s_in, sum(outp) AS s_out, sumIf(cached, has_cache) AS s_cached, sumIf(inp, has_cache) AS s_cache_in,
         countIf(n > 1 AND has_cache AND inp > 20000 AND cached < inp * 0.5) AS misses,
         countIf(n > 1 AND has_cache AND inp > 20000 AND cached < inp * 0.5 AND prev_model != model) AS miss_model,
         countIf(n > 1 AND has_cache AND inp > 20000 AND cached < inp * 0.5 AND prev_model = model AND dateDiff('second', prev_t, t) < 300) AS miss_hot,
         countIf(n > 1 AND has_cache AND inp > 20000 AND cached < inp * 0.5 AND prev_model = model AND dateDiff('second', prev_t, t) BETWEEN 300 AND 3600) AS miss_idle,
         countIf(n > 1 AND has_cache AND inp > 20000 AND cached < inp * 0.5 AND prev_model = model AND dateDiff('second', prev_t, t) > 3600) AS miss_away,
         countIf(prev_inp > 50000 AND inp < prev_inp * 0.6 AND next_n >= 2 AND next_max < prev_inp * 0.6) AS compactions,
         countIf(prev_inp > 50000 AND inp < prev_inp * 0.6 AND next_n >= 2 AND next_max < prev_inp * 0.6 AND prev_inp < 150000) AS compact_lt150,
         countIf(prev_inp > 50000 AND inp < prev_inp * 0.6 AND next_n >= 2 AND next_max < prev_inp * 0.6 AND prev_inp >= 150000 AND prev_inp < 300000) AS compact_150_300,
         countIf(prev_inp > 50000 AND inp < prev_inp * 0.6 AND next_n >= 2 AND next_max < prev_inp * 0.6 AND prev_inp >= 300000 AND prev_inp < 600000) AS compact_300_600,
         countIf(prev_inp > 50000 AND inp < prev_inp * 0.6 AND next_n >= 2 AND next_max < prev_inp * 0.6 AND prev_inp >= 600000) AS compact_ge600,
         countIf(n > 1 AND dateDiff('second', prev_t, t) >= 28800) AS resumes
  FROM calls GROUP BY user_id, sid
)`

const patternsPeopleSQL = patternsBaseSQL + `
SELECT user_id, count() AS sessions, sum(requests) AS requests_total, length(arrayDistinct(arrayFlatten(groupArray(days)))) AS active_days,
       quantileExact(0.5)(requests) AS requests_median, quantileExact(0.5)(peak) AS peak_median,
       countIf(first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY) AS starts,
       avgIf(start_inp, first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY) AS start_mean,
       sum(s_in) AS input_tokens, sum(s_out) AS output_tokens, sum(s_cached) AS cached_tokens, sum(s_cache_in) AS cache_input_tokens,
       sum(misses) AS misses, sum(compactions) AS compactions, countIf(resumes > 0) AS resumed
FROM sessions GROUP BY user_id
FORMAT JSON`

const patternsOrgSQL = patternsBaseSQL + `
SELECT count() AS sessions,
       countIf(requests <= 5) AS r_1_5, countIf(requests BETWEEN 6 AND 20) AS r_6_20, countIf(requests BETWEEN 21 AND 50) AS r_21_50,
       countIf(requests BETWEEN 51 AND 100) AS r_51_100, countIf(requests BETWEEN 101 AND 200) AS r_101_200, countIf(requests > 200) AS r_gt200,
       countIf(peak < 50000) AS p_lt50, countIf(peak >= 50000 AND peak < 100000) AS p_50_100, countIf(peak >= 100000 AND peak < 200000) AS p_100_200,
       countIf(peak >= 200000 AND peak < 500000) AS p_200_500, countIf(peak >= 500000) AS p_ge500,
       countIf(first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY AND start_inp < 10000) AS s_lt10,
       countIf(first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY AND start_inp >= 10000 AND start_inp < 30000) AS s_10_30,
       countIf(first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY AND start_inp >= 30000 AND start_inp < 60000) AS s_30_60,
       countIf(first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY AND start_inp >= 60000 AND start_inp < 100000) AS s_60_100,
       countIf(first_t >= parseDateTime64BestEffort({start:String}, 6, 'UTC') + INTERVAL 1 DAY AND start_inp >= 100000) AS s_ge100,
       sum(compact_lt150) AS c_lt150, sum(compact_150_300) AS c_150_300, sum(compact_300_600) AS c_300_600, sum(compact_ge600) AS c_ge600,
       sum(miss_hot) AS miss_hot, sum(miss_idle) AS miss_idle, sum(miss_away) AS miss_away, sum(miss_model) AS miss_model,
       countIf(resumes > 0) AS resumed
FROM sessions
FORMAT JSON`

// PatternPerson is one person's sessions in the window.
type PatternPerson struct {
	UserID           string   `json:"user_id"`
	Sessions         int      `json:"sessions"`
	Requests         int      `json:"requests_total"`
	ActiveDays       int      `json:"active_days"`
	RequestsMedian   float64  `json:"requests_median"`
	PeakMedian       float64  `json:"peak_median"`
	Starts           int      `json:"starts"`
	StartMean        *float64 `json:"start_mean"` // null without a session started in the window
	InputTokens      int64    `json:"input_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	CachedTokens     int64    `json:"cached_tokens"`      // on models that report cache use
	CacheInputTokens int64    `json:"cache_input_tokens"` // input of those same calls
	Misses           int      `json:"misses"`
	Compactions      int      `json:"compactions"`
	Resumed          int      `json:"resumed"` // sessions resumed after 8 h or more
}

// PatternOrg counts everyone's sessions by band; the band edges are in the column names.
type PatternOrg struct {
	Sessions  int `json:"sessions"`
	R1to5     int `json:"r_1_5"`
	R6to20    int `json:"r_6_20"`
	R21to50   int `json:"r_21_50"`
	R51to100  int `json:"r_51_100"`
	R101to200 int `json:"r_101_200"`
	RGt200    int `json:"r_gt200"`
	PLt50     int `json:"p_lt50"`
	P50to100  int `json:"p_50_100"`
	P100to200 int `json:"p_100_200"`
	P200to500 int `json:"p_200_500"`
	PGe500    int `json:"p_ge500"`
	SLt10     int `json:"s_lt10"`
	S10to30   int `json:"s_10_30"`
	S30to60   int `json:"s_30_60"`
	S60to100  int `json:"s_60_100"`
	SGe100    int `json:"s_ge100"`
	CLt150    int `json:"c_lt150"`
	C150to300 int `json:"c_150_300"`
	C300to600 int `json:"c_300_600"`
	CGe600    int `json:"c_ge600"`
	MissHot   int `json:"miss_hot"`   // under 5 minutes since the previous call
	MissIdle  int `json:"miss_idle"`  // 5 to 60 minutes
	MissAway  int `json:"miss_away"`  // over an hour
	MissModel int `json:"miss_model"` // the model changed
	Resumed   int `json:"resumed"`
}

type OrgPatternsReport struct {
	Window core.Window     `json:"window"`
	People []PatternPerson `json:"people"`
	Org    PatternOrg      `json:"org"`
}

// OrgPatterns reads both tables for the window. It refuses any scope but an organization or team one.
func (r *Reader) OrgPatterns(ctx context.Context, s core.Scope, w core.Window) (OrgPatternsReport, error) {
	if !s.Org() {
		return OrgPatternsReport{}, core.ErrNoScope
	}
	if len(r.Projects()) == 0 {
		return OrgPatternsReport{}, core.ErrProjectNotAllowed
	}
	rep := OrgPatternsReport{Window: w, People: []PatternPerson{}}
	var org []PatternOrg
	var errPeople, errOrg error
	var wg sync.WaitGroup
	wg.Go(func() {
		params := map[string]string{}
		core.WindowParams(rep.Window, params)
		errPeople = r.CH().Query(ctx, core.Scoped(patternsPeopleSQL, r.Projects(), s, params), params, orgRowCap, &rep.People)
	})
	wg.Go(func() {
		params := map[string]string{}
		core.WindowParams(rep.Window, params)
		errOrg = r.CH().Query(ctx, core.Scoped(patternsOrgSQL, r.Projects(), s, params), params, 1, &org)
	})
	wg.Wait()
	if errPeople != nil {
		return OrgPatternsReport{}, errPeople
	}
	if errOrg != nil {
		return OrgPatternsReport{}, errOrg
	}
	if len(org) == 1 {
		rep.Org = org[0]
	}
	return rep, nil
}
