// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { Adoption } from './Adoption';
import { orgReport } from './organization-fixture';

const state = vi.hoisted(() => ({ query: {} as { data?: unknown; isPending?: boolean; isError?: boolean; error?: unknown; refetch?: () => void } }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()), useOrgTeams: () => ({ data: [{ name: 'data', members: 2 }] }), useOrganization: () => state.query }));
afterEach(cleanup);

it('shows members, this week against the week before, and where members stand', () => {
  state.query = { data: orgReport() };
  render(<Adoption />);
  expect(screen.getByText('2 / 4')).toBeInTheDocument();
  expect(screen.getByText(/50% of members · 1 in the last day · 2 in 30 days/)).toBeInTheDocument();
  expect(screen.getByText(/\+25% on the week before/)).toBeInTheDocument();
  expect(screen.getByText(/3 joined in the last 12 weeks · 1 more with gateway traffic/)).toBeInTheDocument();
  expect(screen.getByText('Not in 12 weeks')).toBeInTheDocument();
  expect(screen.getByText('Last hour')).toBeInTheDocument();
});

it('ranks departments by adoption, only those with enough members', () => {
  state.query = { data: orgReport() };
  render(<Adoption />);
  expect(screen.getByText(/Highest adoption: sales, 33% of its 3 members active this week/)).toBeInTheDocument();
  expect(screen.getByRole('img', { name: /Active members this week by department/ })).toBeInTheDocument();
  // ana is in both departments: the slices add up to 2, the centre counts one person
  const donut = screen.getByRole('img', { name: /Active members this week by department/ });
  expect(donut.querySelector('.wc-total')?.textContent).toBe('1');
});

it('says the teams could not be read instead of showing none', () => {
  state.query = { data: orgReport({ teams: null, teams_reason: 'unavailable' }) };
  render(<Adoption />);
  expect(screen.getByText('Departments could not be read from LiteLLM.')).toBeInTheDocument();
});

it('tells a non-admin the page is for admins', async () => {
  const { OrganizationError } = await import('@ee/hooks/use-organization');
  state.query = { isError: true, error: new OrganizationError(403), refetch: () => {} };
  render(<Adoption />);
  expect(screen.getByText('This page is for platform admins.')).toBeInTheDocument();
});
