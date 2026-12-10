// observability-targets.ts — the dashboard's chosen targets (user policy, not
// universal benchmarks). Each status is independent: a high cache share never
// cancels a high input/output ratio. Missing or undefined measurements get no
// status at all, never a pass or fail.

export type TargetStatus = 'ok' | 'over' | null;

/** Input/output ratio: acceptable at or below 10:1, red above. */
export function ratioStatus(ratio: number | null | undefined): TargetStatus {
  if (ratio == null || !Number.isFinite(ratio)) return null;
  return ratio > 10 ? 'over' : 'ok';
}

/** The cache-read share target. */
export const CACHE_TARGET = 0.95;

/** Cache-read share (0..1): acceptable at or above CACHE_TARGET, red below. */
export function cacheStatus(share: number | null | undefined): TargetStatus {
  if (share == null || !Number.isFinite(share)) return null;
  return share < CACHE_TARGET ? 'over' : 'ok';
}

/** Mean generation input (tokens): acceptable at or below 150K, red above. */
export function inputStatus(mean: number | null | undefined): TargetStatus {
  if (mean == null || !Number.isFinite(mean)) return null;
  return mean > 150_000 ? 'over' : 'ok';
}

/** Group a User-Agent runtime label by product (versions already stripped server-side). */
export function runtimeLabel(name: string): string {
  return ({ claude_code: 'Claude Code', opencode: 'OpenCode', codex: 'Codex', python_client: 'Python client', node_client: 'Node client', other: 'Other', unknown: 'Unknown' } as Record<string, string>)[name] ?? name;
}
