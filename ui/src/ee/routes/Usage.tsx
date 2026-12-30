// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// Usage.tsx — admins only: everyone's gateway tokens, prompt-cache reads and
// cost from the LiteLLM metrics in Thanos, split into people, Environment keys
// and traffic with no ACH team; by day, by model and by Environment.
import { ChartFrame } from '@/components/charts/ChartFrame';
import { Metric, Panel, SkelKpis, SkelPanel, TableDonut, Unavailable, rankClass } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { abbreviate, formatCurrency, formatCurrencyCompact, formatInt, formatPercent, formatShortDay } from '@/lib/format';
import { CACHE_TARGET, cacheStatus } from '@/lib/observability-targets';
import { readShare, sumUsage, useOrgUsage, type OrgUsageReport, type UsageTotals } from '@ee/hooks/use-organization';
import { OrgHead, OrgTooLong, OrgUnavailable } from '@ee/components/OrgParts';
import { useEvidenceWindow } from '@ee/hooks/use-evidence-reports';

const KINDS = [
  { key: 'people', label: 'People', color: 'var(--green)' },
  { key: 'agents', label: 'Environment keys', color: 'var(--blue)' },
  { key: 'other', label: 'No ACH team', color: 'var(--muted)' },
] as const;

const tokens = (u: UsageTotals) => u.input_tokens + u.output_tokens;
const share = (u: UsageTotals) => { const v = readShare(u); return v == null ? '—' : formatPercent(v, 1); };

export function DailyCost({ daily }: { daily: OrgUsageReport['daily'] }) {
  const n = daily.length;
  const max = Math.max(0.01, ...daily.map((d) => d.people.cost + d.agents.cost + d.other.cost));
  return <div className="runway-chart" role="img" aria-label={`Cost per day, ${n} days, by kind of traffic`}>
    <ChartFrame max={max} format={formatCurrencyCompact} xLabels={[formatShortDay(daily[0].date), formatShortDay(daily[n - 1].date)]} hover={{ n, at: (i) => (i + 0.5) / n, tip: (i) => ({ title: formatShortDay(daily[i].date), rows: KINDS.map((k) => ({ label: k.label, value: formatCurrency(daily[i][k.key].cost), color: k.color })) }) }}>
      {(f) => daily.map((d, i) => { let acc = 0; return <g key={d.date}>{KINDS.map((k) => { const v = d[k.key].cost; const y0 = acc; acc += v; return v > 0 && <rect key={k.key} x={f.x((i + 0.15) / n)} width={f.x(0.7 / n) - f.left} y={f.y(acc)} height={f.y(y0) - f.y(acc)} fill={k.color} opacity=".85" />; })}</g>; })}
    </ChartFrame>
  </div>;
}

export function DailyCache({ daily }: { daily: OrgUsageReport['daily'] }) {
  const n = daily.length;
  const line = (key: 'people' | 'agents') => daily.map((d, i) => ({ i, v: readShare(d[key]) })).filter((p) => p.v != null);
  return <div className="runway-chart" role="img" aria-label={`Prompt cache-read share per day for people and Environment keys, against the ${formatPercent(CACHE_TARGET, 0)} target`}>
    <ChartFrame max={1} format={(v) => formatPercent(v, 0)} xLabels={[formatShortDay(daily[0].date), formatShortDay(daily[n - 1].date)]} hover={{ n, at: (i) => (i + 0.5) / n, tip: (i) => ({ title: formatShortDay(daily[i].date), rows: [
      { label: 'People', value: share(daily[i].people), color: 'var(--green)', y: readShare(daily[i].people) ?? undefined },
      { label: 'Environment keys', value: share(daily[i].agents), color: 'var(--blue)', y: readShare(daily[i].agents) ?? undefined },
    ] }) }}>{(f) => <>
      <line x1={f.left} x2={f.right} y1={f.y(CACHE_TARGET)} y2={f.y(CACHE_TARGET)} stroke="var(--muted)" strokeDasharray="4 4" />
      {(['people', 'agents'] as const).map((key) => <polyline key={key} points={line(key).map((p) => `${f.x((p.i + 0.5) / n)},${f.y(p.v!)}`).join(' ')} fill="none" stroke={key === 'people' ? 'var(--green)' : 'var(--blue)'} strokeWidth="1.8" />)}
    </>}</ChartFrame>
  </div>;
}

type Row = UsageTotals & { name: string };
function usageColumns(name: string): DataTableColumn<Row>[] {
  return [
    { key: 'name', header: name, cell: (r) => <span className="mono">{r.name}</span>, sortAccessor: (r) => r.name },
    { key: 'tokens', header: 'Tokens', className: 'num', headerClassName: 'num', cell: (r) => abbreviate(tokens(r)), sortAccessor: tokens },
    { key: 'cache', header: 'Cache read', className: 'num', headerClassName: 'num', cell: (r) => <span style={cacheStatus(readShare(r)) === 'over' ? { color: 'var(--danger)' } : undefined}>{share(r)}</span>, sortAccessor: (r) => readShare(r) },
    { key: 'requests', header: 'Requests', className: 'num', headerClassName: 'num', cell: (r) => formatInt(Math.round(r.requests)), sortAccessor: (r) => r.requests },
    { key: 'cost', header: 'Cost', className: 'num', headerClassName: 'num', cell: (r) => formatCurrency(r.cost), sortAccessor: (r) => r.cost },
  ];
}

// A table and its donut by cost, hover linked both ways (the Cost page's layout).
function UsageTable({ title, subtitle, name, rows, empty }: { title: string; subtitle: string; name: string; rows: Row[]; empty: string }) {
  const ranked = [...rows].sort((a, b) => b.cost - a.cost);
  return <Panel title={title} subtitle={subtitle} className="report-gap">{ranked.length
    ? <TableDonut label={`${title} by cost`} noun="cost" format={formatCurrency} slices={ranked.map((r, i) => ({ id: r.name, name: r.name, value: r.cost, cls: rankClass(i) }))}>
      {(hover) => <DataTable<Row> columns={usageColumns(name)} rows={ranked} highlight={hover} getRowId={(r) => r.name} defaultSort={{ key: 'cost', dir: 'desc' }} pageSize={10} />}
    </TableDonut>
    : <Unavailable>{empty}</Unavailable>}</Panel>;
}

export function Usage() {
  const query = useOrgUsage();
  const { tooLong } = useEvidenceWindow();
  const head = <OrgHead title="Usage">Tokens, prompt-cache reads and cost through the gateway, for people and for Environment keys. Figures are LiteLLM's metric estimates, not a bill.</OrgHead>;
  if (tooLong) return <>{head}<OrgTooLong /></>;
  if (query.isPending) return <>{head}<SkelKpis n={3} /><SkelPanel title="Cost per day" chart /></>;
  if (query.isError || !query.data) return <>{head}<OrgUnavailable error={query.error} retry={() => void query.refetch()} /></>;
  const d = query.data;
  if (d.state === 'not_instrumented') return <>{head}<Unavailable>Gateway metrics are not configured on this installation (Thanos).</Unavailable></>;
  const all = sumUsage(d.people, d.agents, d.other);
  const models: Row[] = d.models.filter((m) => m.cost > 0 || m.input_tokens > 0).map((m) => ({ ...m, name: m.model }));
  const envs: Row[] = d.environments.map((e) => ({ ...e, name: e.environment }));
  return <>{head}
    <p className="report-source-note">{formatShortDay(d.start)} to {formatShortDay(d.end)} · today so far in the totals, complete days in the charts{d.state === 'partial' ? ' · some figures could not be read and are missing' : ''}</p>
    <div className="metric-grid">
      <Metric icon="↗" label="Tokens" value={abbreviate(tokens(all))}>{abbreviate(all.input_tokens)} input · {abbreviate(all.output_tokens)} output · {formatInt(Math.round(all.requests))} requests.</Metric>
      <Metric icon="◎" label="Prompt cache read" value={share(all)}>People {share(d.people)} · Environment keys {share(d.agents)} · target {formatPercent(CACHE_TARGET, 0)}.</Metric>
      <Metric icon="$" label="Cost" value={formatCurrency(all.cost)}>People {formatCurrency(d.people.cost)} · Environment keys {formatCurrency(d.agents.cost)} · no ACH team {formatCurrency(d.other.cost)}.</Metric>
    </div>
    <div className="breakdown">
      <Panel title="Cost per day" subtitle="People, Environment keys and traffic with no ACH team"><DailyCost daily={d.daily} /></Panel>
      <Panel title="Prompt cache read per day" subtitle={`Share of input served from the provider cache; dashed line at the ${formatPercent(CACHE_TARGET, 0)} target`}><DailyCache daily={d.daily} /></Panel>
    </div>
    <UsageTable title="By model" subtitle="All traffic; MCP tool calls are not counted" name="Model" rows={models} empty="No model traffic in this period." />
    <UsageTable title="By Environment" subtitle="Traffic of Environment keys" name="Environment" rows={envs} empty="No Environment-key traffic in this period." />
    <section className="panel callout report-gap"><b>Where this comes from</b><p>LiteLLM's Prometheus metrics, read from Thanos. People are keys on a member's own team, Environment keys on an Environment's team; No ACH team is traffic through keys ACH did not issue. Increases are extrapolated, so totals differ slightly from the spend LiteLLM records, and from the Members page, which reads Langfuse. Thanos keeps about 35 days.</p></section>
  </>;
}
