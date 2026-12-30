// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen, within } from '@testing-library/react';
import { Coding } from './Coding';
import type { Breakdown, CodingReport, TrendMetric } from '@ee/hooks/use-evidence-reports';

const state = vi.hoisted(() => ({ query: {} as { data?: unknown; isPending?: boolean; isError?: boolean }, tooLong: false }));
vi.mock('@ee/hooks/use-evidence-reports', () => ({ useEvidenceReport: () => state.query, useEvidenceWindow: () => ({ range: { start: '2026-12-01', end: '2026-12-09' }, tooLong: state.tooLong }), EVIDENCE_LIMIT_NOTICE: 'This view covers up to 31 days for now. Choose a shorter range.' }));
vi.mock('@/stores/console-range', () => ({ useConsoleDateRange: () => ({ start: '2026-12-01', end: '2026-12-09' }), useConsoleRange: (sel: (s: unknown) => unknown) => sel({ preset: '7d', custom: null, setPreset: () => {}, setCustom: () => {} }) }));

const metric = (value: number | null, state = 'derived', reason: string | null = null): TrendMetric => ({ value, unit: 'count', window: '86400s', state, reason });
const rows = (r: Breakdown['rows']): Breakdown => ({ state: 'derived', reason: null, rows: r });
const none: Breakdown = { state: 'partial', reason: 'no_series', rows: [] };
function report(over: Partial<CodingReport> = {}): CodingReport {
  return {
    sessions: metric(3), active_time: metric(5400), lines_added: metric(120), lines_removed: metric(30), commits: metric(2), pull_requests: metric(null, 'partial', 'no_series'),
    cost: metric(4.5), tokens: metric(1_500_000),
    edits: rows([{ labels: { tool_name: 'Edit', decision: 'accept', language: 'Go' }, value: 6 }, { labels: { tool_name: 'Write', decision: 'reject', language: 'TypeScript' }, value: 2 }]),
    model_cost: rows([{ labels: { model: 'claude-opus' }, value: 4.5 }]), model_tokens: none, ...over,
  };
}
afterEach(() => { cleanup(); state.tooLong = false; });

it('shows the period totals and the accepted share of edit decisions', () => {
  state.query = { data: report() };
  render(<Coding />);
  expect(screen.getByText('+120 / −30')).toBeInTheDocument();
  expect(screen.getByText('75%')).toBeInTheDocument();
  expect(screen.getByText(/6 of 8 edit decisions/)).toBeInTheDocument();
  expect(screen.getByText('1 h 30 min')).toBeInTheDocument();
});

it('shows a missing metric as a dash, never zero', () => {
  state.query = { data: report() };
  render(<Coding />);
  const card = screen.getByText('Pull requests').closest('.metric')!;
  expect(within(card as HTMLElement).getByText('—')).toBeInTheDocument();
});

it('shows lines changed only when both sides were read', () => {
  state.query = { data: report({ lines_added: metric(null, 'partial', 'no_series') }) };
  render(<Coding />);
  const card = screen.getByText('Lines changed').closest('.metric')!;
  expect(within(card as HTMLElement).getByText('—')).toBeInTheDocument();
  expect(screen.queryByText(/\+— \//)).not.toBeInTheDocument();
});

it('says edit decisions could not be read when their source failed', () => {
  state.query = { data: report({ edits: { state: 'partial', reason: 'source_unavailable', rows: [] } }) };
  render(<Coding />);
  expect(screen.getByText('Edit decisions could not be read.')).toBeInTheDocument();
  expect(screen.queryByText('No edit decisions in this period.')).not.toBeInTheDocument();
});

it('says a breakdown had no activity rather than drawing empty bars', () => {
  state.query = { data: report() };
  render(<Coding />);
  const panel = screen.getByRole('heading', { name: 'Tokens by model' }).closest('section')!;
  expect(within(panel).getByText(/no activity recorded/i)).toBeInTheDocument();
});

it('says when the installation has no metrics source', () => {
  state.query = { data: report({ sessions: metric(null, 'not_instrumented', 'not_configured') }) };
  render(<Coding />);
  expect(screen.getByText(/not configured on this installation/i)).toBeInTheDocument();
});

it('offers a retry when the report fails and the 31-day notice for wider ranges', () => {
  state.query = { isError: true };
  render(<Coding />);
  expect(screen.getByRole('alert')).toHaveTextContent(/could not be loaded/);
  cleanup();
  state.tooLong = true;
  render(<Coding />);
  expect(screen.getByText(/covers up to 31 days/)).toBeInTheDocument();
});
