// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// WorkPatterns.tsx — admins only: how people work with the models in the
// period, from their sessions in Langfuse: session length and peak
// context, session start size, prompt-cache misses, compactions, sessions
// picked up again hours later. People's own keys only.
import { Bars, Metric, Panel, SkelKpis, SkelPanel, Unavailable } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { abbreviate, formatDecimal, formatInt, formatPercent } from '@/lib/format';
import { cacheStatus, ratioStatus } from '@/lib/observability-targets';
import { useOrgPatterns, type PatternPerson } from '@ee/hooks/use-organization';
import { OrgHead, OrgTooLong, OrgUnavailable, periodLabel } from '@ee/components/OrgParts';
import { useEvidenceWindow } from '@ee/hooks/use-evidence-reports';

const danger = { color: 'var(--danger)' };
const cacheRead = (p: Pick<PatternPerson, 'cached_tokens' | 'cache_input_tokens'>) => p.cache_input_tokens > 0 ? p.cached_tokens / p.cache_input_tokens : null;
// Uncached input per output token: cache writes count as uncached, as on the Overview.
const uncachedRatio = (p: Pick<PatternPerson, 'input_tokens' | 'cached_tokens' | 'output_tokens'>) => p.output_tokens > 0 ? (p.input_tokens - p.cached_tokens) / p.output_tokens : null;
const ratio = (v: number | null) => v == null ? '—' : `${formatDecimal(v, 1)} : 1`;
const pct = (v: number | null) => v == null ? '—' : formatPercent(v, 0);

export function WorkPatterns() {
  const query = useOrgPatterns();
  const { tooLong } = useEvidenceWindow();
  const head = <OrgHead title="Work patterns">How people work with the models in the period: one session per task or one for everything, whether the prompt cache survives, how large sessions start and how often they compact. People's own keys only.</OrgHead>;
  if (tooLong) return <>{head}<OrgTooLong /></>;
  if (query.isPending) return <>{head}<SkelKpis n={3} /><SkelPanel title="Sessions" /></>;
  if (query.isError || !query.data) return <>{head}<OrgUnavailable error={query.error} retry={() => void query.refetch()} /></>;
  const { people, org, window } = query.data;
  if (!org.sessions) return <>{head}<Unavailable>No sessions in this period.</Unavailable></>;
  const sum = (k: keyof PatternPerson) => people.reduce((n, p) => n + (p[k] as number), 0);
  const all = { input_tokens: sum('input_tokens'), cached_tokens: sum('cached_tokens'), cache_input_tokens: sum('cache_input_tokens'), output_tokens: sum('output_tokens') };
  const starts = sum('starts');
  const startMean = starts ? people.reduce((n, p) => n + (p.start_mean ?? 0) * p.starts, 0) / starts : null;
  const misses = org.miss_hot + org.miss_idle + org.miss_away + org.miss_model;
  const compactions = org.c_lt150 + org.c_150_300 + org.c_300_600 + org.c_ge600;
  const columns: DataTableColumn<PatternPerson>[] = [
    { key: 'user', header: 'Member', cell: (p) => <span className="mono">{p.user_id}</span>, sortAccessor: (p) => p.user_id },
    { key: 'sessions', header: 'Sessions', className: 'num', headerClassName: 'num', cell: (p) => formatInt(p.sessions), sortAccessor: (p) => p.sessions },
    { key: 'perday', header: 'Per active day', className: 'num', headerClassName: 'num', cell: (p) => p.active_days ? formatDecimal(p.sessions / p.active_days, 1) : '—', sortAccessor: (p) => p.active_days ? p.sessions / p.active_days : null },
    { key: 'requests', header: 'Requests / session', className: 'num', headerClassName: 'num', cell: (p) => formatInt(Math.round(p.requests_median)), sortAccessor: (p) => p.requests_median },
    { key: 'peak', header: 'Peak context', className: 'num', headerClassName: 'num', cell: (p) => abbreviate(p.peak_median), sortAccessor: (p) => p.peak_median },
    { key: 'start', header: 'Session start', className: 'num', headerClassName: 'num', cell: (p) => p.start_mean == null ? '—' : abbreviate(p.start_mean), sortAccessor: (p) => p.start_mean },
    { key: 'cache', header: 'Cache read', className: 'num', headerClassName: 'num', cell: (p) => <span style={cacheStatus(cacheRead(p)) === 'over' ? danger : undefined}>{pct(cacheRead(p))}</span>, sortAccessor: cacheRead },
    { key: 'ratio', header: 'Uncached in : out', className: 'num', headerClassName: 'num', cell: (p) => <span style={ratioStatus(uncachedRatio(p)) === 'over' ? danger : undefined}>{ratio(uncachedRatio(p))}</span>, sortAccessor: uncachedRatio },
    { key: 'misses', header: 'Cache misses / session', className: 'num', headerClassName: 'num', cell: (p) => formatDecimal(p.misses / p.sessions, 1), sortAccessor: (p) => p.misses / p.sessions },
    { key: 'compactions', header: 'Compactions', className: 'num', headerClassName: 'num', cell: (p) => formatInt(p.compactions), sortAccessor: (p) => p.compactions },
    { key: 'resumed', header: 'Resumed after 8 h', className: 'num', headerClassName: 'num', cell: (p) => pct(p.resumed / p.sessions), sortAccessor: (p) => p.resumed / p.sessions },
  ];
  return <>{head}
    <p className="report-source-note">{periodLabel(window)} · {formatInt(org.sessions)} sessions of {formatInt(people.length)} people</p>
    <div className="metric-grid">
      <Metric icon="◎" label="Prompt cache read" value={pct(cacheRead(all))}>Share of input served from the cache, on models that report it · target ≥ 95%.</Metric>
      <Metric icon="⇄" label="Uncached input : output" value={ratio(uncachedRatio(all))}>Input not read from cache per output token · target ≤ 10 : 1.</Metric>
      <Metric icon="▸" label="Session start" value={startMean == null ? undefined : abbreviate(startMean)}>Mean input of a session's first call: system prompt, tools, skills and instructions.</Metric>
    </div>
    <div className="metric-grid">
      <Metric icon="↻" label="Compactions" value={formatInt(compactions)}>{formatDecimal(compactions / org.sessions * 100, 1)} per 100 sessions.</Metric>
      <Metric icon="✕" label="Cache misses" value={formatInt(misses)}>Large calls re-sent without the cache · {formatPercent(org.miss_away / Math.max(misses, 1), 0)} after over an hour away.</Metric>
      <Metric icon="⏸" label="Resumed after 8 h" value={pct(org.resumed / org.sessions)}>{formatInt(org.resumed)} sessions picked up again hours later, carrying their context.</Metric>
    </div>
    <div className="breakdown">
      <Panel title="Requests per session" subtitle="Many short sessions mean one per task; long ones carry unrelated work"><Bars rows={[
        { name: '1 to 5', value: org.r_1_5 }, { name: '6 to 20', value: org.r_6_20 }, { name: '21 to 50', value: org.r_21_50 },
        { name: '51 to 100', value: org.r_51_100 }, { name: '101 to 200', value: org.r_101_200 }, { name: 'Over 200', value: org.r_gt200 },
      ]} /></Panel>
      <Panel title="Peak context per session" subtitle="Largest input of any call in the session"><Bars color="purple" rows={[
        { name: 'Under 50K', value: org.p_lt50 }, { name: '50K to 100K', value: org.p_50_100 }, { name: '100K to 200K', value: org.p_100_200 },
        { name: '200K to 500K', value: org.p_200_500 }, { name: '500K or more', value: org.p_ge500 },
      ]} /></Panel>
    </div>
    <div className="breakdown">
      <Panel title="Session start" subtitle="Input of the first call, sessions started in the window"><Bars color="amber" rows={[
        { name: 'Under 10K', value: org.s_lt10 }, { name: '10K to 30K', value: org.s_10_30 }, { name: '30K to 60K', value: org.s_30_60 },
        { name: '60K to 100K', value: org.s_60_100 }, { name: '100K or more', value: org.s_ge100 },
      ]} /></Panel>
      <Panel title="Why the cache missed" subtitle="Time since the session's previous call, or a model change"><Bars color="cyan" rows={[
        { name: 'Under 5 minutes', value: org.miss_hot, title: 'Usually a sub-agent starting, or a changed prompt prefix' },
        { name: '5 to 60 minutes', value: org.miss_idle, title: 'The provider cache expired while idle' },
        { name: 'Over an hour', value: org.miss_away },
        { name: 'Model changed', value: org.miss_model },
      ]} /></Panel>
    </div>
    <Panel title="Context at compaction" subtitle="Context size just before each compaction" className="report-gap"><Bars color="purple" rows={[
      { name: 'Under 150K', value: org.c_lt150 }, { name: '150K to 300K', value: org.c_150_300 }, { name: '300K to 600K', value: org.c_300_600 }, { name: '600K or more', value: org.c_ge600 },
    ]} /></Panel>
    <Panel title={`People · ${formatInt(people.length)}`} subtitle="Medians per session; red is outside the console targets" className="report-gap">
      <DataTable<PatternPerson> columns={columns} rows={people} getRowId={(p) => p.user_id} defaultSort={{ key: 'sessions', dir: 'desc' }} pageSize={25} />
    </Panel>
    <details className="panel callout report-gap"><summary><b>How each measure is counted</b></summary><p>A session is the calls sharing one Langfuse session id; a coding tool's sub-agents share it with the main conversation. A <b>cache miss</b> is a call (not the session's first) over 20K input tokens that read less than half of it from the cache, on a model that reports cache use. A <b>compaction</b> is a drop of input under 60% of the previous call of the same model (over 50K) that none of the next five calls of that model recovers. <b>Resumed</b> sessions have a gap of 8 hours or more between two calls. <b>Session start</b> counts sessions whose first call falls after the window's first day. Requests are gateway calls, not user prompts.</p></details>
  </>;
}
