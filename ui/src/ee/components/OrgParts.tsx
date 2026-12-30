// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// OrgParts.tsx — what every Organization page shares: the header with the team
// and period pickers, and the bodies for a failed or too-wide read.
import type { ReactNode } from 'react';
import { RangePicker } from '@/components/analytics/RangePicker';
import { Unavailable } from '@/components/analytics/ReportParts';
import { EVIDENCE_LIMIT_NOTICE } from '@ee/hooks/use-evidence-reports';
import { formatLocalDateTime, formatShortDay } from '@/lib/format';
import { OrganizationError, useOrgTeam, useOrgTeams } from '@ee/hooks/use-organization';
import './organization.css';

/** The department filter: everyone, or one LiteLLM team people join through SSO. */
export function TeamPicker() {
  const team = useOrgTeam((s) => s.team);
  const setTeam = useOrgTeam((s) => s.setTeam);
  const teams = useOrgTeams().data ?? [];
  return <select className="team-picker" aria-label="Team" value={team} onChange={(e) => setTeam(e.target.value)}>
    <option value="">All teams</option>
    {teams.map((t) => <option key={t.name} value={t.name}>{t.name} · {t.members}</option>)}
  </select>;
}

/** The page header; `teams={false}` drops the team filter (a page that compares teams). */
export function OrgHead({ title, children, generatedAt, teams = true }: { title: string; children: ReactNode; generatedAt?: string; teams?: boolean }) {
  return <div className="head"><div><h1>{title}</h1><p>{children}</p>{generatedAt && <p className="report-source-note">Updated {formatLocalDateTime(generatedAt)}</p>}</div><div className="actions">{teams && <TeamPicker />}<RangePicker /></div></div>;
}

/** The body when the period is wider than the organization reads allow. */
export function OrgTooLong() {
  return <p className="report-source-note">{EVIDENCE_LIMIT_NOTICE}</p>;
}

/** The page body for a failed read: admins only, unknown team, or a retry. */
export function OrgUnavailable({ error, retry }: { error: unknown; retry: () => void }) {
  if (error instanceof OrganizationError && error.status === 403) return <Unavailable>This page is for platform admins.</Unavailable>;
  if (error instanceof OrganizationError && error.status === 400) return <Unavailable>This team or period cannot be read. Pick another team, or a period of at most 31 days.</Unavailable>;
  if (error instanceof OrganizationError && error.status === 503) return <Unavailable>Organization activity is not available: observability is not configured or its source is down. <button type="button" className="btn sm" onClick={retry}>Retry</button></Unavailable>;
  return <div role="alert" className="report-source-note">The organization view could not be loaded. <button type="button" className="btn sm" onClick={retry}>Retry</button></div>;
}

/** "Nov 11 to Dec 10" for a server window, whose end is the exclusive next midnight. */
export function periodLabel(win: { start: string; end: string }): string {
  return `${formatShortDay(win.start.slice(0, 10))} to ${formatShortDay(new Date(Date.parse(win.end) - 86_400_000).toISOString().slice(0, 10))}`;
}
