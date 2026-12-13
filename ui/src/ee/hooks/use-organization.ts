// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// use-organization.ts — the admin organization view
// (/platform/observability/organization): who signed in (ACH), what they did
// (Langfuse), which teams they belong to (LiteLLM). Shapes mirror
// ee/observability/evidence/organization.go.
import { useQuery } from '@tanstack/react-query';
import { create } from 'zustand';
import { getJson } from '@/lib/api';
import { useEvidenceWindow } from '@/hooks/use-evidence-reports';
import type { DayRange } from '@/stores/console-range';

/** The department every Organization page filters by ('' = everyone); kept for the session. */
export const useOrgTeam = create<{ team: string; setTeam: (team: string) => void }>((set) => ({
  team: (() => { try { return window.sessionStorage.getItem('console.org.team') ?? ''; } catch { return ''; } })(),
  setTeam: (team) => { try { window.sessionStorage.setItem('console.org.team', team); } catch { /* storage blocked */ } set({ team }); },
}));

const ORG = '/platform/observability/organization';
/** The query parameters every organization route takes. */
export function orgParams(range: DayRange, team: string): Record<string, string> {
  return team ? { ...range, team } : { ...range };
}

/** One organization report for the console range (or `range`) and the chosen team, or everyone with `allTeams`. */
function useOrgQuery<T>(path: string, range?: DayRange, enabled = true, allTeams = false) {
  const { range: consoleRange, tooLong } = useEvidenceWindow();
  const chosen = useOrgTeam((s) => s.team);
  const team = allTeams ? '' : chosen;
  const r = range ?? consoleRange;
  return useQuery({
    queryKey: ['observability', 'organization', path, r.start, r.end, team],
    enabled: enabled && !tooLong,
    staleTime: 5 * 60_000,
    retry: (n, e) => !(e instanceof OrganizationError && (e.status === 403 || e.status === 400)) && n < 2,
    queryFn: async ({ signal }) => {
      const response = await getJson<T>(`${ORG}${path}?${new URLSearchParams(orgParams(r, team))}`, { signal });
      if (response.status !== 200 || !response.data) throw new OrganizationError(response.status);
      return response.data;
    },
  });
}

/** The departments the pages filter by. */
export function useOrgTeams() {
  return useQuery({
    queryKey: ['observability', 'organization', 'teams'],
    staleTime: 5 * 60_000,
    queryFn: async ({ signal }) => {
      const response = await getJson<Array<{ name: string; members: number }>>(`${ORG}/teams`, { signal });
      if (response.status !== 200 || !response.data) throw new OrganizationError(response.status);
      return response.data;
    },
  });
}

export type MemberState = 'hour' | 'day' | 'week' | 'month' | 'older' | 'inactive';
interface Usage {
  sessions: number;
  requests: number;
  zero_cost_requests: number;
  input_tokens: number;
  cached_tokens: number;
  output_tokens: number;
  cost: number;
}
export interface OrgPerson extends Usage {
  email: string;
  joined: string;
  last_active: string | null;
  state: MemberState;
  teams: string[];
  /** The one team their spend is charged to; '' when unknown. */
  primary_team: string;
  environment_keys: number;
  active_dates: string[];
}
export interface OrgAgent extends Usage {
  environment: string;
  keys: number;
  owners: string[];
  last_active: string;
}
export interface OrgWeek { start: string; end: string; members: number; active: number; sessions: number; requests: number }
export interface OrganizationReport {
  generated_at: string;
  usage_window: { start: string; end: string; timezone: string };
  summary: { members: number; new_members: number } & Record<MemberState, number>;
  weeks: OrgWeek[];
  teams: Array<{ name: string; members: number; active: number }> | null;
  teams_reason: string | null;
  people: OrgPerson[];
  agents: OrgAgent[];
  other_users: number;
}

export class OrganizationError extends Error {
  constructor(public status: number) { super(`organization-${status}`); }
}

// ponytail: one read for Adoption, Members and Environment keys, fresh for
// five minutes; the usage read costs ClickHouse about 2.5 s, so add a server
// cache if admins poll it.
export function useOrganization(allTeams = false) {
  return useOrgQuery<OrganizationReport>('', undefined, true, allTeams);
}

/** Each state, newest first, with how the console names it. */
export const STATES: Array<{ state: MemberState; label: string }> = [
  { state: 'hour', label: 'Last hour' },
  { state: 'day', label: 'Last day' },
  { state: 'week', label: 'Last week' },
  { state: 'month', label: 'Last month' },
  { state: 'older', label: 'Over a month ago' },
  { state: 'inactive', label: 'Not in 12 weeks' },
];
export const isActiveWeek = (s: MemberState) => s === 'hour' || s === 'day' || s === 'week';

/** Share of input read from the provider cache; null without input. */
export const cacheShare = (u: Usage) => u.input_tokens > 0 ? u.cached_tokens / u.input_tokens : null;

export interface UsageTotals { input_tokens: number; cache_read_tokens: number; cache_write_tokens: number; output_tokens: number; cost: number; requests: number }
export interface OrgUsageReport {
  days: number;
  start: string;
  end: string;
  state: 'derived' | 'partial' | 'not_instrumented';
  reason: string | null;
  people: UsageTotals;
  agents: UsageTotals;
  other: UsageTotals;
  daily: Array<{ date: string; people: UsageTotals; agents: UsageTotals; other: UsageTotals }>;
  models: Array<UsageTotals & { model: string }>;
  environments: Array<UsageTotals & { environment: string }>;
}

/** Everyone's gateway usage (Thanos) for the console range, or `range` when `enabled`. */
export function useOrgUsage(range?: DayRange, enabled = true) {
  return useOrgQuery<OrgUsageReport>('/usage', range, enabled);
}

/** Share of input tokens read from the provider cache; null without input. */
export const readShare = (u: UsageTotals) => u.input_tokens > 0 ? u.cache_read_tokens / u.input_tokens : null;
export const sumUsage = (...us: UsageTotals[]): UsageTotals => us.reduce((a, u) => ({
  input_tokens: a.input_tokens + u.input_tokens, cache_read_tokens: a.cache_read_tokens + u.cache_read_tokens, cache_write_tokens: a.cache_write_tokens + u.cache_write_tokens,
  output_tokens: a.output_tokens + u.output_tokens, cost: a.cost + u.cost, requests: a.requests + u.requests,
}), { input_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0, output_tokens: 0, cost: 0, requests: 0 });

export interface PatternPerson {
  user_id: string; sessions: number; requests_total: number; active_days: number; requests_median: number; peak_median: number;
  starts: number; start_mean: number | null; input_tokens: number; output_tokens: number; cached_tokens: number; cache_input_tokens: number;
  misses: number; compactions: number; resumed: number;
}
export type PatternOrg = Record<'sessions' | 'r_1_5' | 'r_6_20' | 'r_21_50' | 'r_51_100' | 'r_101_200' | 'r_gt200' | 'p_lt50' | 'p_50_100' | 'p_100_200' | 'p_200_500' | 'p_ge500'
  | 's_lt10' | 's_10_30' | 's_30_60' | 's_60_100' | 's_ge100' | 'c_lt150' | 'c_150_300' | 'c_300_600' | 'c_ge600' | 'miss_hot' | 'miss_idle' | 'miss_away' | 'miss_model' | 'resumed', number>;
export interface OrgPatternsReport { window: { start: string; end: string }; people: PatternPerson[]; org: PatternOrg }

/** How people work with the models in the console range (Langfuse). */
export function useOrgPatterns(allTeams = false) {
  return useOrgQuery<OrgPatternsReport>('/patterns', undefined, true, allTeams);
}
