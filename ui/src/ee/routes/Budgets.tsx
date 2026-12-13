// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// Budgets.tsx — admins only: the spend ceiling of every team and person, the
// team each person's spend is charged to, and how many keys they may hold.
import { useState } from 'react';
import { Panel, SkelPanel } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { StatusPill } from '@/components/ui/StatusPill';
import { Tag } from '@/components/ui/Tag';
import { formatCurrency, formatInt, formatLocalDate, formatLocalDateTime, formatShortDay } from '@/lib/format';
import { useBudgets, useSaveBudgets, type BudgetPatch, type BudgetState, type PersonBudget, type TeamBudget } from '@ee/hooks/use-budgets';
import { OrgUnavailable } from '@ee/components/OrgParts';

// The periods offered; 'none' is what the admin routes take for a budget that never resets, which reads back as ''.
const PERIODS: Array<[string, string]> = [['30d', 'Monthly'], ['7d', 'Weekly'], ['1d', 'Daily'], ['none', 'No reset']];
const period = (d: string) => PERIODS.find(([v]) => v === (d || 'none'))?.[1] ?? d;
const used = (b: BudgetState) => b.max_budget == null ? null : b.max_budget > 0 ? b.spend / b.max_budget : 1;

function Spent({ b }: { b: BudgetState }) {
  const share = used(b);
  const since = `since ${formatShortDay(b.spend_since)}`;
  if (share == null) return <span title={since}>{formatCurrency(b.spend)} <span className="faint">· no budget</span></span>;
  const tone = share >= 1 ? ' red' : share >= 0.8 ? ' amber' : '';
  return <span className="budget-spent" title={since}>
    <span>{formatCurrency(b.spend)} <span className="muted">of {formatCurrency(b.max_budget)}</span></span>
    <span className={`bar${tone}`} role="img" aria-label={`${Math.round(share * 100)}% of the budget used`}><i style={{ width: `${Math.min(share, 1) * 100}%` }} /></span>
  </span>;
}

function State({ b }: { b: BudgetState }) {
  const share = used(b);
  if (share == null) return <Tag dim>No budget</Tag>;
  return share >= 1 ? <StatusPill tone="danger">Refused</StatusPill> : share >= 0.8 ? <StatusPill tone="warn">Near limit</StatusPill> : <StatusPill tone="ok">Within budget</StatusPill>;
}

const resets = (b: BudgetState) => b.max_budget == null ? '—' : b.budget_reset_at ? `${period(b.budget_duration)} · ${formatLocalDate(b.budget_reset_at)}` : 'Never';
const budgetColumns = <T extends BudgetState>(): DataTableColumn<T>[] => [
  { key: 'spent', header: 'Spent', cell: (b) => <Spent b={b} />, sortAccessor: (b) => b.spend },
  { key: 'resets', header: 'Resets', cell: (b) => <span className="muted">{resets(b)}</span> },
  { key: 'state', header: 'State', cell: (b) => <State b={b} />, sortAccessor: used },
];

export type Target = { team: TeamBudget } | { person: PersonBudget };
export interface BudgetForm { budget: string; duration: string; team: string; maxKeys: string }

const row = (t: Target): BudgetState => 'team' in t ? t.team : t.person;
export const formOf = (t: Target): BudgetForm => {
  const b = row(t);
  return {
    budget: b.max_budget == null ? '' : String(b.max_budget), duration: b.max_budget == null ? '30d' : b.budget_duration || 'none',
    team: 'person' in t && t.person.fixed ? t.person.primary_team : '', maxKeys: 'person' in t && t.person.max_keys != null ? String(t.person.max_keys) : '',
  };
};

/** The writes that turn the row into the form: only what changed, and an empty budget or key limit changes nothing. */
export function patchesOf(t: Target, form: BudgetForm): BudgetPatch[] {
  const was = formOf(t);
  const base = 'team' in t ? `/teams/${encodeURIComponent(t.team.name)}` : `/users/${encodeURIComponent(t.person.email)}`;
  const out: BudgetPatch[] = [];
  if ('person' in t && form.team !== was.team) out.push({ path: `${base}/primary-team`, body: { team: form.team } });
  if (form.budget !== '' && (Number(form.budget) !== row(t).max_budget || form.duration !== was.duration)) {
    out.push({ path: `${base}/budget`, body: { max_budget: Number(form.budget), budget_duration: form.duration } });
  }
  if ('person' in t && form.maxKeys !== '' && Number(form.maxKeys) !== t.person.max_keys) out.push({ path: `${base}/limits`, body: { max_keys: Number(form.maxKeys) } });
  return out;
}

const valid = (f: BudgetForm) => (f.budget === '' || Number(f.budget) >= 0) && (f.maxKeys === '' || (Number.isInteger(Number(f.maxKeys)) && Number(f.maxKeys) >= 0));

function Editor({ target, departments, defaultMaxKeys, onClose }: { target: Target; departments: string[]; defaultMaxKeys: number; onClose: () => void }) {
  const [form, setForm] = useState(() => formOf(target));
  const save = useSaveBudgets();
  const set = (k: keyof BudgetForm) => (e: { target: { value: string } }) => setForm({ ...form, [k]: e.target.value });
  const patches = patchesOf(target, form);
  const person = 'person' in target ? target.person : null;
  const durations = PERIODS.some(([v]) => v === form.duration) ? PERIODS : [...PERIODS, [form.duration, form.duration] as [string, string]];
  const submit = () => save.mutate(patches, { onSuccess: onClose });
  return <Dialog open onOpenChange={(open) => { if (!open) onClose(); }}>
    <DialogContent className="max-w-md">
      <DialogHeader>
        <DialogTitle>{'team' in target ? `Team ${target.team.name}` : target.person.email}</DialogTitle>
        <DialogDescription>{person ? 'The budget caps everything this person spends, on their own key and on every Environment key they own.' : 'The budget caps what the people charged to this team spend together.'}</DialogDescription>
      </DialogHeader>
      <div className="budget-form" onKeyDown={(e) => { if (e.key === 'Enter' && patches.length && valid(form) && !save.isPending) submit(); }}>
        {person && <label><span>Charged to</span>
          <select value={form.team} onChange={set('team')}>
            <option value="">Automatic</option>
            {person.teams.map((t) => <option key={t} value={t}>{t}</option>)}
          </select>
          <small>Automatic is the first of {departments.length ? departments.join(', ') : 'the department list (empty)'} they belong to, else the team they joined first.</small>
        </label>}
        <label><span>Budget (USD)</span>
          <input type="number" min="0" step="0.01" inputMode="decimal" value={form.budget} onChange={set('budget')} placeholder="No budget" />
          <small>0 refuses every request.</small>
        </label>
        <label><span>Resets</span>
          <select value={form.duration} onChange={set('duration')}>{durations.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        </label>
        {person && <label><span>Maximum keys</span>
          <input type="number" min="0" step="1" inputMode="numeric" value={form.maxKeys} onChange={set('maxKeys')} placeholder={`Default (${defaultMaxKeys})`} />
          <small>Environment keys this person may hold.</small>
        </label>}
        {save.isError && <p className="budget-error" role="alert">{save.error.message}</p>}
      </div>
      <div className="flex justify-end gap-3">
        <button type="button" className="btn" onClick={onClose} disabled={save.isPending}>Cancel</button>
        <button type="button" className="btn primary" onClick={submit} disabled={!patches.length || !valid(form) || save.isPending}>Save</button>
      </div>
    </DialogContent>
  </Dialog>;
}

export function Budgets() {
  const query = useBudgets();
  const [editing, setEditing] = useState<Target | null>(null);
  const [search, setSearch] = useState('');
  const head = (at?: string) => <div className="head"><div><h1>Budgets</h1><p>What each team and each person may spend, the team every person's spend is charged to and how many keys they may hold.</p>{at && <p className="report-source-note">Updated {formatLocalDateTime(at)} · spend is up to five minutes old</p>}</div></div>;
  if (query.isPending) return <>{head()}<SkelPanel title="Teams" /></>;
  if (query.isError || !query.data) return <>{head()}<OrgUnavailable error={query.error} retry={() => void query.refetch()} /></>;
  const d = query.data;
  const q = search.trim().toLowerCase();
  const people = d.people.filter((p) => !q || p.email.includes(q) || p.teams.some((t) => t.toLowerCase().includes(q)));
  const edit = (t: Target, label: string) => <button type="button" className="btn sm" aria-label={label} onClick={() => setEditing(t)}>Edit</button>;
  const teamColumns: DataTableColumn<TeamBudget>[] = [
    { key: 'name', header: 'Team', cell: (t) => <span className="mono">{t.name}</span>, sortAccessor: (t) => t.name },
    { key: 'people', header: 'People charged', className: 'num', headerClassName: 'num', cell: (t) => formatInt(t.people), sortAccessor: (t) => t.people },
    ...budgetColumns<TeamBudget>(),
  ];
  const personColumns: DataTableColumn<PersonBudget>[] = [
    { key: 'email', header: 'Person', cell: (p) => <span className="mono">{p.email}</span>, sortAccessor: (p) => p.email },
    { key: 'teams', header: 'Teams', cell: (p) => p.teams.length ? <span className="muted">{p.teams.join(', ')}</span> : <span className="faint">—</span> },
    { key: 'primary', header: 'Charged to', cell: (p) => p.primary_team ? <span><Tag>{p.primary_team}</Tag>{p.fixed && <span className="faint"> fixed</span>}</span> : <span className="faint">No team</span>, sortAccessor: (p) => p.primary_team },
    ...budgetColumns<PersonBudget>(),
    { key: 'keys', header: 'Max keys', className: 'num', headerClassName: 'num', cell: (p) => p.max_keys ?? <span className="faint">{d.default_max_keys}</span>, sortAccessor: (p) => p.max_keys ?? d.default_max_keys },
  ];
  return <>{head(d.generated_at)}
    <Panel title={`Teams · ${formatInt(d.teams.length)}`} subtitle="A team budget caps what the people charged to it spend together">
      <DataTable<TeamBudget> columns={teamColumns} rows={d.teams} getRowId={(t) => t.name} defaultSort={{ key: 'spent', dir: 'desc' }} rowActions={(t) => edit({ team: t }, `Edit team ${t.name}`)} empty="LiteLLM has no team." />
    </Panel>
    <Panel title={`People · ${formatInt(people.length)}`} subtitle="A person's budget caps their own key and every Environment key they own" className="report-gap" action={<div className="members-tools"><input type="search" aria-label="Search people" placeholder="Email or team" value={search} onChange={(e) => setSearch(e.target.value)} /></div>}>
      <DataTable<PersonBudget> columns={personColumns} rows={people} getRowId={(p) => p.email} defaultSort={{ key: 'spent', dir: 'desc' }} pageSize={25} rowActions={(p) => edit({ person: p }, `Edit ${p.email}`)} empty="No person matches this search." />
    </Panel>
    <section className="panel callout report-gap"><b>How budgets work</b><p>Every request is charged to the person who made it and to one team, the one in Charged to. A budget is checked after the spend lands: the request that crosses it is served and the next ones are refused until the budget resets. Spent counts from the last reset, or from the 1st of the month where there is no budget. A change here applies to new requests within about a minute.</p></section>
    {editing && <Editor target={editing} departments={d.departments} defaultMaxKeys={d.default_max_keys} onClose={() => setEditing(null)} />}
  </>;
}
