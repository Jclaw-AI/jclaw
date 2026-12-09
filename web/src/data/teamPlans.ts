export const TEAM_PLAN_USER_KEY = '*';
export const TEAM_PLAN_REFETCH_MS = 60000;
export function teamPlanQueryKey(weekOf: string): readonly ['plan-week', string, string] {
  return ['plan-week', weekOf, TEAM_PLAN_USER_KEY] as const;
}
export function teamPlanWeekPath(weekOf: string): string {
  return `/api/plan/week?week_of=${encodeURIComponent(weekOf)}&scope=all`;
}
function normUser(u: unknown): string {
  return String(u ?? '')
    .trim()
    .toLowerCase();
}
type OwnedItem = {
  owner?: unknown;
  status?: unknown;
};
export function splitTeamWeekItems<T extends OwnedItem>(
  items: readonly T[] | undefined,
  users: readonly string[],
): Map<string, T[]> {
  const out = new Map<string, T[]>();
  const index = new Map<string, string>();
  for (const u of users) {
    if (!u) continue;
    out.set(u, []);
    index.set(normUser(u), u);
  }
  for (const it of items || []) {
    if (String(it?.status ?? '').toLowerCase() === 'cancelled') continue;
    const key = index.get(normUser(it?.owner));
    if (key === undefined) continue;
    out.get(key)!.push(it);
  }
  return out;
}
type AggItem = OwnedItem & {
  estimate_hours?: unknown;
  quadrant?: unknown;
  plan_kind?: unknown;
  value_level?: unknown;
};
const QUADRANT_KEYS = ['core', 'growth', 'chore', 'explore'] as const;
export function aggregateWeekItems(items: readonly AggItem[]): {
  planned_hours: number;
  distribution: Record<
    (typeof QUADRANT_KEYS)[number],
    {
      count: number;
      hours: number;
    }
  >;
} {
  const distribution = {
    core: {count: 0, hours: 0},
    growth: {count: 0, hours: 0},
    chore: {count: 0, hours: 0},
    explore: {count: 0, hours: 0},
  };
  let planned = 0;
  for (const it of items) {
    if (String(it?.status ?? '').toLowerCase() === 'cancelled') continue;
    const h = Number(it?.estimate_hours) || 0;
    planned += h;
    let q = String(it?.quadrant ?? '');
    if (!(QUADRANT_KEYS as readonly string[]).includes(q)) {
      const high = it?.value_level === 'high';
      q = it?.plan_kind === 'initiative' ? (high ? 'growth' : 'explore') : high ? 'core' : 'chore';
    }
    const d = distribution[q as (typeof QUADRANT_KEYS)[number]];
    d.count += 1;
    d.hours += h;
  }
  const r1 = (n: number) => Math.round(n * 10) / 10;
  for (const k of QUADRANT_KEYS) distribution[k].hours = r1(distribution[k].hours);
  return {planned_hours: r1(planned), distribution};
}
