import {useInfiniteQuery} from '@tanstack/react-query';
import {listTaskPage} from '../shared/api/endpoints';
import {Task} from './model';
import {TASKS} from './seed';
import {adaptWorkbenchGoal} from './workbenchGoal';
import {adaptWorkbenchRefs, adaptWorkbenchTask} from './workbenchTask';
export function adaptTask(t: any): Task {
  const raw = t || {};
  const md = raw.metadata && typeof raw.metadata === 'object' ? raw.metadata : {};
  t = {
    ...md,
    ...raw,
    message: raw.message || raw.title || '',
    details: raw.details ?? raw.description,
    created_by: raw.created_by || raw.creator,
    assignees:
      Array.isArray(raw.assignees) && raw.assignees.length
        ? raw.assignees
        : Array.isArray(md.assignees)
          ? md.assignees
          : raw.assignee
            ? [raw.assignee]
            : [],
  };
  return {
    workbench_goal: adaptWorkbenchGoal(t.workbench_goal),
    workbench_task: adaptWorkbenchTask(t.workbench_task) ?? null,
    workbench_refs: adaptWorkbenchRefs(t.workbench_refs),
    id: String(t.id ?? ''),
    message: t.message || t.title || '',
    details: t.details,
    status: t.status as Task['status'],
    assignees: Array.isArray(t.assignees) ? t.assignees : [],
    created_by: t.created_by,
    viewer_actions:
      t.viewer_actions && typeof t.viewer_actions === 'object' ? t.viewer_actions : undefined,
    created_at: t.created_at,
    accepted_at: t.accepted_at,
    accepted_by: t.accepted_by,
    started_at: t.started_at,
    started_by: t.started_by,
    progress_state: t.progress_state,
    progress_state_note: t.progress_state_note,
    progress_expected_at: t.progress_expected_at,
    pending_request: t.pending_request
      ? {
          ...t.pending_request,
          reviewed_at: t.pending_request.reviewed_at,
          reviewed_by: t.pending_request.reviewed_by,
          review_note: t.pending_request.review_note,
        }
      : null,
    completed_at: t.completed_at,
    completion_note: t.completion_note,
    completion_files: Array.isArray(t.completion_files) ? t.completion_files : undefined,
    attachments: Array.isArray(t.attachments)
      ? t.attachments
      : Array.isArray(t.metadata?.attachments)
        ? t.metadata.attachments
        : undefined,
    supervision_started_at: t.supervision_started_at,
    supervised_by: t.supervised_by,
    due_at: t.due_at,
    priority: t.priority,
    repeat_rule: t.repeat_rule,
    recurring: t.recurring,
    recur_kind: t.recur_kind,
    recurrence: t.recurrence,
    recur_template_id: t.recur_template_id,
    recur_active: typeof t.recur_active === 'boolean' ? t.recur_active : undefined,
    recur_stopped_at: typeof t.recur_stopped_at === 'string' ? t.recur_stopped_at : null,
    recur_next_at: typeof t.recur_next_at === 'string' ? t.recur_next_at : null,
    recur_rule_label: typeof t.recur_rule_label === 'string' ? t.recur_rule_label : undefined,
    recur_days: Array.isArray(t.recur_days)
      ? t.recur_days.filter((d: unknown) => typeof d === 'number')
      : undefined,
    recur_state: typeof t.recur_state === 'string' ? t.recur_state : undefined,
    display_slot_label: t.display_slot_label,
    generated_by: t.generated_by,
    planner_generated_at: t.planner_generated_at,
    parent_id: t.parent_id,
    root_id: t.root_id,
    is_parent: t.is_parent,
    is_project: t.is_project,
    deleted_at: t.deleted_at,
    deleted_by: t.deleted_by,
    plan_kind: t.plan_kind,
    plan_status: t.plan_status,
    quadrant: t.quadrant,
    estimate_hours:
      typeof t.estimate_hours === 'number'
        ? t.estimate_hours
        : t.estimate_hours
          ? Number(t.estimate_hours)
          : undefined,
    deliverable_expected: t.deliverable_expected,
    deliverable_type: t.deliverable_type,
    plan_date: t.plan_date,
    plan_source: t.source,
    value_level: t.value_level,
    transitions: Array.isArray(t.transitions)
      ? t.transitions
      : Array.isArray(t.metadata?.transitions)
        ? t.metadata.transitions
        : undefined,
    series_id: t.series_id ?? t.metadata?.series_id,
    continues_from: t.continues_from ?? t.metadata?.continues_from,
    actual_hours:
      typeof t.actual_hours === 'number'
        ? t.actual_hours
        : typeof t.metadata?.actual_hours === 'number'
          ? t.metadata.actual_hours
          : undefined,
    settled_at: t.settled_at ?? t.metadata?.settled_at,
    rolled_over: (() => {
      const v = t.rolled_over ?? t.metadata?.rolled_over;
      return v === true || v === 'true' || v === 1;
    })(),
    slot_start: t.slot_start ?? t.metadata?.slot_start,
    slot_end: t.slot_end ?? t.metadata?.slot_end,
    slot_overflow: (() => {
      const v = t.slot_overflow ?? t.metadata?.slot_overflow;
      return v === true || v === 'true' || v === 1;
    })(),
  };
}
type Live<T> = {
  data: T;
  live: boolean;
  loading: boolean;
  note?: string;
  error?: boolean;
  hasMore?: boolean;
  loadingMore?: boolean;
  loadMore?: () => void;
  refresh?: () => void;
};
function reasonFor(
  enabled: boolean,
  q: {
    isError: boolean;
    error: unknown;
    isLoading: boolean;
    data: any;
  },
  emptyKey: string,
): string | undefined {
  if (!enabled) return undefined;
  if (q.isLoading) return undefined;
  if (q.isError) {
    const status = (
      q.error as {
        status?: number;
      }
    )?.status;
    const msg = (
      q.error as {
        message?: string;
      }
    )?.message;
    return status ? `接口 ${status}` : msg ? `接口错误` : '网络错误';
  }
  if (!q.data?.[emptyKey]?.length) return '接口空';
  return undefined;
}
export function useLiveTasks(enabled: boolean, participants?: string[]): Live<Task[]> {
  const normalizedParticipants = participants?.map((v) => v.toLowerCase()).sort();
  const q = useInfiniteQuery({
    queryKey: ['tasks', 'page', normalizedParticipants?.join(',') || 'all'],
    initialPageParam: '' as string,
    queryFn: ({pageParam}) =>
      listTaskPage(
        {participants: normalizedParticipants, includeParents: true, limit: 50},
        pageParam,
      ),
    getNextPageParam: (last) => (last.has_more && last.next_cursor ? last.next_cursor : undefined),
    enabled,
    retry: 1,
    refetchInterval: enabled ? 60000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: true,
  });
  if (!enabled) return {data: TASKS, live: false, loading: false};
  if (q.isError && !q.data) {
    return {
      data: [],
      live: false,
      loading: q.isLoading,
      note: reasonFor(enabled, q as any, 'tasks'),
      error: true,
      refresh: () => q.refetch(),
    };
  }
  const byID = new Map<string, any>();
  for (const page of q.data?.pages ?? []) {
    for (const task of page.tasks ?? []) {
      const id = String((task as any)?.id || '');
      if (id && !byID.has(id)) byID.set(id, task);
    }
  }
  const visible = [...byID.values()].filter(
    (t) =>
      !t?.deleted_at &&
      !t?.deleted_by &&
      !t?.hard_deleted &&
      String(t?.deleted_mode || '') !== 'hard',
  );
  if (!visible.length && q.isLoading) return {data: [], live: true, loading: true};
  return {
    data: visible.map(adaptTask),
    live: true,
    loading: q.isLoading,
    hasMore: q.hasNextPage,
    loadingMore: q.isFetchingNextPage,
    loadMore: () => q.fetchNextPage(),
    refresh: () => q.refetch(),
  };
}
