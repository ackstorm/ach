// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { Members } from './Members';
import { orgReport } from './organization-fixture';

const state = vi.hoisted(() => ({ query: {} as { data?: unknown } }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()), useOrgTeams: () => ({ data: [{ name: 'data', members: 2 }] }), useOrganization: () => state.query }));
afterEach(cleanup);

it('lists every member with their own usage, subscription traffic and cache share', () => {
  state.query = { data: orgReport() };
  render(<Members />);
  expect(screen.getByText('Members · 4')).toBeInTheDocument();
  expect(screen.getByText('ana@x.example')).toBeInTheDocument();
  expect(screen.getAllByText('Last hour').length).toBeGreaterThan(0);
  expect(screen.getByText('90%')).toBeInTheDocument();
  expect(screen.getByText('Subscription')).toBeInTheDocument();
  expect(screen.getAllByText('Not in 12 weeks')).toHaveLength(2); // the filter and di's state
  expect(screen.getByLabelText('2 active days of 30')).toBeInTheDocument();
});

it('filters by state and searches by email or team', () => {
  state.query = { data: orgReport() };
  render(<Members />);
  fireEvent.click(screen.getByRole('button', { name: 'Over a month ago' }));
  expect(screen.getByText('Members · 1')).toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'All' }));
  fireEvent.change(screen.getByLabelText('Search members'), { target: { value: 'data' } });
  expect(screen.getByText('Members · 2')).toBeInTheDocument();
});
