// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { WorkPatterns } from './WorkPatterns';
import type { OrgPatternsReport, PatternOrg, PatternPerson } from '@ee/hooks/use-organization';

const person = (over: Partial<PatternPerson>): PatternPerson => ({ user_id: 'ana@x.example', sessions: 10, requests_total: 200, active_days: 5, requests_median: 12, peak_median: 90_000, starts: 4, start_mean: 20_000,
  input_tokens: 1_000_000, output_tokens: 10_000, cached_tokens: 960_000, cache_input_tokens: 1_000_000, misses: 5, compactions: 2, resumed: 1, ...over });
const org = Object.fromEntries(['sessions', 'r_1_5', 'r_6_20', 'r_21_50', 'r_51_100', 'r_101_200', 'r_gt200', 'p_lt50', 'p_50_100', 'p_100_200', 'p_200_500', 'p_ge500', 's_lt10', 's_10_30', 's_30_60', 's_60_100', 's_ge100', 'c_lt150', 'c_150_300', 'c_300_600', 'c_ge600', 'miss_hot', 'miss_idle', 'miss_away', 'miss_model', 'resumed'].map((k) => [k, 1])) as PatternOrg;
const report = (over: Partial<OrgPatternsReport> = {}): OrgPatternsReport => ({ window: { start: '2026-11-11T00:00:00Z', end: '2026-12-11T00:00:00Z' },
  people: [person({}), person({ user_id: 'bo@x.example', cached_tokens: 500_000, input_tokens: 1_000_000, output_tokens: 1_000, start_mean: null, starts: 0 })], org: { ...org, sessions: 20, c_300_600: 3 }, ...over });
const state = vi.hoisted(() => ({ query: {} as { data?: unknown } }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()), useOrgTeams: () => ({ data: [{ name: 'data', members: 2 }] }), useOrgPatterns: () => state.query }));
afterEach(cleanup);

it('rolls everyone up and lists each person with the console targets', () => {
  state.query = { data: report() };
  render(<WorkPatterns />);
  expect(screen.getByText('73%')).toBeInTheDocument(); // (960K+500K)/2M
  expect(screen.getByText('6')).toBeInTheDocument(); // compactions: 1+1+3+1
  expect(screen.getByText('4.0 : 1')).toBeInTheDocument(); // ana: 40K uncached / 10K output
  expect(screen.getByText('500.0 : 1')).toHaveStyle({ color: 'var(--danger)' }); // bo, above 10:1
  expect(screen.getAllByText('20K')).toHaveLength(2); // the start tile counts only ana's starts, and her row
});

it('says so when there are no sessions', () => {
  state.query = { data: report({ people: [], org: { ...org, sessions: 0 } }) };
  render(<WorkPatterns />);
  expect(screen.getByText('No sessions in this period.')).toBeInTheDocument();
});
