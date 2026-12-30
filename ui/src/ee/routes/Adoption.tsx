// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// Adoption.tsx — admins only: who has signed in to ACH and who keeps using it,
// over twelve rolling weeks (/platform/observability/organization).
import { ChartFrame } from '@/components/charts/ChartFrame';
import { Bars, Metric, Panel, SkelKpis, SkelPanel, TableDonut, Unavailable, rankClass } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { abbreviate, formatDecimal, formatInt, formatPercent, formatShortDay } from '@/lib/format';
import { STATES, isActiveWeek, useOrganization, type OrgPerson, type OrgWeek } from '@ee/hooks/use-organization';
import { OrgHead, OrgTooLong, OrgUnavailable } from '@ee/components/OrgParts';
import { useEvidenceWindow } from '@ee/hooks/use-evidence-reports';

const weekLabel = (w: OrgWeek) => formatShortDay(w.end.slice(0, 10));

function WeeklyActive({ weeks }: { weeks: OrgWeek[] }) {
  const n = weeks.length;
  const max = Math.max(1, ...weeks.map((w) => w.members));
  return <div className="runway-chart" role="img" aria-label={`Weekly active members, ${n} weeks: ${weeks.map((w) => `${weekLabel(w)} ${w.active} of ${w.members}`).join(', ')}`}>
    <ChartFrame max={max} format={(v) => formatInt(Math.round(v))} xLabels={[weekLabel(weeks[0]), weekLabel(weeks[n - 1])]} hover={{ n, at: (i) => (i + 0.5) / n, tip: (i) => ({ title: `Week to ${weekLabel(weeks[i])}`, rows: [
      { label: 'Active', value: formatInt(weeks[i].active), color: 'var(--green)', y: weeks[i].active },
      { label: 'Signed in', value: formatInt(weeks[i].members), color: 'var(--muted)', y: weeks[i].members },
      { label: 'Share', value: weeks[i].members ? formatPercent(weeks[i].active / weeks[i].members, 0) : '—', color: 'transparent' },
    ] }) }}>{(f) => <>
      {weeks.map((w, i) => <rect key={w.end} x={f.x((i + 0.18) / n)} width={f.x(0.64 / n) - f.left} y={f.y(w.active)} height={f.bottom - f.y(w.active)} rx="2" fill="var(--green)" opacity={i === n - 1 ? 1 : 0.8} />)}
      <polyline points={weeks.map((w, i) => `${f.x((i + 0.5) / n)},${f.y(w.members)}`).join(' ')} fill="none" stroke="var(--muted)" strokeWidth="1.5" strokeDasharray="4 4" />
    </>}</ChartFrame>
  </div>;
}

function WeeklySessions({ weeks }: { weeks: OrgWeek[] }) {
  const n = weeks.length;
  const max = Math.max(1, ...weeks.map((w) => w.sessions));
  return <div className="runway-chart" role="img" aria-label={`Sessions per week, ${n} weeks: ${weeks.map((w) => `${weekLabel(w)} ${w.sessions}`).join(', ')}`}>
    <ChartFrame max={max} format={(v) => formatInt(Math.round(v))} xLabels={[weekLabel(weeks[0]), weekLabel(weeks[n - 1])]} hover={{ n, at: (i) => (i + 0.5) / n, tip: (i) => ({ title: `Week to ${weekLabel(weeks[i])}`, rows: [
      { label: 'Sessions', value: formatInt(weeks[i].sessions), color: 'var(--blue)', y: weeks[i].sessions },
      { label: 'Requests', value: formatInt(weeks[i].requests), color: 'transparent' },
      { label: 'Per active member', value: weeks[i].active ? formatDecimal(weeks[i].sessions / weeks[i].active, 1) : '—', color: 'transparent' },
    ] }) }}>{(f) => weeks.map((w, i) => <rect key={w.end} x={f.x((i + 0.18) / n)} width={f.x(0.64 / n) - f.left} y={f.y(w.sessions)} height={f.bottom - f.y(w.sessions)} rx="2" fill="var(--blue)" opacity={i === n - 1 ? 1 : 0.8} />)}</ChartFrame>
  </div>;
}

// Departments are LiteLLM teams (the default team every user joins is left out
// by the server). A ranking needs a few people: a one-person team is always 0 or 100%.
const MIN_RANKED = 3;
type Department = { name: string; members: number; active: number; rate: number; sessions: number; tokens: number };
function departments(teams: string[], people: OrgPerson[]): Department[] {
  return teams.map((name) => {
    const group = people.filter((p) => p.teams.includes(name));
    const active = group.filter((p) => isActiveWeek(p.state)).length;
    return { name, members: group.length, active, rate: group.length ? active / group.length : 0, sessions: group.reduce((n, p) => n + p.sessions, 0), tokens: group.reduce((n, p) => n + p.input_tokens + p.output_tokens, 0) };
  }).sort((a, b) => b.active - a.active || b.members - a.members);
}

function Departments({ list, activePeople }: { list: Department[]; activePeople: number }) {
  const ranked = list.filter((d) => d.members >= MIN_RANKED).sort((a, b) => b.rate - a.rate || b.members - a.members);
  const top = ranked[0];
  const columns: DataTableColumn<Department>[] = [
    { key: 'name', header: 'Department', cell: (d) => d.name, sortAccessor: (d) => d.name },
    { key: 'members', header: 'Members', className: 'num', headerClassName: 'num', cell: (d) => formatInt(d.members), sortAccessor: (d) => d.members },
    { key: 'active', header: 'Active this week', className: 'num', headerClassName: 'num', cell: (d) => formatInt(d.active), sortAccessor: (d) => d.active },
    { key: 'rate', header: 'Adoption', className: 'num', headerClassName: 'num', cell: (d) => d.members < MIN_RANKED ? <span className="faint" title={`Fewer than ${MIN_RANKED} members: not ranked`}>{formatPercent(d.rate, 0)}</span> : formatPercent(d.rate, 0), sortAccessor: (d) => d.rate },
    { key: 'sessions', header: 'Sessions (30 d)', className: 'num', headerClassName: 'num', cell: (d) => formatInt(d.sessions), sortAccessor: (d) => d.sessions },
    { key: 'tokens', header: 'Tokens (30 d)', className: 'num', headerClassName: 'num', cell: (d) => abbreviate(d.tokens), sortAccessor: (d) => d.tokens },
  ];
  return <Panel title="Adoption by department" subtitle={top ? `Highest adoption: ${top.name}, ${formatPercent(top.rate, 0)} of its ${top.members} members active this week (departments of ${MIN_RANKED} or more)` : 'Departments are the LiteLLM teams people join through SSO'} className="report-gap">
    <p className="report-source-note">Each slice is a department's members active this week; someone in several departments is in each slice, so the centre counts people once.</p>
    <TableDonut label="Active members this week by department" noun="active" format={(n) => formatInt(n)} centre={{ value: formatInt(activePeople), noun: 'active' }}
      detail={(s) => { const d = list.find((x) => x.name === s.id)!; return `${d.active} of ${d.members} · ${formatPercent(d.rate, 0)}`; }}
      slices={list.map((d, i) => ({ id: d.name, name: d.name, value: d.active, cls: rankClass(i) }))}>
      {(hover) => <DataTable<Department> columns={columns} rows={list} highlight={hover} getRowId={(d) => d.name} defaultSort={{ key: 'rate', dir: 'desc' }} />}
    </TableDonut>
  </Panel>;
}

const delta = (now: number, before: number) => before ? `${now >= before ? '+' : ''}${formatPercent((now - before) / before, 0)} on the week before` : 'No activity the week before';

export function Adoption() {
  const query = useOrganization();
  const { tooLong } = useEvidenceWindow();
  const head = (at?: string) => <OrgHead title="Adoption" generatedAt={at}>Who has signed in to the platform and who keeps using it. It counts people and sessions, never what they asked or wrote. The weekly charts show the 12 weeks to the period's end.</OrgHead>;
  if (tooLong) return <>{head()}<OrgTooLong /></>;
  if (query.isPending) return <>{head()}<SkelKpis n={3} /><div className="breakdown"><SkelPanel title="Weekly active members" chart className="" /><SkelPanel title="Sessions per week" chart className="" /></div></>;
  if (query.isError || !query.data) return <>{head()}<OrgUnavailable error={query.error} retry={() => void query.refetch()} /></>;
  const d = query.data;
  const s = d.summary;
  const weeks = d.weeks;
  const [prev, cur] = [weeks.at(-2), weeks.at(-1)];
  return <>{head(d.generated_at)}
    <div className="metric-grid">
      <Metric icon="◎" label="Members" value={formatInt(s.members)}>{s.new_members} joined in the last 12 weeks{d.other_users ? ` · ${d.other_users} more with gateway traffic who never signed in` : ''}.</Metric>
      <Metric icon="↗" label={cur ? `Active in the week to ${weekLabel(cur)}` : 'Active this week'} value={cur ? `${formatInt(cur.active)} / ${formatInt(cur.members)}` : undefined}>{cur?.members ? `${formatPercent(cur.active / cur.members, 0)} of members · ${s.hour + s.day} in the last day · ${s.hour + s.day + s.week + s.month} in 30 days.` : 'No members yet.'}</Metric>
      <Metric icon="◷" label={cur ? `Sessions in the week to ${weekLabel(cur)}` : 'Sessions this week'} value={cur ? formatInt(cur.sessions) : undefined}>{cur && prev ? `${delta(cur.sessions, prev.sessions)}.` : 'No earlier week to compare.'}</Metric>
    </div>
    <div className="breakdown">
      <Panel title="Weekly active members" subtitle="Members with at least one model call that week (bars), against everyone signed in by then (dashed)"><WeeklyActive weeks={weeks} /></Panel>
      <Panel title="Sessions per week" subtitle="Distinct sessions; calls that carry no session id are not counted"><WeeklySessions weeks={weeks} /></Panel>
    </div>
    {d.teams === null ? <Panel title="Adoption by department" className="report-gap"><Unavailable>Departments could not be read from LiteLLM.</Unavailable></Panel>
      : d.teams.length ? <Departments list={departments(d.teams.map((t) => t.name), d.people)} activePeople={d.people.filter((p) => isActiveWeek(p.state)).length} /> : <Panel title="Adoption by department" className="report-gap"><Unavailable>No member belongs to a department team.</Unavailable></Panel>}
    <Panel title="Where members stand" subtitle={`All ${formatInt(s.members)} members, by their last model call`} className="report-gap"><Bars rows={STATES.map(({ state, label }) => ({ name: label, value: s[state] }))} /></Panel>
    <section className="panel callout report-gap"><b>Where this comes from</b><p>Members are the people who have signed in to ACH. Activity is their model calls as Langfuse records them, through any of their keys: before 16 November 2026 the gateway did not record which key made a call, so agents running on a member's Environment keys count as that member's activity. The Members page separates them for the last 30 days.</p></section>
  </>;
}
