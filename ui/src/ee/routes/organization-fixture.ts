// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// A small organization report shared by the Adoption and Members tests.
import type { OrganizationReport } from '@ee/hooks/use-organization';

const week = (i: number, active: number, members: number, sessions: number) => ({ start: `2026-09-${10 + i}T00:00:00Z`, end: `2026-12-${String(i - 1).padStart(2, '0')}T12:00:00Z`, members, active, sessions, requests: sessions * 10 });
const usage = { sessions: 0, requests: 0, zero_cost_requests: 0, input_tokens: 0, cached_tokens: 0, output_tokens: 0, cost: 0 };

export function orgReport(over: Partial<OrganizationReport> = {}): OrganizationReport {
  return {
    generated_at: '2026-12-10T12:00:00Z',
    usage_window: { start: '2026-11-11T00:00:00Z', end: '2026-12-11T00:00:00Z', timezone: 'UTC' },
    summary: { members: 4, new_members: 3, hour: 1, day: 0, week: 0, month: 1, older: 1, inactive: 1 },
    weeks: [week(2, 1, 3, 8), week(9, 2, 4, 10)],
    teams: [{ name: 'data', members: 2, active: 1 }, { name: 'sales', members: 3, active: 1 }],
    teams_reason: null,
    people: [
      { ...usage, email: 'ana@x.example', joined: '2026-09-01', last_active: '2026-12-09T08:00:00Z', state: 'hour', teams: ['data', 'sales'], primary_team: 'data', environment_keys: 1, active_dates: ['2026-12-08', '2026-12-09'], sessions: 4, requests: 35, input_tokens: 1000, cached_tokens: 900, output_tokens: 10, cost: 2 },
      { ...usage, email: 'bo@x.example', joined: '2026-11-20', last_active: '2026-11-24T08:00:00Z', state: 'month', teams: ['data', 'sales'], primary_team: 'data', environment_keys: 0, active_dates: ['2026-11-24'], sessions: 1, requests: 3, zero_cost_requests: 3, input_tokens: 50, output_tokens: 5 },
      { ...usage, email: 'cy@x.example', joined: '2026-10-11', last_active: '2026-10-20T08:00:00Z', state: 'older', teams: ['sales'], primary_team: 'sales', environment_keys: 0, active_dates: [] },
      { ...usage, email: 'di@x.example', joined: '2026-12-07', last_active: null, state: 'inactive', teams: [], primary_team: '', environment_keys: 0, active_dates: [] },
    ],
    agents: [{ ...usage, environment: 'support', keys: 2, owners: ['ana@x.example'], last_active: '2026-12-10T08:00:00Z', requests: 50, sessions: 5, input_tokens: 5000, cached_tokens: 4000, output_tokens: 100, cost: 1 }],
    other_users: 1,
    ...over,
  };
}
