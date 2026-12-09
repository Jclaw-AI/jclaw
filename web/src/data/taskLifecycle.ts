type LifecycleTask = {
  plan_kind?: unknown;
  estimate_hours?: unknown;
  plan_status?: string;
  started_at?: string | null;
  accepted_at?: string | null;
};
export function isPlanTask(t: LifecycleTask): boolean {
  return !!t.plan_kind || t.estimate_hours != null;
}
export function taskInProgress(t: LifecycleTask): boolean {
  if (isPlanTask(t)) return t.plan_status === 'approved';
  return !!(t.started_at || t.accepted_at);
}
export function taskAwaitingAccept(t: LifecycleTask): boolean {
  return !isPlanTask(t) && !t.started_at && !t.accepted_at;
}
