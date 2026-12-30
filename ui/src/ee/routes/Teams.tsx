// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// Teams.tsx — admins only: the departments side by side for the period:
// adoption, spend, how the prompt cache holds and how sessions run. It reads
// the Members and Work patterns reports for everyone and sums them per team,
// each person in the team their spend is charged to.
import { useState } from 'react';
import { Bars, Panel, SkelPanel, Unavailable } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { abbreviate, formatCurrency, formatDecimal, formatInt, formatPercent } from '@/lib/format';
import { cacheStatus, ratioStatus } from '@/lib/observability-targets';
import { isActiveWeek, useOrganization, useOrgPatterns, type OrgAgent, type OrgPerson, type PatternPerson } from '@ee/hooks/use-organization';
import { OrgHead, OrgTooLong, OrgUnavailable, periodLabel } from '@ee/components/OrgParts';
import { useEvidenceWindow } from '@ee/hooks/use-evidence-reports';

const danger = { color: 'var(--danger)' };
const per = (n: number, d: number) => d > 0 ? n / d : null;

export interface TeamRow {
  name: string;
  members: number;
  active: number;
  adoption: number | null;
  spend: number;          // people's own keys
  spendPerActive: number | null;
  agentSpend: number;     // Environment keys a member owns
  requests: number;
  sessions: number;
  cacheRead: number | null;
  uncached: number | null; // uncached input per output token
  tokensPerSession: number | null;
  compactions: number | null; // per 100 sessions
}

/** One row per team: a person counts in the team their spend is charged to, an Environment in each of its owners' teams. */
export function teamRows(teams: string[], people: OrgPerson[], agents: OrgAgent[], patterns: PatternPerson[]): TeamRow[] {
  return teams.map((name) => {
    const group = people.filter((p) => p.primary_team === name);
    const emails = new Set(group.map((p) => p.email));
    const work = patterns.filter((p) => emails.has(p.user_id));
    const sum = <T,>(rows: T[], f: (r: T) => number) => rows.reduce((n, r) => n + f(r), 0);
    const active = group.filter((p) => isActiveWeek(p.state)).length;
    const spend = sum(group, (p) => p.cost);
    const sessions = sum(work, (p) => p.sessions);
    const input = sum(work, (p) => p.input_tokens), cached = sum(work, (p) => p.cached_tokens), output = sum(work, (p) => p.output_tokens);
    return {
      name, members: group.length, active, adoption: per(active, group.length), spend, spendPerActive: per(spend, active),
      agentSpend: sum(agents.filter((a) => a.owners.some((o) => emails.has(o))), (a) => a.cost),
      requests: sum(group, (p) => p.requests), sessions,
      cacheRead: per(cached, sum(work, (p) => p.cache_input_tokens)), uncached: per(input - cached, output),
      tokensPerSession: per(input + output, sessions), compactions: per(100 * sum(work, (p) => p.compactions), sessions),
    };
  });
}

const pct = (v: number | null) => v == null ? '—' : formatPercent(v, 0);
const ratio = (v: number | null) => v == null ? '—' : `${formatDecimal(v, 1)} : 1`;
const money = (v: number | null) => v == null ? '—' : formatCurrency(v);

// The measures the chart can compare, each with how a value reads.
const MEASURES: Array<{ label: string; value: (t: TeamRow) => number | null; show: (v: number) => string }> = [
  { label: 'Spend per active member', value: (t) => t.spendPerActive, show: formatCurrency },
  { label: 'Adoption', value: (t) => t.adoption, show: (v) => formatPercent(v, 0) },
  { label: 'Spend', value: (t) => t.spend, show: formatCurrency },
  { label: 'Environment key spend', value: (t) => t.agentSpend, show: formatCurrency },
  { label: 'Prompt cache read', value: (t) => t.cacheRead, show: (v) => formatPercent(v, 0) },
  { label: 'Uncached input : output', value: (t) => t.uncached, show: (v) => `${formatDecimal(v, 1)} : 1` },
  { label: 'Tokens per session', value: (t) => t.tokensPerSession, show: abbreviate },
  { label: 'Compactions per 100 sessions', value: (t) => t.compactions, show: (v) => formatDecimal(v, 1) },
];

const num = { className: 'num', headerClassName: 'num' };
const columns: DataTableColumn<TeamRow>[] = [
  { key: 'name', header: 'Team', cell: (t) => t.name, sortAccessor: (t) => t.name },
  { key: 'members', header: 'Members', ...num, cell: (t) => formatInt(t.members), sortAccessor: (t) => t.members },
  { key: 'active', header: 'Active this week', ...num, cell: (t) => formatInt(t.active), sortAccessor: (t) => t.active },
  { key: 'adoption', header: 'Adoption', ...num, cell: (t) => pct(t.adoption), sortAccessor: (t) => t.adoption },
  { key: 'spend', header: 'Spend', ...num, cell: (t) => money(t.spend), sortAccessor: (t) => t.spend },
  { key: 'perActive', header: 'Per active member', ...num, cell: (t) => money(t.spendPerActive), sortAccessor: (t) => t.spendPerActive },
  { key: 'agents', header: 'Environment keys', ...num, cell: (t) => money(t.agentSpend), sortAccessor: (t) => t.agentSpend },
  { key: 'requests', header: 'Requests', ...num, cell: (t) => formatInt(t.requests), sortAccessor: (t) => t.requests },
  { key: 'sessions', header: 'Sessions', ...num, cell: (t) => formatInt(t.sessions), sortAccessor: (t) => t.sessions },
  { key: 'cache', header: 'Cache read', ...num, cell: (t) => <span style={cacheStatus(t.cacheRead) === 'over' ? danger : undefined}>{pct(t.cacheRead)}</span>, sortAccessor: (t) => t.cacheRead },
  { key: 'ratio', header: 'Uncached in : out', ...num, cell: (t) => <span style={ratioStatus(t.uncached) === 'over' ? danger : undefined}>{ratio(t.uncached)}</span>, sortAccessor: (t) => t.uncached },
  { key: 'tokens', header: 'Tokens / session', ...num, cell: (t) => t.tokensPerSession == null ? '—' : abbreviate(t.tokensPerSession), sortAccessor: (t) => t.tokensPerSession },
  { key: 'compactions', header: 'Compactions / 100 sessions', ...num, cell: (t) => t.compactions == null ? '—' : formatDecimal(t.compactions, 1), sortAccessor: (t) => t.compactions },
];

export function Teams() {
  const org = useOrganization(true);
  const patterns = useOrgPatterns(true);
  const { tooLong } = useEvidenceWindow();
  const [measure, setMeasure] = useState(MEASURES[0].label);
  const head = (at?: string) => <OrgHead title="Teams" generatedAt={at} teams={false}>The departments side by side for the period: how many members use the platform, what they spend, whether the prompt cache holds and how their sessions run.</OrgHead>;
  if (tooLong) return <>{head()}<OrgTooLong /></>;
  if (org.isPending || patterns.isPending) return <>{head()}<SkelPanel title="Compare teams" chart /><SkelPanel title="Teams" /></>;
  const failed = org.isError ? org : patterns.isError ? patterns : null;
  if (failed || !org.data || !patterns.data) return <>{head()}<OrgUnavailable error={failed?.error} retry={() => { void org.refetch(); void patterns.refetch(); }} /></>;
  const d = org.data;
  if (d.teams === null) return <>{head(d.generated_at)}<Unavailable>Departments could not be read from LiteLLM.</Unavailable></>;
  if (!d.teams.length) return <>{head(d.generated_at)}<Unavailable>No member belongs to a department team.</Unavailable></>;
  const rows = teamRows(d.teams.map((t) => t.name), d.people, d.agents, patterns.data.people);
  const m = MEASURES.find((x) => x.label === measure) ?? MEASURES[0];
  const bars = rows.flatMap((t) => { const v = m.value(t); return v == null ? [] : [{ name: t.name, value: v, display: m.show(v) }]; }).sort((a, b) => b.value - a.value);
  return <>{head(d.generated_at)}
    <p className="report-source-note">{periodLabel(d.usage_window)} · {formatInt(rows.length)} teams</p>
    <Panel title="Compare teams" subtitle="Pick a measure; teams without data for it are left out" className="report-gap" action={<select className="team-picker" aria-label="Measure" value={m.label} onChange={(e) => setMeasure(e.target.value)}>
        {MEASURES.map((x) => <option key={x.label} value={x.label}>{x.label}</option>)}
      </select>}>
      <Bars rows={bars} share={false} />
    </Panel>
    <Panel title="Teams" subtitle="Red is outside the console targets" className="report-gap">
      <DataTable<TeamRow> columns={columns} rows={rows} getRowId={(t) => t.name} defaultSort={{ key: 'perActive', dir: 'desc' }} />
    </Panel>
    <section className="panel callout report-gap"><b>How teams are counted</b><p>Teams are the LiteLLM teams people join through SSO. Each person counts in one team, the one their spend is charged to (Budgets shows and changes it), so someone charged to a team that is not a department is in no row. Spend and requests are people's own keys as Langfuse prices them, the same as the Members page; Environment keys count for the team of each of their owners. Cache, tokens, sessions and compactions come from Work patterns. Active means a model call in the last 7 days.</p></section>
  </>;
}
