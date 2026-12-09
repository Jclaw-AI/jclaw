export type WorkbenchGoal = {
  project_id: string;
  project_name: string;
  cycle_id: string;
  title: string;
  goal: string;
  criteria: string;
  start_at: string;
  due_at: string;
  url: string;
  version?: number;
  fetched_at?: string;
};
export function workbenchGoalKey(goal?: WorkbenchGoal | null): string {
  return goal ? JSON.stringify([goal.project_id, goal.cycle_id]) : '';
}
export function workbenchGoalRef(goal: WorkbenchGoal | null) {
  return goal ? {project_id: goal.project_id, cycle_id: goal.cycle_id} : null;
}
export function adaptWorkbenchGoal(value: unknown): WorkbenchGoal | undefined {
  if (!value || typeof value !== 'object') return undefined;
  const v = value as Record<string, unknown>;
  if (
    typeof v.project_id !== 'string' ||
    !v.project_id ||
    typeof v.cycle_id !== 'string' ||
    !v.cycle_id
  )
    return undefined;
  const text = (key: string) => (typeof v[key] === 'string' ? (v[key] as string) : '');
  return {
    project_id: v.project_id,
    cycle_id: v.cycle_id,
    project_name: text('project_name'),
    title: text('title'),
    goal: text('goal'),
    criteria: text('criteria'),
    start_at: text('start_at'),
    due_at: text('due_at'),
    url: text('url'),
  };
}
export function planItemWorkbenchGoal(raw: any): WorkbenchGoal | null {
  return adaptWorkbenchGoal(raw?.workbench_goal ?? raw?.metadata?.workbench_goal) ?? null;
}
export function workbenchGoalLink(goal: WorkbenchGoal): string | undefined {
  try {
    const url = new URL(goal.url);
    return url.protocol === 'https:' && !url.username && !url.password ? url.href : undefined;
  } catch {
    return undefined;
  }
}
