import {useMemo} from 'react';
import {
  isCancelledError,
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import {colors} from '../theme/tokens';
import {planItemWorkbenchGoal, type WorkbenchGoal} from './workbenchGoal';
import {
  planItemWorkbenchRefs,
  planItemWorkbenchTask,
  type WorkbenchRefs,
  type WorkbenchTask,
} from './workbenchTask';
import {jstDayKey} from './dayClock';
import {
  aggregateWeekItems,
  splitTeamWeekItems,
  TEAM_PLAN_REFETCH_MS,
  teamPlanQueryKey,
} from './teamPlans';
import {mondayOfCalendarWeek, shiftCalendarDay} from './calendarDay';
import {
  createPlanItem,
  deletePlanItem,
  getPlanPool,
  getPlanReview,
  getPlanRetro,
  getPlanWeek,
  getPlanWeekTeam,
  patchPlanItem,
  submitPlanWeek,
} from '../shared/api/endpoints';
export type PlanKind = 'routine' | 'initiative';
export type PlanValue = 'high' | 'normal';
export type PlanQuadrant = 'core' | 'growth' | 'chore' | 'explore';
export type PlanStatus = 'draft' | 'plan_pending' | 'approved' | 'returned';
export type DeliverableType = 'file' | 'link' | 'data' | 'note';
export type Recurrence = 'daily' | 'weekdays' | 'none';
export type PlanItem = {
  workbench_goal?: WorkbenchGoal | null;
  workbench_task?: WorkbenchTask | null;
  workbench_refs?: WorkbenchRefs | null;
  workbench_link_locked?: boolean;
  auto_approved?: string;
  workbench_link_locked_reason?: string;
  id: string;
  title: string;
  description?: string;
  status?: string;
  progress_state?: string;
  plan_kind?: PlanKind;
  value_level?: PlanValue;
  quadrant?: PlanQuadrant;
  estimate_hours?: number;
  source?: 'self' | 'assigned';
  week_of?: string;
  plan_status?: PlanStatus;
  deliverable_expected?: string;
  deliverable_type?: DeliverableType;
  recurrence?: Recurrence;
  due_at?: string;
  owner?: string;
  insert_reason?: string;
  plan_date?: string;
  created_at?: string;
  attachments?: Array<{
    file_id?: string;
    id?: string;
    name?: string;
    mime?: string;
    url?: string;
  }>;
  series_id?: string;
  continues_from?: string;
  actual_hours?: number;
  settled_at?: string;
  rolled_over?: boolean;
  slot_start?: string;
  slot_end?: string;
  slot_overflow?: boolean;
  day_order?: number;
  pool_origin?: string;
  department?: string;
};
export type PlanCapacity = {
  planned_hours: number;
  capacity_hours: number;
  over: boolean;
  working_days?: number;
};
export type PlanDist = Record<
  PlanQuadrant,
  {
    count: number;
    hours: number;
  }
>;
export type PlanDay = {
  date: string;
  weekday: string;
  is_holiday: boolean;
  holiday_name?: string;
};
export type WeekPlan = {
  ok?: boolean;
  user?: string;
  week_of?: string;
  items: PlanItem[];
  capacity?: PlanCapacity;
  distribution?: PlanDist;
  days?: PlanDay[];
  error?: string;
};
export const QUADRANTS: Record<
  PlanQuadrant,
  {
    label: string;
    color: string;
  }
> = {
  core: {label: '核心工作', color: '#2563eb'},
  growth: {label: '重点推进', color: '#16a34a'},
  chore: {label: '日常事务', color: '#6b7280'},
  explore: {label: '探索尝试', color: '#7c3aed'},
};
export const PLAN_KIND_LABEL: Record<PlanKind, string> = {
  routine: '例行事务',
  initiative: '计划事项',
};
export const PLAN_VALUE_LABEL: Record<PlanValue, string> = {high: '重点', normal: '普通'};
export const DELIVERABLE_LABEL: Record<DeliverableType, string> = {
  file: '文件',
  link: '链接',
  data: '数据',
  note: '纪要',
};
export const RECURRENCE_LABEL: Record<Recurrence, string> = {
  none: '不重复',
  weekdays: '工作日',
  daily: '每天',
};
export const PLAN_STATUS_LABEL: Record<PlanStatus, string> = {
  draft: '草稿',
  plan_pending: '待审',
  approved: '进行中',
  returned: '已退回',
};
export function deriveQuadrant(kind: PlanKind, value: PlanValue): PlanQuadrant {
  if (kind === 'initiative') return value === 'high' ? 'growth' : 'explore';
  return value === 'high' ? 'core' : 'chore';
}
export const DAILY_HOURS = 8;
export function weekCapacity(workingDays?: number): number {
  return (workingDays ?? 5) * DAILY_HOURS;
}
const WD_LOCALE: Record<string, string> = {
  'zh-CN': 'zh-CN',
  'zh-TW': 'zh-TW',
  'ja-JP': 'ja-JP',
  'en-US': 'en-US',
};
export function weekdayLabel(dateISO: string, locale: string): string {
  const p = (dateISO || '').slice(0, 10).split('-');
  if (p.length < 3) return '';
  try {
    return new Intl.DateTimeFormat(WD_LOCALE[locale] || 'zh-CN', {
      weekday: 'short',
      timeZone: 'UTC',
    }).format(new Date(Date.UTC(Number(p[0]), Number(p[1]) - 1, Number(p[2]))));
  } catch {
    return '';
  }
}
const pad2 = (n: number) => String(n).padStart(2, '0');
const ymdOf = (dt: Date) => `${dt.getFullYear()}-${pad2(dt.getMonth() + 1)}-${pad2(dt.getDate())}`;
function isoWeekStr(y: number, m1: number, d: number): string {
  const dt = new Date(Date.UTC(y, m1 - 1, d));
  const dayNum = (dt.getUTCDay() + 6) % 7;
  dt.setUTCDate(dt.getUTCDate() - dayNum + 3);
  const firstThu = new Date(Date.UTC(dt.getUTCFullYear(), 0, 4));
  const week =
    1 +
    Math.round(
      ((dt.getTime() - firstThu.getTime()) / 86400000 - 3 + ((firstThu.getUTCDay() + 6) % 7)) / 7,
    );
  return `${dt.getUTCFullYear()}-W${pad2(week)}`;
}
function jstToday(nowMs?: number): {
  y: number;
  m: number;
  d: number;
} {
  const fmt = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Tokyo',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  });
  const parts = fmt.formatToParts(nowMs ? new Date(nowMs) : new Date());
  const get = (t: string) => Number(parts.find((p) => p.type === t)?.value || '0');
  return {y: get('year'), m: get('month'), d: get('day')};
}
export function currentWeekOf(): string {
  const {y, m, d} = jstToday();
  return isoWeekStr(y, m, d);
}
export function todayYmdJst(): string {
  return jstDayKey();
}
export function jstDateOf(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Tokyo',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).format(d);
}
export function weekOfDate(ymd: string): string {
  const [y, m, d] = ymd.split('-').map(Number);
  return isoWeekStr(y, m, d);
}
export function mondayOf(ymd: string): string {
  return mondayOfCalendarWeek(ymd);
}
export function currentMonday(): string {
  const {y, m, d} = jstToday();
  return mondayOf(`${y}-${pad2(m)}-${pad2(d)}`);
}
export function shiftDays(ymd: string, n: number): string {
  return shiftCalendarDay(ymd, n);
}
function isoWeeksOfMonth(y: number, m1: number): string[] {
  const set = new Set<string>();
  const dim = new Date(y, m1, 0).getDate();
  for (let d = 1; d <= dim; d++) set.add(isoWeekStr(y, m1, d));
  return Array.from(set);
}
export async function loadMonthPlan(qc: QueryClient, y: number, m1: number) {
  const weeks = isoWeeksOfMonth(y, m1);
  const rs = await Promise.all(weeks.map((w) => fetchPlanWeekShared(qc, w)));
  const byDate: Record<
    string,
    {
      hours: number;
      count: number;
    }
  > = {};
  const holidays: Record<string, string> = {};
  for (const r of rs) {
    for (const it of r.items) {
      const d = (it.plan_date || '').slice(0, 10);
      if (!d) continue;
      const cur = byDate[d] || {hours: 0, count: 0};
      byDate[d] = {hours: cur.hours + (Number(it.estimate_hours) || 0), count: cur.count + 1};
    }
    for (const dd of r.days || []) if (dd.is_holiday) holidays[dd.date] = dd.holiday_name || '';
  }
  return {byDate, holidays, daily: DAILY_HOURS};
}
export function useMonthLoad(y: number, m1: number, enabled: boolean) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: ['plan-month', y, m1],
    enabled,
    queryFn: () => loadMonthPlan(qc, y, m1),
  });
}
export function normItem(raw: any): PlanItem {
  return {
    id: String(raw?.id ?? ''),
    title: raw?.title || raw?.message || '',
    description: raw?.description,
    status: raw?.status,
    progress_state: raw?.progress_state,
    plan_kind: raw?.plan_kind,
    value_level: raw?.value_level,
    quadrant: raw?.quadrant,
    estimate_hours:
      typeof raw?.estimate_hours === 'number'
        ? raw.estimate_hours
        : Number(raw?.estimate_hours) || 0,
    source: raw?.source,
    auto_approved: raw?.auto_approved ?? raw?.metadata?.auto_approved,
    week_of: raw?.week_of,
    plan_status: raw?.plan_status,
    deliverable_expected: raw?.deliverable_expected,
    deliverable_type: raw?.deliverable_type,
    recurrence: raw?.recurrence,
    due_at: raw?.due_at,
    owner: raw?.owner,
    insert_reason: raw?.insert_reason,
    plan_date: raw?.plan_date,
    created_at: raw?.created_at ?? raw?.metadata?.created_at,
    attachments: Array.isArray(raw?.attachments)
      ? raw.attachments
      : Array.isArray(raw?.metadata?.attachments)
        ? raw.metadata.attachments
        : undefined,
    series_id: raw?.series_id ?? raw?.metadata?.series_id,
    continues_from: raw?.continues_from ?? raw?.metadata?.continues_from,
    actual_hours:
      typeof raw?.actual_hours === 'number'
        ? raw.actual_hours
        : typeof raw?.metadata?.actual_hours === 'number'
          ? raw.metadata.actual_hours
          : undefined,
    settled_at: raw?.settled_at ?? raw?.metadata?.settled_at,
    rolled_over: (() => {
      const v = raw?.rolled_over ?? raw?.metadata?.rolled_over;
      return v === true || v === 'true' || v === 1;
    })(),
    slot_start: raw?.slot_start ?? raw?.metadata?.slot_start,
    slot_end: raw?.slot_end ?? raw?.metadata?.slot_end,
    slot_overflow: (() => {
      const v = raw?.slot_overflow ?? raw?.metadata?.slot_overflow;
      return v === true || v === 'true' || v === 1;
    })(),
    day_order: (() => {
      const v = raw?.day_order ?? raw?.metadata?.day_order;
      const n = Number(v);
      return Number.isFinite(n) ? n : undefined;
    })(),
    pool_origin: raw?.pool_origin ?? raw?.metadata?.pool_origin,
    department: raw?.department ?? raw?.metadata?.department,
    workbench_goal: planItemWorkbenchGoal(raw),
    workbench_task: planItemWorkbenchTask(raw),
    workbench_refs: planItemWorkbenchRefs(raw),
    workbench_link_locked: raw?.workbench_link_locked === true || undefined,
    workbench_link_locked_reason:
      typeof raw?.workbench_link_locked_reason === 'string'
        ? raw.workbench_link_locked_reason
        : undefined,
  };
}
export type PlanPoolData = {
  items: PlanItem[];
  scope?: 'dept' | 'all';
  departments: string[];
  viewer_dept: string;
};
export function fetchPlanPool(): Promise<PlanPoolData> {
  return getPlanPool().then((d) => {
    if (d?.error && !Array.isArray(d.items)) throw new Error(String(d.error));
    return {
      items: (d.items || []).map(normItem),
      scope: d.scope,
      departments: Array.isArray(d.departments) ? d.departments.map(String).filter(Boolean) : [],
      viewer_dept: d.viewer_dept ? String(d.viewer_dept) : '',
    };
  });
}
export function slotLabel(it: {slot_start?: string; slot_end?: string}): string {
  void it;
  return '';
}
export function normWeek(raw: any): WeekPlan {
  return {
    ok: raw?.ok,
    user: raw?.user,
    week_of: raw?.week_of,
    items: Array.isArray(raw?.items) ? raw.items.map(normItem) : [],
    capacity: raw?.capacity,
    distribution: raw?.distribution,
    days: Array.isArray(raw?.days) ? raw.days : undefined,
    error: raw?.error,
  };
}
export function planWeekQueryKey(weekOf: string, user?: string) {
  return ['plan-week', weekOf, user || 'me'] as const;
}
function fetchPlanWeek(weekOf: string, user?: string): Promise<WeekPlan> {
  return getPlanWeek(weekOf, user).then(normWeek);
}
function fetchPlanWeekShared(qc: QueryClient, weekOf: string): Promise<WeekPlan> {
  return qc
    .fetchQuery({queryKey: planWeekQueryKey(weekOf), queryFn: () => fetchPlanWeek(weekOf)})
    .catch((error) => {
      if (isCancelledError(error)) return fetchPlanWeek(weekOf);
      throw error;
    });
}
export function useWeekPlan(
  weekOf: string,
  enabled: boolean,
  user?: string,
  opts?: {
    poll?: boolean;
  },
) {
  const q = useQuery({
    queryKey: planWeekQueryKey(weekOf, user),
    queryFn: () => fetchPlanWeek(weekOf, user),
    enabled,
    refetchInterval: enabled && opts?.poll !== false ? 30000 : false,
    refetchOnWindowFocus: true,
    placeholderData: (prev: any) => prev,
  });
  return q;
}
export function usePlanReview(weekOf: string, enabled: boolean) {
  return useQuery({
    queryKey: ['plan-review', weekOf],
    queryFn: () => getPlanReview(weekOf) as Promise<any>,
    enabled,
    refetchInterval: enabled ? 30000 : false,
    refetchOnWindowFocus: true,
    placeholderData: (prev: any) => prev,
  });
}
export type RetroComp = {
  done: number;
  total: number;
  done_hours: number;
  planned_hours: number;
};
export type RetroDeliverable = {
  task_id: string;
  title: string;
  quadrant?: PlanQuadrant;
  estimate_hours?: number;
  deliverable_type?: DeliverableType;
  deliverable_expected?: string;
  done: boolean;
  completion_note?: string;
};
export type RetroData = {
  ok?: boolean;
  user?: string;
  week_of?: string;
  summary?: {
    completion_rate: number;
    done: number;
    total: number;
    done_hours: number;
    planned_hours: number;
  };
  composition?: Record<PlanQuadrant, RetroComp>;
  deliverables?: RetroDeliverable[];
  error?: string;
};
function useTeamWeekQuery(weekOf: string, on: boolean, poll: boolean) {
  return useQuery({
    queryKey: teamPlanQueryKey(weekOf),
    queryFn: () =>
      getPlanWeekTeam(weekOf).then((raw) => {
        if (raw?.error && !Array.isArray((raw as any).items)) throw new Error(String(raw.error));
        return normWeek(raw);
      }),
    enabled: on,
    refetchInterval: on && poll ? TEAM_PLAN_REFETCH_MS : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: true,
    placeholderData: (prev: any) => prev,
  });
}
export function useTeamMemberPlan(weekOf: string, user: string, enabled: boolean) {
  const q = useTeamWeekQuery(weekOf, enabled && !!user, false);
  const items = useMemo(
    () => splitTeamWeekItems(q.data?.items, [user]).get(user) || [],
    [q.data, user],
  );
  return {
    data: q.data ? ({ok: q.data.ok, user, week_of: q.data.week_of, items} as WeekPlan) : undefined,
    isLoading: q.isLoading,
  };
}
export function useTeamPlans(weekOf: string, users: string[], enabled: boolean) {
  const on = enabled && users.length > 0;
  const q = useTeamWeekQuery(weekOf, on, true);
  const usersKey = users.join('\n');
  return useMemo(() => {
    const byUser = splitTeamWeekItems(q.data?.items, users);
    return users.map((u) => {
      const items = byUser.get(u) || [];
      const agg = aggregateWeekItems(items);
      return {
        data: q.data
          ? ({
              ok: q.data.ok,
              user: u,
              week_of: q.data.week_of,
              items,
              capacity: {planned_hours: agg.planned_hours} as PlanCapacity,
              distribution: agg.distribution,
            } as WeekPlan)
          : undefined,
        dataUpdatedAt: q.dataUpdatedAt,
        isLoading: q.isLoading,
        isFetching: q.isFetching,
        isError: q.isError,
        error: q.error,
        isPlaceholderData: q.isPlaceholderData,
      };
    });
  }, [
    q.data,
    q.dataUpdatedAt,
    q.isLoading,
    q.isFetching,
    q.isError,
    q.error,
    q.isPlaceholderData,
    usersKey,
  ]);
}
export function usePlanRetro(weekOf: string, enabled: boolean, user?: string) {
  return useQuery({
    queryKey: ['plan-retro', weekOf, user || 'me'],
    queryFn: () => getPlanRetro(weekOf, user) as Promise<RetroData>,
    enabled,
  });
}
export type PlanDispKey =
  'cancelled' | 'stage_done' | 'done' | 'todo' | 'pending' | 'returned' | 'draft';
export function planDispStatus(it: {
  status?: string;
  rolled_over?: boolean;
  plan_status?: string;
}): PlanDispKey {
  if (it.status === 'cancelled') return 'cancelled';
  if (it.status === 'done') return it.rolled_over ? 'stage_done' : 'done';
  if (it.plan_status === 'approved') return 'todo';
  if (it.plan_status === 'plan_pending') return 'pending';
  if (it.plan_status === 'returned') return 'returned';
  return 'draft';
}
export const PLAN_DISP_META: Record<
  PlanDispKey,
  {
    key: string;
    color: string;
  }
> = {
  cancelled: {key: 'plan.disp.cancelled', color: colors.muted},
  stage_done: {key: 'plan.disp.stageDone', color: colors.orange},
  done: {key: 'plan.disp.done', color: colors.green},
  todo: {key: 'plan.disp.todo', color: colors.blue},
  pending: {key: 'plan.disp.pending', color: colors.orange},
  returned: {key: 'plan.disp.returned', color: colors.red},
  draft: {key: 'plan.disp.draft', color: colors.muted},
};
export function usePlanMutations(weekOf: string, user?: string) {
  const qc = useQueryClient();
  const inval = () => {
    qc.invalidateQueries({queryKey: ['plan-week', weekOf, user || 'me']});
    qc.invalidateQueries({queryKey: ['plan-review', weekOf]});
    qc.invalidateQueries({queryKey: ['tasks']});
    qc.invalidateQueries({queryKey: ['plan-month']});
  };
  const create = useMutation({
    mutationFn: (body: Record<string, unknown>) => createPlanItem(body),
    onSuccess: inval,
  });
  const patch = useMutation({
    mutationFn: ({id, body}: {id: string; body: Record<string, unknown>}) =>
      patchPlanItem(id, body),
    onSuccess: inval,
  });
  const remove = useMutation({mutationFn: (id: string) => deletePlanItem(id), onSuccess: inval});
  const submit = useMutation({mutationFn: () => submitPlanWeek(weekOf), onSuccess: inval});
  return {create, patch, remove, submit, inval};
}
