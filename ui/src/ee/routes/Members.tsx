// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// Members.tsx — admins only: everyone who has signed in to ACH, their last
// activity and their own usage over 30 days; agents on Environment keys apart.
import { useState } from 'react';
import { Panel, Segmented, SkelPanel } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { StatusPill } from '@/components/ui/StatusPill';
import type { Tone } from '@/lib/status';
import { abbreviate, formatCurrency, formatInt, formatLocalDate, formatPercent, formatShortDay } from '@/lib/format';
import { STATES, cacheShare, useOrganization, type MemberState, type OrgPerson } from '@ee/hooks/use-organization';
import { OrgHead, OrgTooLong, OrgUnavailable, periodLabel } from '@ee/components/OrgParts';
import { useEvidenceWindow } from '@ee/hooks/use-evidence-reports';

const TONE: Record<MemberState, Tone> = { hour: 'ok', day: 'info', week: 'warn', month: 'danger', older: 'danger', inactive: 'danger' };
const LABEL = Object.fromEntries(STATES.map((s) => [s.state, s.label])) as Record<MemberState, string>;
const FILTERS = ['All', ...STATES.map((s) => s.label)];

/** One mark per day of the window: tall on a day with activity. */
function DaysStrip({ dates, start, days }: { dates: string[]; start: string; days: number }) {
  const on = new Set(dates);
  const t0 = Date.parse(`${start.slice(0, 10)}T00:00:00Z`);
  const day = (i: number) => new Date(t0 + i * 86_400_000).toISOString().slice(0, 10);
  return <svg className="days-strip" viewBox={`0 0 ${days * 3} 16`} width={days * 3} height="16" role="img" aria-label={`${dates.length} active days of ${days}`}>
    {Array.from({ length: days }, (_, i) => on.has(day(i))
      ? <rect key={i} x={i * 3} y="2" width="2.2" height="14" rx="1" fill="var(--green)"><title>{formatShortDay(day(i))}</title></rect>
      : <rect key={i} x={i * 3} y="13" width="2.2" height="3" rx="1" fill="var(--line)" />)}
  </svg>;
}

export const cost = (u: { cost: number; requests: number; zero_cost_requests: number }) => !u.requests ? '—' : u.zero_cost_requests === u.requests ? 'Subscription' : formatCurrency(u.cost);
export const cache = (u: Parameters<typeof cacheShare>[0]) => { const v = cacheShare(u); return v == null ? '—' : formatPercent(v, 0); };
export const tokens = (u: { input_tokens: number; output_tokens: number }) => u.input_tokens + u.output_tokens;

export function Members() {
  const query = useOrganization();
  const { tooLong } = useEvidenceWindow();
  const [filter, setFilter] = useState('All');
  const [search, setSearch] = useState('');
  const head = (at?: string) => <OrgHead title="Members" generatedAt={at}>Everyone who has signed in to ACH, with their own usage in the period. Traffic of Environment keys is on its own page.</OrgHead>;
  if (tooLong) return <>{head()}<OrgTooLong /></>;
  if (query.isPending) return <>{head()}<SkelPanel title="Members" /></>;
  if (query.isError || !query.data) return <>{head()}<OrgUnavailable error={query.error} retry={() => void query.refetch()} /></>;
  const d = query.data;
  const win = d.usage_window;
  const days = Math.round((Date.parse(win.end) - Date.parse(win.start)) / 86_400_000);
  const q = search.trim().toLowerCase();
  const rows = d.people.filter((p) => (filter === 'All' || LABEL[p.state] === filter) && (!q || p.email.includes(q) || p.teams.some((t) => t.toLowerCase().includes(q))));
  const columns: DataTableColumn<OrgPerson>[] = [
    { key: 'email', header: 'Member', cell: (p) => <span className="mono">{p.email}</span>, sortAccessor: (p) => p.email },
    { key: 'teams', header: 'Teams', cell: (p) => p.teams.length ? <span className="muted">{p.teams.join(', ')}</span> : <span className="faint">—</span> },
    { key: 'state', header: 'Active', cell: (p) => <StatusPill tone={TONE[p.state]}>{LABEL[p.state]}</StatusPill>, sortAccessor: (p) => -STATES.findIndex((s) => s.state === p.state) },
    { key: 'joined', header: 'Joined', cell: (p) => <span className="muted">{formatShortDay(p.joined)}</span>, sortAccessor: (p) => p.joined },
    { key: 'last', header: 'Last active', cell: (p) => <span className="muted">{p.last_active ? formatLocalDate(p.last_active) : '—'}</span>, sortAccessor: (p) => p.last_active },
    { key: 'days', header: `Active days (${days})`, cell: (p) => <span className="days-cell"><DaysStrip dates={p.active_dates} start={win.start} days={days} /><b>{p.active_dates.length}</b></span>, sortAccessor: (p) => p.active_dates.length },
    { key: 'sessions', header: 'Sessions', className: 'num', headerClassName: 'num', cell: (p) => p.sessions ? formatInt(p.sessions) : '—', sortAccessor: (p) => p.sessions },
    { key: 'tokens', header: 'Tokens', className: 'num', headerClassName: 'num', cell: (p) => tokens(p) ? abbreviate(tokens(p)) : '—', sortAccessor: (p) => tokens(p) },
    { key: 'cache', header: 'Cache read', className: 'num', headerClassName: 'num', cell: (p) => cache(p), sortAccessor: (p) => cacheShare(p) },
    { key: 'cost', header: 'Cost', className: 'num', headerClassName: 'num', cell: cost, sortAccessor: (p) => p.cost },
    { key: 'keys', header: 'Env. keys', className: 'num', headerClassName: 'num', cell: (p) => p.environment_keys || '—', sortAccessor: (p) => p.environment_keys },
  ];
  return <>{head(d.generated_at)}
    <Panel title={`Members · ${formatInt(rows.length)}`} subtitle={`Usage is each person's own key, ${periodLabel(win)}`} action={<div className="members-tools"><Segmented label="Filter by state" options={FILTERS} value={filter} onChange={setFilter} /><input type="search" aria-label="Search members" placeholder="Email or team" value={search} onChange={(e) => setSearch(e.target.value)} /></div>}>
      <DataTable<OrgPerson> columns={columns} rows={rows} getRowId={(p) => p.email} defaultSort={{ key: 'tokens', dir: 'desc' }} pageSize={25} empty="No member matches this filter." />
    </Panel>
    <section className="panel callout report-gap"><b>How to read it</b><p>Active is the age of the member's last model call through any of their keys, Environment keys included. Cache read is the share of input tokens served from the provider's prompt cache. Cost shows Subscription when every call was billed to a subscription (zero recorded cost).{d.other_users ? ` ${formatInt(d.other_users)} more people sent gateway traffic without ever signing in to ACH; they are not listed.` : ''}</p></section>
  </>;
}
