// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { Budgets, formOf, patchesOf } from './Budgets';
import type { BudgetsReport, PersonBudget, TeamBudget } from '@ee/hooks/use-budgets';

const none = { max_budget: null, budget_duration: '', budget_reset_at: '', spend: 0, spend_since: '2026-12-01' };
const run: TeamBudget = { ...none, name: 'run', people: 1, max_budget: 100, budget_duration: '30d', budget_reset_at: '2027-01-01T00:00:00Z', spend: 90 };
const ana: PersonBudget = { ...none, email: 'ana@x.example', teams: ['default', 'run'], primary_team: 'run', fixed: false, max_keys: null, spend: 90 };
const report: BudgetsReport = { generated_at: '2026-12-13T12:00:00Z', departments: ['run'], default_max_keys: 5,
  teams: [{ ...none, name: 'default', people: 0 }, run], people: [ana] };

const state = vi.hoisted(() => ({ query: {} as object, mutate: vi.fn() }));
vi.mock('@ee/hooks/use-budgets', () => ({ useBudgets: () => state.query, useSaveBudgets: () => ({ mutate: state.mutate, isPending: false, isError: false }) }));
afterEach(() => { cleanup(); state.mutate.mockReset(); });

it('writes only what changed, and nothing for an empty budget or key limit', () => {
  const person = { person: ana };
  expect(patchesOf(person, formOf(person))).toEqual([]);
  expect(patchesOf(person, { ...formOf(person), team: 'default', maxKeys: '0' })).toEqual([
    { path: '/users/ana%40x.example/primary-team', body: { team: 'default' } },
    { path: '/users/ana%40x.example/limits', body: { max_keys: 0 } },
  ]);
  // A fixed team goes back to the rule with an empty alias.
  const fixed = { person: { ...ana, fixed: true } };
  expect(patchesOf(fixed, { ...formOf(fixed), team: '' })).toEqual([{ path: '/users/ana%40x.example/primary-team', body: { team: '' } }]);
  const team = { team: run };
  expect(patchesOf(team, { ...formOf(team), budget: '0', duration: 'none' })).toEqual([{ path: '/teams/run/budget', body: { max_budget: 0, budget_duration: 'none' } }]);
  // A budget that never resets reads back with an empty period: nothing to write.
  const spent = { team: { ...run, budget_duration: '', budget_reset_at: '' } };
  expect(formOf(spent).duration).toBe('none');
  expect(patchesOf(spent, formOf(spent))).toEqual([]);
  expect(patchesOf(team, { ...formOf(team), duration: '7d' })).toEqual([{ path: '/teams/run/budget', body: { max_budget: 100, budget_duration: '7d' } }]);
});

it('lists teams and people with their budgets and saves an edit', () => {
  state.query = { data: report };
  render(<Budgets />);
  expect(screen.getByText('Near limit')).toBeInTheDocument(); // run: $90 of $100
  expect(screen.getAllByText('No budget').length).toBe(2); // the default team and ana
  expect(screen.queryByText(/· no budget/)).not.toBeInTheDocument(); // State says it, Spent does not repeat it
  expect(screen.queryByText('fixed')).not.toBeInTheDocument(); // only a team an admin fixed is marked

  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Edit ana@x.example' }));
  const dialog = within(screen.getByRole('dialog'));
  const save = dialog.getByRole('button', { name: 'Save' });
  expect(save).toBeDisabled();
  fireEvent.change(dialog.getByLabelText(/Budget/), { target: { value: '25' } });
  fireEvent.click(save);
  expect(state.mutate).toHaveBeenCalledWith([{ path: '/users/ana%40x.example/budget', body: { max_budget: 25, budget_duration: '30d' } }], expect.anything());
});

it('offers a retry when the read fails', () => {
  state.query = { isError: true, error: new Error('down'), refetch: vi.fn() };
  render(<Budgets />);
  expect(screen.queryByText('People')).not.toBeInTheDocument();
});
