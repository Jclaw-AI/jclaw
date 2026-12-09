import {isArchivedTask, taskEffectiveDate, type Task} from './model';
import {mondayOf, shiftDays, todayYmdJst} from './plan';
export type TimeRange = 'today' | 'week' | 'month' | 'all';
export type MyTaskStatus = 'open' | 'pending' | 'done' | 'all';
export type MyTaskViewMode = 'sent' | 'received' | 'dept';
export function filterByTimeRange<T>(
  items: T[],
  range: TimeRange,
  getDate: (item: T) => string,
): T[] {
  if (range === 'all') return items;
  const today = todayYmdJst();
  if (range === 'today') return items.filter((item) => getDate(item) === today);
  if (range === 'week') {
    const monday = mondayOf(today);
    const sunday = shiftDays(monday, 6);
    return items.filter((item) => {
      const d = getDate(item);
      return d >= monday && d <= sunday;
    });
  }
  const ym = today.slice(0, 7);
  return items.filter((item) => String(getDate(item) || '').startsWith(ym));
}
const lower = (v: unknown): string =>
  (typeof v === 'string' ? v : v == null ? '' : String(v)).toLowerCase();
export function taskAssignees(tk: Task | null | undefined): string[] {
  const raw = (tk as any)?.assignees;
  if (!Array.isArray(raw)) return [];
  return raw.filter((a) => a != null && a !== '').map((a) => String(a));
}
export function planDateOf(tk: Task | null | undefined): string {
  const raw = (tk as any)?.plan_date;
  return typeof raw === 'string' ? raw : '';
}
export function uniqById<
  T extends {
    id?: unknown;
  },
>(items: T[]): T[] {
  const seen = new Set<string>();
  const out: T[] = [];
  for (const it of items) {
    if (!it) continue;
    const id = String(it.id ?? '');
    if (id && seen.has(id)) continue;
    if (id) seen.add(id);
    out.push(it);
  }
  return out;
}
export type MyTaskBucketsInput = {
  tasks: Task[];
  me: string;
  viewMode?: MyTaskViewMode;
  deptUsernames?: string[];
  timeRange: TimeRange;
  customDate?: string;
  actionableIds?: Set<string>;
  planPending?: Task[];
  subReviews?: Task[];
};
export type MyTaskBuckets = {
  scoped: Task[];
  open: Task[];
  pending: Task[];
  done: Task[];
  all: Task[];
};
export function buildMyTaskBuckets(input: MyTaskBucketsInput): MyTaskBuckets {
  const viewMode = input.viewMode || 'received';
  const meL = lower(input.me);
  const tasks = (Array.isArray(input.tasks) ? input.tasks : []).filter(
    (tk) => !!tk && typeof tk === 'object',
  );
  const deptSet = new Set((input.deptUsernames || []).map(lower).filter(Boolean));
  const inDept = (u?: unknown) => !!u && deptSet.has(lower(u));
  const actionable = input.actionableIds || new Set<string>();
  const mine = tasks.filter((tk) =>
    viewMode === 'dept'
      ? taskAssignees(tk).some(inDept) || inDept(tk.created_by)
      : viewMode === 'sent'
        ? lower(tk.created_by) === meL
        : taskAssignees(tk).some((a) => lower(a) === meL),
  );
  const getTaskDate = (tk: Task) => {
    try {
      return taskEffectiveDate(tk) || '';
    } catch {
      return '';
    }
  };
  const inRange = input.customDate
    ? mine.filter((tk) => getTaskDate(tk) === input.customDate)
    : filterByTimeRange(mine, input.timeRange, getTaskDate);
  const scoped = inRange.filter((tk) => tk.status !== 'cancelled');
  const isPending = (tk: Task) => tk.pending_request?.status === 'pending';
  const open = scoped.filter((tk) => (tk.status === 'open' || !tk.status) && !isPending(tk));
  const pendingBase = scoped.filter(isPending);
  const seenPending = new Set(pendingBase.map((tk) => String(tk.id)));
  const reviewable = tasks.filter(
    (tk) =>
      tk.status !== 'cancelled' &&
      isPending(tk) &&
      actionable.has(String(tk.id)) &&
      !seenPending.has(String(tk.id)),
  );
  const planPending = (input.planPending || []).filter(Boolean);
  const subReviews = (input.subReviews || []).filter(Boolean);
  const pending = uniqById([...pendingBase, ...reviewable, ...planPending, ...subReviews]);
  const done = scoped.filter(isArchivedTask);
  const all = uniqById([...scoped, ...reviewable, ...planPending, ...subReviews]);
  return {scoped, open, pending, done, all};
}
export function pickMyTaskBucket(b: MyTaskBuckets, status: MyTaskStatus): Task[] {
  return status === 'open'
    ? b.open
    : status === 'pending'
      ? b.pending
      : status === 'done'
        ? b.done
        : b.all;
}
