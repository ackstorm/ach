// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// Coding.tsx — the caller's own Claude Code activity from the metrics it
// exports over OTLP (ach-cli environment hydrate -g --telemetry), read from
// Thanos (/platform/observability/coding). A metric no series carries shows a
// dash, never 0.
import { EVIDENCE_LIMIT_NOTICE, useEvidenceReport, useEvidenceWindow, type Breakdown, type CodingReport, type TrendMetric } from '@ee/hooks/use-evidence-reports';
import { Bars, Metric, Panel, ReportHead, SkelKpis, SkelPanel, Unavailable } from '@/components/analytics/ReportParts';
import { formatCurrency, formatDuration, formatInt, formatPercent, abbreviate } from '@/lib/format';

const value = (m: TrendMetric | undefined, format: (n: number) => string) => m?.value == null ? undefined : format(m.value);

// Sums breakdown rows by one label, largest first.
function by(b: Breakdown | undefined, label: string) {
  const sums = new Map<string, number>();
  for (const row of b?.rows ?? []) sums.set(row.labels[label] || 'unknown', (sums.get(row.labels[label] || 'unknown') ?? 0) + row.value);
  return [...sums].map(([name, n]) => ({ name, value: n })).sort((a, b) => b.value - a.value);
}

export function Coding() {
  const query = useEvidenceReport<CodingReport>('coding');
  const { tooLong } = useEvidenceWindow();
  const head = <ReportHead title="Coding tools">Your Claude Code sessions, code changes, and edit decisions, as Claude Code reports them.</ReportHead>;
  if (tooLong) return <>{head}<p className="report-source-note">{EVIDENCE_LIMIT_NOTICE}</p></>;
  if (query.isPending) return <>{head}<SkelKpis n={4} /><SkelKpis n={4} /><SkelPanel title="Edit decisions by tool" /></>;
  if (query.isError || !query.data) return <>{head}<div role="alert" className="report-source-note">Coding activity could not be loaded. <button type="button" className="btn sm" disabled={query.isFetching} onClick={() => void query.refetch()}>Retry</button></div></>;
  const d = query.data;
  if (d.sessions.state === 'not_instrumented') return <>{head}<Unavailable>Coding-tool metrics are not configured on this installation.</Unavailable></>;
  const edits = d.edits.rows;
  const accepted = edits.filter((r) => r.labels.decision === 'accept').reduce((s, r) => s + r.value, 0);
  const decided = edits.reduce((s, r) => s + r.value, 0);
  const tools = by(d.edits, 'tool_name');
  const languages = by(d.edits, 'language');
  const modelCost = by(d.model_cost, 'model');
  const modelTokens = by(d.model_tokens, 'model');
  const empty = (b: Breakdown) => b.reason === 'no_series' ? 'No activity recorded in this period.' : 'This breakdown could not be read.';
  return <>{head}
    <div className="metric-grid"><Metric icon="◷" label="Sessions" value={value(d.sessions, formatInt)}>Claude Code sessions started or resumed.</Metric><Metric icon="◷" label="Active time" value={value(d.active_time, (n) => formatDuration(n * 1000))}>Time spent typing or waiting on Claude Code, not idle time.</Metric><Metric icon="✎" label="Lines changed" value={d.lines_added.value == null || d.lines_removed.value == null ? undefined : `+${formatInt(d.lines_added.value)} / −${formatInt(d.lines_removed.value)}`}>Lines added and removed by accepted edits.</Metric><Metric icon="✓" label="Edits accepted" value={decided ? formatPercent(accepted / decided, 0) : undefined}>{decided ? `${formatInt(accepted)} of ${formatInt(decided)} edit decisions.` : d.edits.reason && d.edits.reason !== 'no_series' ? 'Edit decisions could not be read.' : 'No edit decisions in this period.'}</Metric></div>
    <div className="metric-grid"><Metric icon="⑂" label="Commits" value={value(d.commits, formatInt)}>Commits Claude Code created.</Metric><Metric icon="⑂" label="Pull requests" value={value(d.pull_requests, formatInt)}>Pull requests Claude Code opened.</Metric><Metric icon="$" label="Estimated cost" value={value(d.cost, formatCurrency)}>Claude Code's own estimate at list prices; your billed spend is on the Cost page.</Metric><Metric icon="↗" label="Tokens" value={value(d.tokens, abbreviate)}>Input, output, and cache tokens Claude Code counted.</Metric></div>
    <div className="breakdown report-gap"><Panel title="Edit decisions by tool" subtitle="Accepted and rejected edits per editing tool">{tools.length ? <Bars rows={tools} /> : <Unavailable>{empty(d.edits)}</Unavailable>}</Panel><Panel title="Edit decisions by language" subtitle="Language of the edited file">{languages.length ? <Bars color="purple" rows={languages} /> : <Unavailable>{empty(d.edits)}</Unavailable>}</Panel></div>
    <div className="breakdown report-gap"><Panel title="Estimated cost by model" subtitle="Claude Code's estimate at list prices">{modelCost.length ? <Bars color="amber" rows={modelCost.map((r) => ({ ...r, display: formatCurrency(r.value) }))} /> : <Unavailable>{empty(d.model_cost)}</Unavailable>}</Panel><Panel title="Tokens by model" subtitle="Input, output, and cache tokens">{modelTokens.length ? <Bars color="cyan" rows={modelTokens.map((r) => ({ ...r, display: abbreviate(r.value) }))} /> : <Unavailable>{empty(d.model_tokens)}</Unavailable>}</Panel></div>
    <section className="panel callout report-gap"><b>Where this comes from</b><p>Claude Code sends these metrics once you run <code>ach-cli environment hydrate -g --telemetry</code>. Sessions before that, and other coding tools, are not counted.</p></section>
  </>;
}
