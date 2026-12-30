// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// OrgOverview.tsx — admins only: the Organization landing page, the user
// Overview for everyone (or one team): spend, tokens and requests against the
// previous period, active members, the context targets, spend per day, top
// apps, departments, usage by model, outcome and latency, and the work
// classification. The Enterprise Overview's evidence blocks read the
// organization routes through EvidenceSource.
import { ArrowRight } from 'lucide-react';
import { Link } from 'react-router';
import { Bars, Panel, SkelKpis, SkelPanel, Unavailable } from '@/components/analytics/ReportParts';
import { UsageByModel } from '@ee/components/analytics/UsageByModel';
import { Delta, previousRange } from '@/components/observability/KpiDelta';
import { EvidenceSource, useEvidenceReport, useEvidenceWindow, type GenerationLatency } from '@ee/hooks/use-evidence-reports';
import { abbreviate, formatCurrency, formatInt, formatPercent, formatSeconds } from '@/lib/format';
import { CACHE_TARGET } from '@/lib/observability-targets';
import type { StatsModelRow } from '@/lib/api-types';
import { useConsoleDateRange } from '@/stores/console-range';
import { EvidenceHero, RuntimeInsights, WorkClassification } from '../overview';
import { OrgHead, OrgTooLong, OrgUnavailable } from '@ee/components/OrgParts';
import { isActiveWeek, sumUsage, useOrgTeam, useOrgUsage, useOrganization, type UsageTotals } from '@ee/hooks/use-organization';
import { DailyCache, DailyCost } from './Usage';
import { Spark } from './Overview';

// Thanos keeps about 35 days: an earlier comparison period reads as empty, not as zero.
const RETENTION_DAYS = 34;
const pct = (now: number, before: number | undefined) => before ? now / before - 1 : null;

function OutcomeLatency() {
  const query = useEvidenceReport<GenerationLatency>('latency');
  const d = query.data;
  if (query.isPending) return <SkelPanel title="Outcome and latency" className="" />;
  if (!d?.available || !d.latency) return <Panel title="Outcome and latency"><Unavailable>Latency is not available for this period.</Unavailable></Panel>;
  const failed = d.outcomes.find((o) => o.status === 'error')?.count ?? 0;
  const total = d.row_count ?? 0;
  return <Panel title="Outcome and latency" subtitle={`${formatInt(total)} model calls${d.sampled ? ', sampled' : ''}`}>
    <Bars share={false} rows={[
      { name: 'Failed calls', value: failed, display: total ? `${formatInt(failed)} · ${formatPercent(failed / total, 1)}` : '—' },
      { name: 'Median latency', value: d.latency.p50_ms ?? 0, display: formatSeconds(d.latency.p50_ms, 2) },
      { name: 'P95 latency', value: d.latency.p95_ms ?? 0, display: formatSeconds(d.latency.p95_ms, 2) },
      { name: 'Median time to first token', value: d.latency.ttft_p50_ms ?? 0, display: formatSeconds(d.latency.ttft_p50_ms, 2) },
    ]} />
  </Panel>;
}

const toModelRows = (models: Array<UsageTotals & { model: string }>, total: number): StatsModelRow[] => models.map((m) => ({
  model: m.model, requests: Math.round(m.requests), input_tokens: m.input_tokens, output_tokens: m.output_tokens, total_tokens: m.input_tokens + m.output_tokens,
  cache_read_tokens: m.cache_read_tokens, spend: m.cost, spend_pct: total ? m.cost / total : null, last_used: null,
}));

export function OrgOverview() {
  const range = useConsoleDateRange();
  const { tooLong } = useEvidenceWindow();
  const team = useOrgTeam((s) => s.team);
  const prev = previousRange(range);
  const comparable = Date.parse(prev.start) >= Date.now() - RETENTION_DAYS * 86_400_000;
  const usage = useOrgUsage();
  const before = useOrgUsage(prev, comparable).data;
  const org = useOrganization().data;
  const head = <OrgHead title="Overview">Everyone's AI usage{team ? ` in ${team}` : ''}: spend, tokens and the models behind them, how the context is shaped, and who is using the platform.</OrgHead>;
  if (tooLong) return <>{head}<OrgTooLong /></>;
  if (usage.isPending) return <>{head}<SkelKpis n={4} className="kpis" card="kpi" /><SkelPanel title="Spend per day" chart /></>;
  if (usage.isError || !usage.data) return <>{head}<OrgUnavailable error={usage.error} retry={() => void usage.refetch()} /></>;
  const d = usage.data;
  const now = sumUsage(d.people, d.agents, d.other);
  const then = before ? sumUsage(before.people, before.agents, before.other) : undefined;
  const daily = d.daily.map((x) => sumUsage(x.people, x.agents, x.other));
  const active = org?.people.filter((p) => p.requests > 0).length;
  const departments = org?.teams?.map((t) => ({ name: t.name, members: t.members, active: org.people.filter((p) => p.teams.includes(t.name) && isActiveWeek(p.state)).length }))
    .filter((t) => t.members >= 3).sort((a, b) => b.active / b.members - a.active / a.members).slice(0, 5);
  const source = { base: '/platform/observability/organization', params: (team ? { team } : {}) as Record<string, string> };
  return <EvidenceSource.Provider value={source}>{head}
    <div className="kpis">
      <div className="panel kpi"><div className="khead"><span className="badge">◎</span>Active members</div><div className="value">{active == null ? '—' : formatInt(active)}{org && <span className="of"> / {formatInt(org.summary.members)}</span>}</div><div className="delta">{org ? `${formatInt(org.summary.hour + org.summary.day)} in the last day` : 'Loading…'}</div></div>
      <div className="panel kpi"><div className="khead"><span className="badge">$</span>Spend</div><div className="value">{formatCurrency(now.cost)}</div><div className="delta">People {formatCurrency(d.people.cost)} · Environment keys {formatCurrency(d.agents.cost)}</div><Delta pct={pct(now.cost, then?.cost)} bad /><Spark values={daily.map((x) => x.cost)} /></div>
      <div className="panel kpi"><div className="khead"><span className="badge">⬡</span>Tokens</div><div className="value">{abbreviate(now.input_tokens + now.output_tokens)}</div><div className="delta">{abbreviate(now.input_tokens)} input · {abbreviate(now.output_tokens)} output</div><Delta pct={pct(now.input_tokens + now.output_tokens, then && then.input_tokens + then.output_tokens)} /><Spark color="blue" values={daily.map((x) => x.input_tokens + x.output_tokens)} /></div>
      <div className="panel kpi"><div className="khead"><span className="badge">↗</span>Requests</div><div className="value">{formatInt(Math.round(now.requests))}</div><div className="delta">{comparable ? 'Model calls through the gateway' : 'No comparison: metrics are kept about 35 days'}</div><Delta pct={pct(now.requests, then?.requests)} /><Spark values={daily.map((x) => x.requests)} /></div>
    </div>
    <EvidenceHero range={range} />
    <div className="overview-grid"><div className="overview-main">
      <Panel title="Spend per day" subtitle="People, Environment keys and traffic with no ACH team · complete days" className="chart-centred"><DailyCost daily={d.daily} /></Panel>
      <Panel title="Prompt cache read per day" subtitle={`Share of input served from the provider cache; dashed line at the ${formatPercent(CACHE_TARGET, 0)} target`} className="chart-centred"><DailyCache daily={d.daily} /></Panel>
      <Panel title="Departments" subtitle="Members active this week, highest adoption first (departments of 3 or more)" action={<Link className="go right" to="/organization/adoption" aria-label="Open Adoption"><ArrowRight size={16} aria-hidden="true" /></Link>}>
        {departments?.length ? <Bars share={false} rows={departments.map((t) => ({ name: t.name, value: t.active, display: `${t.active} of ${t.members}` }))} /> : <p className="report-source-note">{org ? 'No department of 3 or more members.' : 'Loading…'}</p>}
      </Panel>
    </div>
      <section className="panel insights"><div className="panel-title"><h2>Runtime</h2></div>
        <RuntimeInsights />
      </section>
    </div>
    <div className="lower-grid"><UsageByModel models={toModelRows(d.models, now.cost)} /><OutcomeLatency /></div>
    <WorkClassification tooLong={tooLong} />
  </EvidenceSource.Provider>;
}
