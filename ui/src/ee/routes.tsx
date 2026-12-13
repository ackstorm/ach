// SPDX-License-Identifier: LicenseRef-ACKstorm-EE
// routes.tsx — the Enterprise routes and navigation entries.
import type { RouteObject } from 'react-router';
import { Brain, CircleDollarSign, Code, Cpu, Gauge, GitBranch, Coins, KeySquare, LayoutDashboard, LayoutGrid, TrendingUp, Users, UsersRound, Wallet, Workflow, type LucideIcon } from 'lucide-react';
import { Traces } from './routes/Traces';
import { Coding } from './routes/Coding';
import { Cost } from './routes/Cost';
import { Performance } from './routes/Performance';
import { Runtime } from './routes/Runtime';
import { Reliability } from './routes/Reliability';
import { Workloads } from './routes/Workloads';
import { ContextSkills } from './routes/ContextSkills';
import { Overview } from './routes/Overview';
import { Adoption } from './routes/Adoption';
import { Members } from './routes/Members';
import { EnvironmentKeys } from './routes/EnvironmentKeys';
import { Usage } from './routes/Usage';
import { WorkPatterns } from './routes/WorkPatterns';
import { OrgOverview } from './routes/OrgOverview';
import { Teams } from './routes/Teams';
import { Budgets } from './routes/Budgets';

// The landing page with Enterprise on: the core Overview plus the generation evidence.
export const EeOverview = Overview;

export const eeRoutes: RouteObject[] = [
  { path: 'analytics/traces', element: <Traces /> },
  { path: 'analytics/coding', element: <Coding /> },
  { path: 'analytics/cost', element: <Cost /> },
  { path: 'analytics/performance', element: <Performance /> },
  { path: 'analytics/runtime', element: <Runtime /> },
  { path: 'analytics/reliability', element: <Reliability /> },
  { path: 'analytics/workloads', element: <Workloads /> },
  { path: 'analytics/context', element: <ContextSkills /> },
  { path: 'organization', element: <OrgOverview /> },
  { path: 'organization/adoption', element: <Adoption /> },
  { path: 'organization/members', element: <Members /> },
  { path: 'organization/teams', element: <Teams /> },
  { path: 'organization/environment-keys', element: <EnvironmentKeys /> },
  { path: 'organization/usage', element: <Usage /> },
  { path: 'organization/patterns', element: <WorkPatterns /> },
  { path: 'organization/budgets', element: <Budgets /> },
];

// The Analytics children (alphabetical), then Traces.
export const eeNav: { to: string; label: string; Icon: LucideIcon }[] = [
  { to: '/analytics/coding', label: 'Coding tools', Icon: Code },
  { to: '/analytics/cost', label: 'Cost', Icon: CircleDollarSign },
  { to: '/analytics/performance', label: 'Performance', Icon: Gauge },
  { to: '/analytics/runtime', label: 'Runtime', Icon: Cpu },
  { to: '/analytics/context', label: 'Skills & context', Icon: Brain },
  { to: '/analytics/workloads', label: 'Workloads', Icon: LayoutGrid },
  { to: '/analytics/traces', label: 'Traces', Icon: GitBranch },
];

// The Organization section, shown to admins only: the Analytics children, then Budgets beside the group.
export const eeBudgetsNav = { to: '/organization/budgets', label: 'Budgets', Icon: Wallet };
export const eeAdminNav: { to: string; label: string; Icon: LucideIcon }[] = [
  { to: '/organization', label: 'Overview', Icon: LayoutDashboard },
  { to: '/organization/adoption', label: 'Adoption', Icon: TrendingUp },
  { to: '/organization/members', label: 'Members', Icon: Users },
  { to: '/organization/teams', label: 'Teams', Icon: UsersRound },
  { to: '/organization/environment-keys', label: 'Environment keys', Icon: KeySquare },
  { to: '/organization/usage', label: 'Usage', Icon: Coins },
  { to: '/organization/patterns', label: 'Work patterns', Icon: Workflow },
];

// The page title of every Enterprise route.
export const eeTitles: Record<string, string> = {
  ...Object.fromEntries([...eeNav, ...eeAdminNav, eeBudgetsNav].map((item) => [item.to, item.label])),
  // Reliability is out of the sidebar but stays served at its URL.
  '/analytics/reliability': 'Reliability',
};
