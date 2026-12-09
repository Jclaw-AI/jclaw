import type {SessionUser, ViewerRole} from '../shared/api/auth';
import {deriveRole} from '../shared/api/auth';
import {jstDayKey} from './dayClock';
import {isTaskPastDue, planDeadlineMs} from './taskDeadline';
export type {SessionUser, ViewerRole};
export {deriveRole};
export type Employee = {
  username: string;
  display_name?: string;
  department?: string;
  reports_to?: string;
  direct_reports?: string[];
  active?: boolean;
};
export type Scope = {
  mode: 'all' | 'team' | 'self';
  usernames: Set<string>;
};
function collectDownline(me: string, dir: Record<string, Employee>): string[] {
  const out = new Set<string>();
  const stack = [me];
  while (stack.length) {
    const cur = stack.pop()!;
    const forward = dir[cur]?.direct_reports || [];
    const backward = Object.keys(dir).filter((u) => dir[u].reports_to === cur);
    for (const u of [...forward, ...backward]) {
      if (!out.has(u) && u !== me) {
        out.add(u);
        stack.push(u);
      }
    }
  }
  return [...out];
}
function sameDept(me: string, dir: Record<string, Employee>): string[] {
  const dept = (dir[me]?.department || '').trim();
  if (!dept) return [];
  return Object.keys(dir).filter(
    (u) => (dir[u].department || '') === dept && dir[u].active !== false,
  );
}
export function buildScope(me: string, role: ViewerRole, dir: Record<string, Employee>): Scope {
  if (role === 'boss') {
    return {mode: 'all', usernames: new Set(Object.keys(dir))};
  }
  if (role === 'manager') {
    const set = new Set<string>([me, ...collectDownline(me, dir), ...sameDept(me, dir)]);
    return {mode: 'team', usernames: set};
  }
  return {mode: 'self', usernames: new Set([me])};
}
export type TaskStatus = 'open' | 'done' | 'cancelled';
export type ProgressState = 'normal' | 'delayed' | 'blocked';
export type PendingReqType = 'reschedule' | 'transfer' | 'delay' | 'block' | 'cancel';
export type TaskPendingRequest = {
  type: PendingReqType;
  requested_by: string;
  requested_at?: string;
  reason?: string;
  note?: string;
  target_date?: string;
  target_assignee?: string;
  plan_date?: string;
  estimate_hours?: number;
  capacity_warning?: string | boolean;
  status: 'pending' | 'approved' | 'rejected';
  request_id?: string;
  reviewed_at?: string;
  reviewed_by?: string;
  review_note?: string;
};
export type TaskFile = {
  id?: string;
  file_id?: string;
  name?: string;
  url?: string;
  mime?: string;
};
export type TaskTransition = {
  ts?: string;
  actor?: string;
  action?: string;
  from_status?: string;
  to_status?: string;
  note?: string;
};
export type Task = {
  workbench_goal?: import('./workbenchGoal').WorkbenchGoal;
  workbench_task?: import('./workbenchTask').WorkbenchTask | null;
  workbench_refs?: import('./workbenchTask').WorkbenchRefs | null;
  id: string;
  message: string;
  details?: string;
  status?: TaskStatus;
  assignees?: string[];
  created_by?: string;
  viewer_actions?: import('./taskViewerActions').TaskViewerActions;
  accepted_at?: string;
  accepted_by?: string;
  started_at?: string;
  started_by?: string;
  created_at?: string;
  progress_state?: ProgressState;
  progress_state_note?: string;
  progress_expected_at?: string;
  pending_request?: TaskPendingRequest | null;
  completed_at?: string;
  completion_note?: string;
  completion_files?: TaskFile[];
  attachments?: TaskFile[];
  supervision_started_at?: string;
  supervised_by?: string;
  due_at?: string;
  priority?: string;
  plan_kind?: string;
  plan_status?: string;
  quadrant?: string;
  estimate_hours?: number;
  deliverable_expected?: string;
  deliverable_type?: 'note' | 'link' | 'file' | 'data';
  plan_date?: string;
  plan_source?: string;
  value_level?: string;
  series_id?: string;
  continues_from?: string;
  actual_hours?: number;
  settled_at?: string;
  rolled_over?: boolean;
  slot_start?: string;
  slot_end?: string;
  slot_overflow?: boolean;
  transitions?: TaskTransition[];
  repeat_rule?: string;
  recurring?: boolean;
  recur_kind?: string;
  recurrence?: string;
  recur_template_id?: string;
  recur_active?: boolean;
  recur_stopped_at?: string | null;
  recur_next_at?: string | null;
  recur_rule_label?: string;
  recur_days?: number[];
  recur_state?: string;
  display_slot_label?: string;
  generated_by?: string;
  planner_generated_at?: string;
  parent_id?: string;
  root_id?: string;
  is_parent?: boolean;
  is_project?: boolean;
  supervisor_rating?: number;
  supervisor_rating_note?: string;
  supervisor_rated_at?: string;
  supervisor_rated_by?: string;
  deleted_at?: string;
  deleted_by?: string;
};
export function taskEffectiveDue(t: Task): {
  iso: string;
  expected: boolean;
} | null {
  if ((t.progress_state === 'delayed' || t.progress_state === 'blocked') && t.progress_expected_at)
    return {iso: t.progress_expected_at, expected: true};
  if (t.due_at) return {iso: t.due_at, expected: false};
  if (t.slot_end) return {iso: t.slot_end, expected: false};
  return null;
}
export function taskIsOverdue(t: Task, nowMs = Date.now()): boolean {
  const closed = t.status === 'done' || t.status === 'cancelled';
  const isPlan = !!t.plan_kind || t.estimate_hours != null;
  if (isPlan) {
    let planDay = '';
    if (t.plan_date) {
      const ms = Date.parse(t.plan_date);
      planDay = /^\d{4}-\d{2}-\d{2}$/.test(t.plan_date)
        ? t.plan_date
        : Number.isNaN(ms)
          ? ''
          : jstDayKey(ms);
    }
    const expectedAt =
      t.progress_state === 'delayed' || t.progress_state === 'blocked'
        ? t.progress_expected_at
        : undefined;
    return isTaskPastDue(
      {closed, dueMs: planDeadlineMs({planDay, dueAt: t.due_at, expectedAt})},
      nowMs,
    );
  }
  const eff = taskEffectiveDue(t);
  const dueMs = eff ? Date.parse(eff.iso) : undefined;
  return isTaskPastDue({closed, dueMs}, nowMs);
}
export function isoLocalDate(iso?: string | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso).slice(0, 10);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}
export function isoLocalMonthDayHm(iso?: string | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso).slice(5, 16).replace('T', ' ');
  const p = (n: number) => String(n).padStart(2, '0');
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}
export function taskEffectiveDate(t: Task): string {
  const isPlan = !!t.plan_kind || t.estimate_hours != null;
  if (isPlan) {
    const planDay =
      (t.progress_state === 'delayed' || t.progress_state === 'blocked') && t.progress_expected_at
        ? t.progress_expected_at
        : t.plan_date || '';
    if (planDay) return isoLocalDate(planDay);
  }
  const raw = t.slot_start || t.due_at || t.created_at || '';
  return isoLocalDate(raw);
}
export function taskScheduleLabel(t: Task): string {
  void t;
  return '';
}
export function taskDispatchTime(t: Task): string | undefined {
  if (t.slot_start && (t.generated_by || t.planner_generated_at)) return t.slot_start;
  return t.created_at;
}
export function workflowTag(t: Task): {
  label: string;
  fg: string;
  bg: string;
} {
  if (t.status === 'done')
    return t.rolled_over
      ? {label: '阶段完成', fg: '#b45309', bg: 'rgba(245,158,11,.14)'}
      : {label: '已完成', fg: '#15803d', bg: 'rgba(22,163,74,.12)'};
  if (t.status === 'cancelled') return {label: '已取消', fg: '#9f1239', bg: 'rgba(244,63,94,.12)'};
  const pr = t.pending_request;
  if (pr?.status === 'pending') {
    const m: Record<string, string> = {
      reschedule: '待审·改期',
      transfer: '待审·转派',
      delay: '待审·延期',
      block: '待审·卡住',
      cancel: '待审·取消',
    };
    return {label: m[String(pr.type || '')] || '待审', fg: '#b45309', bg: 'rgba(245,158,11,.14)'};
  }
  if (pr?.status === 'rejected') return {label: '已退回', fg: '#b91c1c', bg: 'rgba(239,68,68,.12)'};
  const isPlan = !!t.plan_kind || t.estimate_hours != null;
  if (isPlan) {
    if (t.plan_status === 'plan_pending')
      return {label: '待审', fg: '#b45309', bg: 'rgba(245,158,11,.14)'};
    if (t.plan_status === 'returned')
      return {label: '已退回', fg: '#b91c1c', bg: 'rgba(239,68,68,.12)'};
    if (t.plan_status === 'approved')
      return {label: '进行中', fg: '#1d4ed8', bg: 'rgba(37,99,235,.12)'};
  }
  if (t.started_at && t.progress_state === 'delayed')
    return {label: '进行中·延期', fg: '#b45309', bg: 'rgba(245,158,11,.14)'};
  if (t.started_at && t.progress_state === 'blocked')
    return {label: '进行中·卡住', fg: '#b91c1c', bg: 'rgba(239,68,68,.12)'};
  if (t.started_at) return {label: '进行中', fg: '#1d4ed8', bg: 'rgba(37,99,235,.12)'};
  if (t.accepted_at) return {label: '已接受', fg: '#3f3f46', bg: '#f1f1f4'};
  return {label: '待接受', fg: '#a1a1aa', bg: '#f1f1f4'};
}
export function taskStatusTag(
  t: Task,
  nowMs = Date.now(),
): {
  label: string;
  fg: string;
  bg: string;
} {
  const base = workflowTag(t);
  if (!taskIsOverdue(t, nowMs)) return base;
  const red = {fg: '#b91c1c', bg: 'rgba(239,68,68,.12)'};
  const label = String(base.label ?? '');
  if (label === '进行中' || label === '已接受' || label === '待接受')
    return {label: '逾期', ...red};
  if (label.startsWith('进行中·')) return {label: label.replace('进行中', '逾期'), ...red};
  return base;
}
export const TASK_TAG_LABEL_KEYS: Record<string, string> = {
  阶段完成: 'task.tag.stageDone',
  已完成: 'task.tag.done',
  已取消: 'task.tag.cancelled',
  已拒绝: 'task.tag.declined',
  待审: 'task.tag.pending',
  '待审·改期': 'task.tag.pendingReschedule',
  '待审·转派': 'task.tag.pendingTransfer',
  '待审·延期': 'task.tag.pendingDelay',
  '待审·卡住': 'task.tag.pendingBlock',
  '待审·取消': 'task.tag.pendingCancel',
  已退回: 'task.tag.returned',
  进行中: 'task.tag.inProgress',
  '进行中·延期': 'task.tag.inProgressDelayed',
  '进行中·卡住': 'task.tag.inProgressBlocked',
  已接受: 'task.tag.accepted',
  待接受: 'task.tag.toAccept',
  逾期: 'task.tag.overdue',
  '逾期·延期': 'task.tag.overdueDelayed',
  '逾期·卡住': 'task.tag.overdueBlocked',
};
export function taskTagText(label: string, tr: (key: string) => string): string {
  const key = TASK_TAG_LABEL_KEYS[String(label ?? '')];
  return key ? tr(key) : String(label ?? '');
}
export function isArchivedTask(t: Task): boolean {
  return t.status === 'done' || t.status === 'cancelled';
}
