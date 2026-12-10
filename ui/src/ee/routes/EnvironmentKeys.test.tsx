// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import { EnvironmentKeys } from './EnvironmentKeys';
import { orgReport } from './organization-fixture';

const state = vi.hoisted(() => ({ query: {} as { data?: unknown } }));
vi.mock('@ee/hooks/use-organization', async (orig) => ({ ...(await orig<object>()), useOrgTeams: () => ({ data: [{ name: 'data', members: 2 }] }), useOrganization: () => state.query }));
afterEach(cleanup);

it('lists Environment-key traffic by Environment', () => {
  state.query = { data: orgReport() };
  render(<EnvironmentKeys />);
  expect(screen.getByText('Environments · 1')).toBeInTheDocument();
  expect(screen.getByText('support')).toBeInTheDocument();
  expect(screen.getByText('80%')).toBeInTheDocument();
});
