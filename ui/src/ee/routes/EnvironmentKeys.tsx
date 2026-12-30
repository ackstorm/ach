// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// EnvironmentKeys.tsx — admins only: the period's traffic through
// Environment keys (agents, automations, CI), one row per Environment.
import { Panel, SkelPanel, Unavailable } from '@/components/analytics/ReportParts';
import { DataTable, type DataTableColumn } from '@/components/ui/data-table';
import { abbreviate, formatInt, formatLocalDate } from '@/lib/format';
import { cacheShare, useOrganization, type OrgAgent } from '@ee/hooks/use-organization';
import { OrgHead, OrgTooLong, OrgUnavailable, periodLabel } from '@ee/components/OrgParts';
import { useEvidenceWindow } from '@ee/hooks/use-evidence-reports';
import { cache, cost, tokens } from './Members';

export function EnvironmentKeys() {
  const query = useOrganization();
  const { tooLong } = useEvidenceWindow();
  const head = (at?: string) => <OrgHead title="Environment keys" generatedAt={at}>Traffic of Environment keys in the period, by Environment: agents, automations and CI jobs, apart from people's own use.</OrgHead>;
  if (tooLong) return <>{head()}<OrgTooLong /></>;
  if (query.isPending) return <>{head()}<SkelPanel title="Environments" /></>;
  if (query.isError || !query.data) return <>{head()}<OrgUnavailable error={query.error} retry={() => void query.refetch()} /></>;
  const d = query.data;
  const columns: DataTableColumn<OrgAgent>[] = [
    { key: 'env', header: 'Environment', cell: (a) => a.environment ? <span className="mono">{a.environment}</span> : <span className="muted">Key not in ACH</span>, sortAccessor: (a) => a.environment },
    { key: 'keys', header: 'Keys', className: 'num', headerClassName: 'num', cell: (a) => a.keys, sortAccessor: (a) => a.keys },
    { key: 'owners', header: 'Owners', cell: (a) => <span className="muted">{a.owners.join(', ')}</span> },
    { key: 'last', header: 'Last active', cell: (a) => <span className="muted">{formatLocalDate(a.last_active)}</span>, sortAccessor: (a) => a.last_active },
    { key: 'sessions', header: 'Sessions', className: 'num', headerClassName: 'num', cell: (a) => formatInt(a.sessions), sortAccessor: (a) => a.sessions },
    { key: 'requests', header: 'Requests', className: 'num', headerClassName: 'num', cell: (a) => formatInt(a.requests), sortAccessor: (a) => a.requests },
    { key: 'tokens', header: 'Tokens', className: 'num', headerClassName: 'num', cell: (a) => abbreviate(tokens(a)), sortAccessor: (a) => tokens(a) },
    { key: 'cache', header: 'Cache read', className: 'num', headerClassName: 'num', cell: (a) => cache(a), sortAccessor: (a) => cacheShare(a) },
    { key: 'cost', header: 'Cost', className: 'num', headerClassName: 'num', cell: cost, sortAccessor: (a) => a.cost },
  ];
  return <>{head(d.generated_at)}
    <Panel title={`Environments · ${formatInt(d.agents.length)}`} subtitle={periodLabel(d.usage_window)}>
      {d.agents.length ? <DataTable<OrgAgent> columns={columns} rows={d.agents} getRowId={(a) => a.environment || '__unknown'} defaultSort={{ key: 'tokens', dir: 'desc' }} pageSize={25} /> : <Unavailable>No Environment-key traffic in this period.</Unavailable>}
    </Panel>
    <section className="panel callout report-gap"><b>How to read it</b><p>Each row sums every key of the Environment, revoked ones included, so a rotated key keeps its history. Key not in ACH groups traffic from Environment keys this installation no longer knows.</p></section>
  </>;
}
