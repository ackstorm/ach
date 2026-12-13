// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// use-budgets.ts — the Budgets page: one read of every team's and person's
// budget, and the admin routes it writes through.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { getJson, patchJson } from '@/lib/api';
import { OrganizationError } from './use-organization';

export interface BudgetState {
  max_budget: number | null; // null: no budget
  budget_duration: string;
  budget_reset_at: string;
  spend: number;
  spend_since: string; // YYYY-MM-DD, UTC
}
export interface TeamBudget extends BudgetState { name: string; people: number }
export interface PersonBudget extends BudgetState {
  email: string;
  teams: string[];
  primary_team: string;
  fixed: boolean; // an admin fixed primary_team
  max_keys: number | null; // null: the default applies
}
export interface BudgetsReport { generated_at: string; departments: string[]; default_max_keys: number; teams: TeamBudget[]; people: PersonBudget[] }

export function useBudgets() {
  return useQuery({
    queryKey: ['observability', 'organization', 'budgets'],
    retry: (n, e) => !(e instanceof OrganizationError && e.status === 403) && n < 2,
    queryFn: async ({ signal }) => {
      const response = await getJson<BudgetsReport>('/platform/observability/organization/budgets', { signal });
      if (response.status !== 200 || !response.data) throw new OrganizationError(response.status);
      return response.data;
    },
  });
}

/** One admin write: a path under /platform/admin and its body. */
export interface BudgetPatch { path: string; body: Record<string, unknown> }

/** Sends the writes in order and reads the organization again; the first refusal stops it with the server's message. */
export function useSaveBudgets() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (patches: BudgetPatch[]) => {
      for (const p of patches) {
        const r = await patchJson<{ error?: { message?: string } }>(`/platform/admin${p.path}`, p.body);
        if (r.status !== 204) throw new Error(r.data?.error?.message ?? `The change was refused (${r.status}).`);
      }
    },
    onSettled: () => client.invalidateQueries({ queryKey: ['observability', 'organization'] }),
  });
}
