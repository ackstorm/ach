// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { Usage } from './Usage';
import type { OrgUsageReport, UsageTotals } from '@ee/hooks/use-organization';

const t = (input: number, read: number, cost: number): UsageTotals => ({ input_tokens: input, cache_read_tokens: read, cache_write_tokens: 0, output_tokens: input / 100, cost, requests: 10 });
const report = (over: Partial<OrgUsageReport> = {}): OrgUsageReport => ({
  days: 30, start: '2026-11-10', end: '2026-12-09', state: 'derived', reason: null,
  people: t(1000, 960, 30), agents: t(1000, 900, 20), other: t(0, 0, 5),
  daily: [{ date: '2026-12-08', people: t(10, 9, 1), agents: t(0, 0, 0), other: t(0, 0, 0) }, { date: '2026-12-09', people: t(10, 10, 2), agents: t(5, 4, 1), other: t(0, 0, 0) }],
  models: [{ ...t(2000, 1860, 50), model: 'claude-opus' }],
  environments: [{ ...t(1000, 900, 20), environment: 'support' }],
  ...over,
});
const state = vi.hoisted(() => ({ query: {} as { data?: unknown } }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()), useOrgTeams: () => ({ data: [{ name: 'data', members: 2 }] }), useOrgUsage: () => state.query }));
afterEach(cleanup);

it('splits tokens, cache reads and cost between people and Environment keys', () => {
  state.query = { data: report() };
  render(<Usage />);
  expect(screen.getAllByText('93.0%')).toHaveLength(2); // the tile, (960+900)/2000, and the one model
  expect(screen.getByText(/People 96.0% · Environment keys 90.0%/)).toBeInTheDocument();
  expect(screen.getByText(/no ACH team \$5.00/)).toBeInTheDocument();
  expect(screen.getByText('support')).toBeInTheDocument();
  expect(screen.getByText('claude-opus')).toBeInTheDocument();
});

it('puts each table beside a donut by cost', () => {
  state.query = { data: report() };
  render(<Usage />);
  expect(screen.getByRole('img', { name: /By model by cost/ })).toBeInTheDocument();
  expect(screen.getByRole('img', { name: /By Environment by cost/ })).toBeInTheDocument();
  expect(screen.getByRole('combobox', { name: 'Team' })).toBeInTheDocument();
});

it('says when the gateway metrics are not configured', () => {
  state.query = { data: report({ state: 'not_instrumented' }) };
  render(<Usage />);
  expect(screen.getByText(/Gateway metrics are not configured/)).toBeInTheDocument();
});
