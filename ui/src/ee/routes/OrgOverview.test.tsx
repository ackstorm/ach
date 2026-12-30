// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { OrgOverview } from './OrgOverview';
import { orgReport } from './organization-fixture';
import type { OrgUsageReport, UsageTotals } from '@ee/hooks/use-organization';

const t = (cost: number): UsageTotals => ({ input_tokens: 1000, cache_read_tokens: 950, cache_write_tokens: 0, output_tokens: 10, cost, requests: 10 });
const usage = (cost: number): OrgUsageReport => ({ days: 7, start: '2026-12-03', end: '2026-12-09', state: 'derived', reason: null, people: t(cost), agents: t(0), other: t(0),
  daily: [{ date: '2026-12-08', people: t(1), agents: t(0), other: t(0) }], models: [{ ...t(cost), model: 'claude-opus' }], environments: [] });
const state = vi.hoisted(() => ({ calls: [] as unknown[], sources: [] as Array<[string, string]> }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()), useOrgTeams: () => ({ data: [] }),
  useOrgUsage: (range?: unknown) => { state.calls.push(range); return { data: usage(range ? 10 : 20) }; },
  useOrganization: () => ({ data: orgReport() }) }));
vi.mock('@ee/hooks/use-evidence-reports', async (orig) => {
  const { useContext, ...rest } = { ...(await orig<typeof import('@ee/hooks/use-evidence-reports')>()), useContext: (await import('react')).useContext };
  return { ...rest, useEvidenceWindow: () => ({ range: { start: '2026-12-03', end: '2026-12-09' }, tooLong: false }),
    useEvidenceReport: (name: string) => { state.sources.push([name, useContext(rest.EvidenceSource).base]); return { data: undefined, isPending: false }; } };
});
vi.mock('@/stores/console-range', async (orig) => ({ ...(await orig<object>()), useConsoleDateRange: () => ({ start: '2026-12-03', end: '2026-12-09' }) }));
afterEach(() => { cleanup(); state.calls = []; state.sources = []; });

it('compares spend with the previous period and reads the evidence at organization scope', () => {
  render(<MemoryRouter><OrgOverview /></MemoryRouter>);
  expect(screen.getAllByText('$20.00').length).toBeGreaterThan(0);
  expect(screen.getByText(/▲ 100.0%/)).toBeInTheDocument(); // $20 against $10
  expect(screen.getByText('Active members')).toBeInTheDocument();
  expect(state.sources.length).toBeGreaterThan(0);
  expect(state.sources.every(([, base]) => base === '/platform/observability/organization')).toBe(true);
});
