export const PLAN_WORK_END_JST = '19:00';
export function planDeadlineMs(p: {
  planDay?: string;
  dueAt?: string | null;
  expectedAt?: string | null;
}): number | undefined {
  for (const iso of [p.expectedAt, p.dueAt]) {
    if (!iso) continue;
    const ms = Date.parse(iso);
    if (!Number.isNaN(ms)) return ms;
  }
  if (p.planDay && /^\d{4}-\d{2}-\d{2}$/.test(p.planDay))
    return Date.parse(`${p.planDay}T${PLAN_WORK_END_JST}:00+09:00`);
  return undefined;
}
export type TaskDeadlineDecision = {
  closed: boolean;
  dueMs?: number;
};
export function isTaskPastDue(deadline: TaskDeadlineDecision, nowMs: number): boolean {
  if (deadline.closed) return false;
  return Number.isFinite(deadline.dueMs) && Number(deadline.dueMs) < nowMs;
}
