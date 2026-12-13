// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { Teams, teamRows } from './Teams';
import { orgReport } from './organization-fixture';
import type { PatternPerson } from '@ee/hooks/use-organization';

const work = (user_id: string, over: Partial<PatternPerson> = {}): PatternPerson => ({ user_id, sessions: 10, requests_total: 100, active_days: 3, requests_median: 8, peak_median: 50_000, starts: 2, start_mean: 15_000,
  input_tokens: 100_000, output_tokens: 1_000, cached_tokens: 90_000, cache_input_tokens: 100_000, misses: 1, compactions: 2, resumed: 0, ...over });
const patterns = [work('ana@x.example'), work('bo@x.example', { cached_tokens: 50_000, compactions: 0 })];
const state = vi.hoisted(() => ({ org: {} as { data?: unknown }, patterns: {} as { data?: unknown }, all: [] as boolean[] }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()),
  useOrganization: (all: boolean) => { state.all.push(all); return state.org; },
  useOrgPatterns: (all: boolean) => { state.all.push(all); return state.patterns; } }));
afterEach(cleanup);

it('sums each team from the people charged to it, each person in one team', () => {
  const r = orgReport();
  const [data, sales] = teamRows(['data', 'sales'], r.people, r.agents, patterns);
  // data: ana (active, $2) and bo, both charged to it though they are in sales too; ana owns the support Environment ($1).
  expect(data).toMatchObject({ members: 2, active: 1, adoption: 0.5, spend: 2, spendPerActive: 2, agentSpend: 1, sessions: 20, compactions: 10 });
  expect(data.cacheRead).toBeCloseTo(0.7); // 140K of 200K
  expect(data.uncached).toBeCloseTo(30); // 60K uncached / 2K output
  expect(sales).toMatchObject({ members: 1, active: 0, adoption: 0, spend: 0, agentSpend: 0 });
});

it('reads everyone, whatever team the other pages filter by, and charts the picked measure', () => {
  state.all = [];
  state.org = { data: orgReport() };
  state.patterns = { data: { window: { start: '2026-11-11T00:00:00Z', end: '2026-12-11T00:00:00Z' }, people: patterns, org: {} } };
  render(<Teams />);
  expect(state.all.every(Boolean)).toBe(true);
  expect(screen.queryByLabelText('Team')).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText('Measure'), { target: { value: 'Adoption' } });
  expect(screen.getAllByText('50%').length).toBeGreaterThan(0);
  expect(screen.getAllByText('0%').length).toBeGreaterThan(0);
});

it('says so when no member is in a team', () => {
  state.org = { data: orgReport({ teams: [] }) };
  render(<Teams />);
  expect(screen.getByText('No member belongs to a department team.')).toBeInTheDocument();
});
