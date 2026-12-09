import React, {useEffect, useLayoutEffect, useMemo, useRef, useState} from 'react';
import {
  ActivityIndicator,
  Alert,
  Image,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {WorkbenchGoalOnlyNote} from '../plan/WorkbenchGoalField';
import {
  adaptCandidatesFeed,
  automaticCompletionRefs,
  planItemWorkbenchRefs,
} from '../../data/workbenchTask';
import {WorkbenchLoopSection} from '../plan/WorkbenchLoopSection';
import {useI18n, t} from '../../i18n';
import {friendlyError} from '../../data/friendlyError';
import {useDynamicText} from '../../shared/i18n/dynamicText';
import {
  Task,
  TaskFile,
  taskDispatchTime,
  taskEffectiveDue,
  taskIsOverdue,
  taskScheduleLabel,
  taskStatusTag,
  taskTagText,
} from '../../data/model';
import {monthDay, recurRuleText, recurStatus, recurStoppedLocally} from '../../data/recurStatus';
import {
  DAILY_HOURS,
  PlanItem,
  shiftDays,
  todayYmdJst,
  useWeekPlan,
  weekdayLabel,
  weekOfDate,
} from '../../data/plan';
import {useMemberName} from '../../data/names';
import {Icon} from '../../components/Icon';
import {AutoGrowInput} from '../../components/AutoGrowInput';
import {DateTimeField} from '../../components/DateTimeField';
import {Avatar} from '../../components/Avatar';
import {Lightbox, LightboxItem, isImageAttachment} from '../../components/Lightbox';
import {AttachmentList} from '../../components/AttachmentList';
import {LinkifiedText} from '../../components/LinkifiedText';
import {useAttachments} from '../../data/attachments';
import {taskButtonPerms} from '../../data/taskViewerActions';
import {recordUi} from '../../shared/ui/recordUi';
import {
  approvePlanItem,
  getWorkbenchCandidates,
  getWorkbenchDailyId,
  getTaskById,
  patchPlanItem,
  stopRecurringTask,
  deleteTask,
  getPlanWorkload,
  listTaskComments,
  listTaskVoiceReminders,
  patchTask,
  postTaskComment,
  returnPlanItem,
  settlePlanContinue,
  taskAction,
} from '../../shared/api/endpoints';
import {
  completionSuccessDisposition,
  patchCompletedTaskCache,
  rollbackCompletedTaskCache,
  type OptimisticCompletion,
} from './taskCompletionCache';
import {
  captureCompletionDraft,
  clearCompletionDraft,
  completionTaskIsHidden,
  markCompletionDraftForRestore,
  takeRestorableCompletionDraft,
  type CompletionDraft,
  type CompletionDraftStore,
} from './completionDraft';
type TasksCacheShape = {
  total?: number;
  open?: number;
  done?: number;
  tasks?: Record<string, unknown>[];
};
const prType = (k: string): string =>
  (
    ({
      reschedule: t('task.prReschedule'),
      transfer: t('task.prTransfer'),
      delay: t('task.prDelay'),
      block: t('task.prBlock'),
      cancel: t('task.prCancel'),
    }) as Record<string, string>
  )[k] || k;
const priorityLabel = (k: string): string =>
  (
    ({
      low: t('task.priorityLow'),
      normal: t('task.priorityNormal'),
      high: t('task.priorityHigh'),
      urgent: t('task.priorityUrgent'),
    }) as Record<string, string>
  )[k] || k;
function fmt(ts?: string | null) {
  if (!ts) return '';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return ts.length > 16 ? ts.slice(0, 16).replace('T', ' ') : ts;
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}
const jstDate = (iso?: string | null) => {
  const f = fmt(iso);
  return f ? f.slice(0, 10) : '';
};
function toIso(v: string): string {
  const s = (v || '').trim();
  if (!s) return '';
  const d = new Date(s);
  return Number.isNaN(d.getTime()) ? s : d.toISOString();
}
type Cand = {
  id: string;
  name: string;
};
type Mode =
  | 'view'
  | 'receive'
  | 'progress'
  | 'complete'
  | 'reject'
  | 'edit'
  | 'decline'
  | 'delete'
  | 'requestCancel';
type TLEvent = {
  label: string;
  time?: string | null;
  desc?: string;
  cls: 'done' | 'future' | 'reject' | 'warn';
};
function computeTimeline(task: Task, nameOf: (u?: string) => string): TLEvent[] {
  const at = (u?: string) => (u ? `@${nameOf(u)}` : '');
  const ev: TLEvent[] = [];
  const isPlan = !!task.plan_kind || task.estimate_hours != null;
  if (!isPlan)
    ev.push({
      label: t('task.tlDispatch'),
      time: taskDispatchTime(task),
      desc: at(task.created_by),
      cls: 'done',
    });
  const pr = task.pending_request;
  if (pr) {
    const tl = prType(pr.type);
    const target =
      pr.target_date || pr.plan_date
        ? t('task.tlTargetDate', {
            date:
              (isPlan ? pr.plan_date || jstDate(pr.target_date) : fmt(pr.target_date)) +
              (isPlan && pr.estimate_hours != null ? ` · ${round1h(pr.estimate_hours)}H` : ''),
          })
        : pr.target_assignee
          ? t('task.tlTransferTo', {name: at(pr.target_assignee)})
          : '';
    ev.push({
      label: t('task.tlApply', {type: tl}),
      time: pr.requested_at,
      desc: [target, pr.reason ? t('task.tlReason', {reason: pr.reason}) : '']
        .filter(Boolean)
        .join('\n'),
      cls: pr.status === 'pending' ? 'warn' : 'done',
    });
    if (pr.status === 'approved' || pr.status === 'rejected') {
      const ok = pr.status === 'approved';
      ev.push({
        label: ok ? t('task.tlApproved', {type: tl}) : t('task.tlRejected', {type: tl}),
        time: pr.reviewed_at,
        desc: [
          pr.reviewed_by ? t('task.tlReviewer', {name: nameOf(pr.reviewed_by)}) : '',
          pr.review_note || '',
        ]
          .filter(Boolean)
          .join('\n'),
        cls: ok ? 'done' : 'reject',
      });
    }
  }
  if (task.supervision_started_at) {
    ev.push({
      label: t('task.tlSupervise'),
      time: task.supervision_started_at,
      desc: task.supervised_by ? t('task.tlSupervisor', {name: nameOf(task.supervised_by)}) : '',
      cls: 'warn',
    });
  }
  const psSfx =
    task.progress_state === 'delayed'
      ? '·' + t('task.prDelay')
      : task.progress_state === 'blocked'
        ? '·' + t('task.prBlock')
        : '';
  if (!isPlan) {
    if (task.accepted_at)
      ev.push({
        label: t('task.tlAccepted'),
        time: task.accepted_at,
        desc: at(task.accepted_by),
        cls: 'done',
      });
    else if (task.status !== 'done' && task.status !== 'cancelled')
      ev.push({label: t('task.tlPendingAccept'), cls: 'future'});
    if (task.started_at) {
      const eta = task.progress_expected_at
        ? t('task.tlExpectedDone', {time: fmt(task.progress_expected_at)})
        : '';
      ev.push({
        label: t('task.tlInProgress') + psSfx,
        time: task.started_at,
        desc: [at(task.started_by), task.progress_state_note || '', eta].filter(Boolean).join('\n'),
        cls: psSfx ? 'warn' : 'done',
      });
    } else if (task.status !== 'done' && task.status !== 'cancelled')
      ev.push({label: t('task.tlInProgress'), cls: 'future'});
  }
  if (task.status === 'done')
    ev.push({
      label: task.rolled_over ? t('task.tlRolledOver') : t('task.tlDone'),
      time: task.completed_at,
      desc: task.completion_note || '',
      cls: 'done',
    });
  else if (task.status === 'cancelled') ev.push({label: t('task.tlCancelled'), cls: 'reject'});
  else ev.push({label: t('task.tlComplete'), cls: 'future'});
  const PLAN_ACTIONS: Record<
    string,
    {
      key: string;
      cls: TLEvent['cls'];
    }
  > = {
    submit: {key: 'task.tlSubmit', cls: 'done'},
    approve: {key: 'task.tlApprove', cls: 'done'},
    approve_week: {key: 'task.tlApprove', cls: 'done'},
    return: {key: 'task.tlReturn', cls: 'reject'},
    insert: {key: 'task.tlInsert', cls: 'done'},
    edit_resubmit: {key: 'task.tlEditResubmit', cls: 'warn'},
  };
  for (const tr of task.transitions || []) {
    const m = PLAN_ACTIONS[String(tr.action || '')];
    if (!m) continue;
    ev.push({
      label: t(m.key),
      time: tr.ts || null,
      desc: [at(tr.actor), tr.note || ''].filter(Boolean).join('\n'),
      cls: m.cls,
    });
  }
  const dated = ev.filter((e) => e.time);
  const undated = ev.filter((e) => !e.time);
  dated.sort((a, b) => {
    const ta = Date.parse(String(a.time)),
      tb = Date.parse(String(b.time));
    if (Number.isNaN(ta) || Number.isNaN(tb))
      return String(a.time) < String(b.time) ? -1 : String(a.time) > String(b.time) ? 1 : 0;
    return ta - tb;
  });
  return [...dated, ...undated];
}
function taskAttachmentItem(f: TaskFile): LightboxItem {
  const url = f.url || (f.file_id ? '/api/resources/files/' + f.file_id : '');
  return {url, downloadUrl: url, name: f.name, mime: f.mime};
}
function mergeTaskIntoTasksCache(
  current: TasksCacheShape | undefined,
  taskId: string,
  nextTask: Record<string, unknown>,
): TasksCacheShape | undefined {
  if (!current?.tasks?.length) return current;
  let changed = false;
  const tasks = current.tasks.map((item) => {
    if (String(item?.id || '') !== taskId) return item;
    changed = true;
    return {...item, ...nextTask};
  });
  return changed ? {...current, tasks} : current;
}
const PLAN_HOURS = Array.from({length: 16}, (_, i) => (i + 1) * 0.5);
const round1h = (n: number) => Math.round((n || 0) * 10) / 10;
function nextWorkingDay(fromYmd: string): string {
  let d = shiftDays(fromYmd, 1);
  for (let i = 0; i < 14; i++) {
    const dow = new Date(d + 'T12:00:00').getDay();
    if (dow !== 0 && dow !== 6) return d;
    d = shiftDays(d, 1);
  }
  return d;
}
function PlanDayHours({
  date,
  hours,
  fallbackHours,
  excludeId,
  maxHours,
  onDate,
  onHours,
}: {
  date: string;
  hours: string;
  fallbackHours: number;
  excludeId?: string;
  maxHours?: number;
  onDate: (d: string) => void;
  onHours: (h: string) => void;
}) {
  const curH = hours || String(round1h(fallbackHours || 2));
  const wk = date ? weekOfDate(date) : '';
  const plan = useWeekPlan(wk, !!date);
  const items = ((plan.data as Record<string, unknown> | undefined)?.items as PlanItem[]) || [];
  const dayUsed = items
    .filter(
      (it) =>
        (it.plan_date || '').slice(0, 10) === date &&
        String(it.id || '') !== String(excludeId || ''),
    )
    .reduce((a, it) => a + (it.estimate_hours || 0), 0);
  const willBe = round1h(dayUsed + Number(curH || 0));
  const over = round1h(willBe - DAILY_HOURS);
  return (
    <View style={{gap: 8}}>
      <View style={{gap: 4}}>
        <Text style={styles.formLabel}>{t('task.planRescheduleDay')}</Text>
        <DateTimeField dateOnly value={date} onChange={onDate} />
      </View>
      <View style={{gap: 4}}>
        <Text style={styles.formLabel}>{t('task.planRescheduleHours')}</Text>
        <View style={styles.hoursWrap}>
          {PLAN_HOURS.map((h) => {
            const capped = maxHours != null && h > maxHours + 1e-9;
            return (
              <Pressable
                key={h}
                disabled={capped}
                style={[
                  styles.dayPill,
                  Number(curH) === h && styles.dayPillOn,
                  capped && {opacity: 0.35},
                ]}
                onPress={() => onHours(String(h))}
              >
                <Text style={[styles.dayPillTxt, Number(curH) === h && styles.dayPillTxtOn]}>
                  {h}H
                </Text>
              </Pressable>
            );
          })}
        </View>
        {date && !plan.isLoading ? (
          <Text style={[styles.capHint, over > 0 && styles.capOver]}>
            {t('task.planDayLoad', {used: round1h(dayUsed), cap: DAILY_HOURS})}
            {over > 0
              ? ' · ' + t('task.planDayOver', {h: round1h(Number(curH)), over})
              : ' · ' + t('task.planDayLeft', {left: round1h(Math.max(0, DAILY_HOURS - willBe))})}
          </Text>
        ) : null}
      </View>
    </View>
  );
}
export function TaskDetailModal({
  task,
  me = '',
  isBoss = false,
  isAdmin = false,
  isManager = false,
  transferCandidates = [],
  editCandidates = [],
  demo = false,
  onClose,
  onCompletionFailed,
  onEditPlan,
  initialMode,
}: {
  task?: Task;
  me?: string;
  isBoss?: boolean;
  isAdmin?: boolean;
  isManager?: boolean;
  transferCandidates?: Cand[];
  editCandidates?: Cand[];
  demo?: boolean;
  onClose: () => void;
  onCompletionFailed: (task: Task) => void;
  onEditPlan?: (t: Task) => void;
  initialMode?: 'complete';
}) {
  const {t, locale} = useI18n();
  const qc = useQueryClient();
  const [mode, setMode] = useState<Mode>('view');
  const translatedTitle = useDynamicText(task?.message || '', locale);
  const translatedDetails = useDynamicText(task?.details || '', locale);
  const [note, setNote] = useState('');
  const [delivValue, setDelivValue] = useState('');
  const [recvAction, setRecvAction] = useState<'accept' | 'reschedule' | 'transfer'>('accept');
  const [targetDate, setTargetDate] = useState('');
  const [targetAssignee, setTargetAssignee] = useState('');
  const [progState, setProgState] = useState<'delayed' | 'blocked'>('delayed');
  const [eta, setEta] = useState('');
  const [pHours, setPHours] = useState('');
  const [settleMode, setSettleMode] = useState<'done' | 'continue'>('done');
  const [actualHours, setActualHours] = useState('');
  const [continueDate, setContinueDate] = useState('');
  const [continueHours, setContinueHours] = useState('');
  const [allowRestDay, setAllowRestDay] = useState(false);
  const [settleErr, setSettleErr] = useState('');
  const [files, setFiles] = useState<TaskFile[]>([]);
  const [attBusy, setAttBusy] = useState(false);
  const [attErr, setAttErr] = useState('');
  const [lightbox, setLightbox] = useState<LightboxItem | null>(null);
  const [comment, setComment] = useState('');
  const [editTitle, setEditTitle] = useState('');
  const [editDetails, setEditDetails] = useState('');
  const [editDue, setEditDue] = useState('');
  const [editAssignees, setEditAssignees] = useState<string[]>([]);
  const [editRepeat, setEditRepeat] = useState<'none' | 'daily' | 'weekdays'>('none');
  const [editError, setEditError] = useState('');
  const [planRetOpen, setPlanRetOpen] = useState(false);
  const [planRetReason, setPlanRetReason] = useState('');
  const [ratingDraft, setRatingDraft] = useState<number>(0);
  const [ratingNoteDraft, setRatingNoteDraft] = useState('');
  const [ratingEditing, setRatingEditing] = useState(false);
  const [ratingError, setRatingError] = useState('');
  const completionRequestsRef = useRef(new Set<string>());
  const [pendingCompletionTaskIds, setPendingCompletionTaskIds] = useState<ReadonlySet<string>>(
    new Set(),
  );
  const [completionRestoreVersion, setCompletionRestoreVersion] = useState(0);
  const completionDraftsRef = useRef<CompletionDraftStore>({});
  const selectedTaskIdRef = useRef<string | undefined>(task?.id);
  selectedTaskIdRef.current = task?.id;
  const reset = () => {
    setMode('view');
    setNote('');
    setDelivValue('');
    setRecvAction('accept');
    setTargetDate('');
    setTargetAssignee('');
    setProgState('delayed');
    setEta('');
    setPHours('');
    setSettleMode('done');
    setActualHours('');
    setContinueDate('');
    setContinueHours('');
    setAllowRestDay(false);
    setSettleErr('');
    completeAtt.clear();
    setFiles([]);
    setAttBusy(false);
    setAttErr('');
    setComment('');
    cmtAtt.clear();
    setEditTitle('');
    setEditDetails('');
    setEditDue('');
    setEditAssignees([]);
    setEditRepeat('none');
    setEditError('');
    setRatingDraft(0);
    setRatingNoteDraft('');
    setRatingEditing(false);
    setRatingError('');
    setPlanRetOpen(false);
    setPlanRetReason('');
  };
  const act = useMutation({
    mutationFn: ({path, body}: {path: string; body?: Record<string, unknown>}) =>
      taskAction(task!.id, path, body || {}),
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['tasks']});
      reset();
      onClose();
    },
  });
  const completeTask = useMutation({
    mutationFn: async (variables: {
      taskId: string;
      body: Record<string, unknown>;
      target: Task;
    }) => {
      if (!demo && (variables.target.workbench_task || variables.target.workbench_goal)) {
        try {
          const owner = variables.target.assignees?.[0];
          const [raw, daily, latest] = await Promise.all([
            getWorkbenchCandidates(
              owner && owner !== me ? owner : undefined,
              variables.taskId,
              3000,
            ),
            getWorkbenchDailyId(variables.taskId, 3000),
            getTaskById(variables.taskId, 3000),
          ]);
          if (latest.task && daily.available) {
            const refs = automaticCompletionRefs(
              planItemWorkbenchRefs(latest.task),
              adaptCandidatesFeed(raw),
              daily.daily_item_id,
            );
            if (refs) await patchPlanItem(variables.taskId, {workbench_refs: refs}, 3000);
          }
        } catch {}
      }
      const result = await taskAction(variables.taskId, 'complete', variables.body);
      if (result?.error || result?.ok === false)
        throw new Error(result.error || t('task.settleFailed'));
      return result;
    },
    onMutate: async (variables) => {
      const originalTask = variables.target;
      await Promise.all([
        qc.cancelQueries({queryKey: ['tasks']}),
        qc.cancelQueries({queryKey: ['plan-week']}),
        qc.cancelQueries({queryKey: ['plan-month']}),
      ]);
      const candidates = [
        ...qc.getQueriesData({queryKey: ['tasks']}),
        ...qc.getQueriesData({queryKey: ['plan-week']}),
        ...qc.getQueriesData({queryKey: ['plan-month']}),
      ];
      const completion: OptimisticCompletion = {
        taskId: variables.taskId,
        completedAt: new Date().toISOString(),
        completedBy: me,
        completionNote: String(variables.body.completion_note || ''),
        completionFiles: Array.isArray(variables.body.files) ? variables.body.files : [],
        actualHours:
          typeof variables.body.actual_hours === 'number' ? variables.body.actual_hours : undefined,
      };
      const snapshots: {
        queryKey: (typeof candidates)[number][0];
        before: unknown;
        optimistic: unknown;
      }[] = [];
      for (const [queryKey, current] of candidates) {
        const next = patchCompletedTaskCache(current, completion);
        if (next === current) continue;
        snapshots.push({queryKey, before: current, optimistic: next});
        qc.setQueryData(queryKey, next);
      }
      return {snapshots, originalTask};
    },
    onError: (error, variables, context) => {
      for (const snapshot of context?.snapshots || []) {
        qc.setQueryData(snapshot.queryKey, (current) =>
          rollbackCompletedTaskCache(
            current,
            snapshot.before,
            snapshot.optimistic,
            variables.taskId,
          ),
        );
        void qc.invalidateQueries({queryKey: snapshot.queryKey, exact: true});
      }
      const originalTask = context?.originalTask || variables.target;
      completionDraftsRef.current = markCompletionDraftForRestore(
        completionDraftsRef.current,
        variables.taskId,
        friendlyError(error, t, 'task:settle'),
      );
      if (originalTask?.id === variables.taskId) onCompletionFailed(originalTask);
      setCompletionRestoreVersion((version) => version + 1);
      Alert.alert(t('task.settleFailed'), friendlyError(error, t, 'task:settle'));
    },
    onSuccess: (_result, variables, context) => {
      const disposition = completionSuccessDisposition(variables.taskId, selectedTaskIdRef.current);
      completionDraftsRef.current = clearCompletionDraft(
        completionDraftsRef.current,
        variables.taskId,
      );
      if (disposition === 'close') onClose();
      for (const snapshot of context?.snapshots || []) {
        void qc.invalidateQueries({queryKey: snapshot.queryKey, exact: true});
      }
      for (const [queryKey] of qc.getQueriesData({queryKey: ['tasks', 'stats']})) {
        void qc.invalidateQueries({queryKey, exact: true});
      }
      for (const prefix of [['plan-review'], ['plan-workload']] as const) {
        for (const [queryKey] of qc.getQueriesData({queryKey: prefix})) {
          void qc.invalidateQueries({queryKey, exact: true});
        }
      }
      void qc.invalidateQueries({queryKey: ['task-comments', variables.taskId], exact: true});
    },
    onSettled: (_result, _error, variables) => {
      completionRequestsRef.current.delete(variables.taskId);
      setPendingCompletionTaskIds((current) => {
        if (!current.has(variables.taskId)) return current;
        const next = new Set(current);
        next.delete(variables.taskId);
        return next;
      });
    },
  });
  const planReview = useMutation({
    mutationFn: (v: {approve: boolean; reason?: string}) =>
      v.approve ? approvePlanItem(task!.id) : returnPlanItem(task!.id, v.reason || ''),
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['tasks']});
      qc.invalidateQueries({queryKey: ['plan-week']});
      qc.invalidateQueries({queryKey: ['plan-review']});
      reset();
      onClose();
    },
  });
  const [stoppedLocal, setStoppedLocal] = useState<{
    id: string;
    date: string;
  } | null>(null);
  const [stopErr, setStopErr] = useState<{
    id: string;
    msg: string;
  } | null>(null);
  const stopRecur = useMutation({
    mutationFn: () => stopRecurringTask(task!.recur_template_id || task!.id),
    onSuccess: (res: any) => {
      if (res && res.error) {
        setStopErr({id: task!.id, msg: String(res.error)});
        return;
      }
      setStopErr(null);
      setStoppedLocal({id: task!.id, date: todayYmdJst()});
      qc.invalidateQueries({queryKey: ['tasks']});
      qc.invalidateQueries({queryKey: ['plan-week']});
      qc.invalidateQueries({queryKey: ['plan-pool']});
    },
    onError: (e: any) => setStopErr({id: task!.id, msg: e?.message || t('task.repeatStopFailed')}),
  });
  const settleContinue = useMutation({
    mutationFn: (body: {
      actual_hours?: number;
      phase_note?: string;
      continue_date: string;
      continue_hours: number;
      allow_rest_day?: boolean;
    }) => settlePlanContinue({id: task!.id, ...body}),
    onSuccess: (res) => {
      if (res && (res.ok === false || res.error)) {
        setSettleErr(
          res.rest_day
            ? res.reason || t('task.settleRestDay')
            : res.reason ||
                (res.error ? friendlyError(res.error, t, 'task:settle') : t('task.settleFailed')),
        );
        if (res.limit && typeof res.remaining_hours === 'number' && res.remaining_hours > 0) {
          setContinueHours(String(round1h(res.remaining_hours)));
        }
        return;
      }
      qc.invalidateQueries({queryKey: ['tasks']});
      qc.invalidateQueries({queryKey: ['plan']});
      reset();
      onClose();
    },
    onError: () => setSettleErr(t('task.settleFailed')),
  });
  const del = useMutation({
    mutationFn: () => deleteTask(task!.id),
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['tasks']});
      reset();
      onClose();
    },
  });
  const reqCancel = useMutation({
    mutationFn: (reason: string) => taskAction(task!.id, 'request-cancel', {reason: reason.trim()}),
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['tasks']});
      reset();
      onClose();
    },
  });
  const editMutation = useMutation({
    mutationFn: (body: Record<string, unknown>) => patchTask(task!.id, body),
    onSuccess: (result, body) => {
      const mergedTask = result?.task
        ? result.task
        : {
            id: task!.id,
            message: body.message,
            details: body.details,
            due_at: body.due_at,
            repeat_rule: body.repeat_rule,
            assignees: body.assignees,
          };
      qc.setQueryData<TasksCacheShape | undefined>(['tasks'], (current) =>
        mergeTaskIntoTasksCache(current, task!.id, mergedTask as Record<string, unknown>),
      );
      qc.invalidateQueries({queryKey: ['tasks']});
      reset();
      onClose();
    },
    onError: (error) => {
      setEditError(friendlyError(error, t, 'task:edit'));
    },
  });
  const rateMutation = useMutation({
    mutationFn: ({rating, note: noteText}: {rating: number; note: string}) =>
      taskAction(task!.id, 'rate', {rating, note: noteText}),
    onSuccess: (res: any) => {
      if (res && res.error) {
        setRatingError(String(res.error));
        return;
      }
      setRatingError('');
      setRatingEditing(false);
      qc.invalidateQueries({queryKey: ['tasks']});
    },
    onError: (err) => {
      setRatingError(friendlyError(err, t, 'task:rating'));
    },
  });
  const acceptStart = useMutation({
    mutationFn: async () => {
      await taskAction(task!.id, 'receive', {action: 'accept'});
      await taskAction(task!.id, 'start', {});
    },
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['tasks']});
      reset();
      onClose();
    },
  });
  const commentsQ = useQuery({
    queryKey: ['task-comments', task?.id],
    queryFn: () => listTaskComments(task!.id),
    enabled: !demo && !!task?.id,
    retry: 1,
  });
  const voiceRemindersQ = useQuery({
    queryKey: ['task-voice-reminders', task?.id],
    queryFn: () => listTaskVoiceReminders(task!.id),
    enabled: !demo && !!task?.id,
    retry: 1,
    refetchInterval: 10000,
  });
  const voiceReminders = voiceRemindersQ.data?.reminders || [];
  const seriesOwner = (task?.assignees || [])[0] || '';
  const isPlanTask = !!(task?.plan_kind || (task && task.estimate_hours != null));
  const workloadQ = useQuery({
    queryKey: ['plan-workload', seriesOwner, task?.series_id],
    queryFn: () => getPlanWorkload({user: seriesOwner}),
    enabled: !demo && isPlanTask && !!task?.series_id && !!seriesOwner,
    retry: 1,
  });
  const seriesStat = (
    (workloadQ.data?.series || []) as {
      series_id: string;
      total_actual_hours: number;
      chunks: number;
      first_date: string;
      last_date: string;
    }[]
  ).find((s) => s.series_id === task?.series_id);
  const cmtAtt = useAttachments('task');
  const completeAtt = useAttachments('task');
  const completionDraft = (): CompletionDraft => ({
    note,
    deliverableValue: delivValue,
    files: [...files],
    attachmentItems: [...completeAtt.items],
    attachmentUploads: [...completeAtt.uploads],
    attachmentError: completeAtt.err || attErr,
    settleMode,
    actualHours,
    continueDate,
    continueHours,
    allowRestDay,
    settleError: settleErr,
    plannedHours: pHours,
  });
  const applyCompletionDraft = (draft: CompletionDraft) => {
    setNote(draft.note);
    setDelivValue(draft.deliverableValue);
    setFiles([...draft.files]);
    completeAtt.restore({
      items: [...draft.attachmentItems],
      uploads: [...draft.attachmentUploads],
      error: draft.attachmentError,
    });
    setAttBusy(false);
    setAttErr(draft.attachmentError);
    setSettleMode(draft.settleMode);
    setActualHours(draft.actualHours);
    setContinueDate(draft.continueDate);
    setContinueHours(draft.continueHours);
    setAllowRestDay(draft.allowRestDay);
    setSettleErr(draft.settleError);
    setPHours(draft.plannedHours);
  };
  const submitComplete = (variables: {taskId: string; body: Record<string, unknown>}) => {
    if (
      !task ||
      task.id !== variables.taskId ||
      completionRequestsRef.current.has(variables.taskId)
    )
      return;
    completionRequestsRef.current.add(variables.taskId);
    completionDraftsRef.current = captureCompletionDraft(
      completionDraftsRef.current,
      variables.taskId,
      completionDraft(),
    );
    setPendingCompletionTaskIds((current) => new Set(current).add(variables.taskId));
    completeTask.mutate({...variables, target: task});
  };
  const postComment = useMutation({
    mutationFn: ({body, attachments}: {body: string; attachments?: Record<string, unknown>[]}) =>
      postTaskComment(task!.id, body, attachments),
    onSuccess: () => {
      setComment('');
      cmtAtt.clear();
      qc.invalidateQueries({queryKey: ['task-comments', task?.id]});
    },
  });
  const close = () => {
    reset();
    onClose();
  };
  const nameOf = useMemberName();
  const timeline = useMemo(() => (task ? computeTimeline(task, nameOf) : []), [task, nameOf]);
  useEffect(() => {
    setAttBusy(completeAtt.busy);
  }, [completeAtt.busy]);
  useEffect(() => {
    setAttErr(completeAtt.err || '');
  }, [completeAtt.err]);
  useEffect(() => {
    setFiles(
      completeAtt.items.map((item) => ({
        file_id: item.file_id,
        name: item.name,
        mime: item.mime,
        url: item.url,
      })),
    );
  }, [completeAtt.items]);
  useLayoutEffect(() => {
    reset();
    if (task?.id) {
      const restored = takeRestorableCompletionDraft(completionDraftsRef.current, task.id);
      if (restored.entry) {
        completionDraftsRef.current = restored.store;
        applyCompletionDraft(restored.entry.draft);
        setSettleErr(restored.entry.error || restored.entry.draft.settleError);
        setMode('complete');
        return;
      }
    }
    if (initialMode && task) setMode(initialMode);
  }, [task?.id, initialMode, completionRestoreVersion]);
  if (!task) return null;
  const completionPending = completionTaskIsHidden(pendingCompletionTaskIds, task.id);
  const wf = taskStatusTag(task);
  const pr = task.pending_request;
  const overdue = taskIsOverdue(task);
  const recur = recurStatus(
    stoppedLocal && stoppedLocal.id === task.id
      ? recurStoppedLocally(task, stoppedLocal.date)
      : task,
  );
  const slotLabel = taskScheduleLabel(task);
  const eff = taskEffectiveDue(task);
  const dueColor = !eff
    ? colors.muted
    : overdue
      ? '#b91c1c'
      : eff.expected
        ? '#b45309'
        : colors.brand;
  const isPlan = !!task.plan_kind || task.estimate_hours != null;
  const planEffDate = task.progress_expected_at
    ? jstDate(task.progress_expected_at)
    : task.plan_date || '';
  const planDueText = [
    planEffDate
      ? `${weekdayLabel(planEffDate, locale)} ${planEffDate.slice(5).replace('-', '/')}`
      : '',
    task.estimate_hours != null ? `${Math.round((task.estimate_hours || 0) * 10) / 10}H` : '',
  ]
    .filter(Boolean)
    .join(' · ');
  const perms = taskButtonPerms(task, {me, isBoss, isAdmin, isManager});
  const {isAssignee, isOwner} = perms;
  const prPending = pr?.status === 'pending';
  const prRejected = pr?.status === 'rejected';
  const actionableTaskIds = new Set<string>();
  const canReview = !demo && prPending && actionableTaskIds.has(task.id);
  const reqForm: Record<string, unknown> = {};
  const prHours =
    pr?.estimate_hours ?? (reqForm.estimate_hours != null ? Number(reqForm.estimate_hours) : null);
  const prPlanDate =
    pr?.plan_date || (typeof reqForm.plan_date === 'string' ? reqForm.plan_date : '');
  const accepted = !!task.accepted_at;
  const started = !!task.started_at;
  const open = task.status === 'open' || !task.status;
  const isPlanSubmitted = task.plan_status === 'plan_pending' || task.plan_status === 'returned';
  const canAccept =
    !demo && !isPlan && isAssignee && open && !accepted && !prPending && !isPlanSubmitted;
  const canStart =
    !demo &&
    !isPlan &&
    isAssignee &&
    open &&
    accepted &&
    !started &&
    !prPending &&
    !isPlanSubmitted;
  const inProgress =
    !demo &&
    !isPlan &&
    isAssignee &&
    open &&
    (accepted || started) &&
    !prPending &&
    !isPlanSubmitted;
  const canCompletePlan =
    !demo &&
    isPlan &&
    isAssignee &&
    open &&
    task.plan_status === 'approved' &&
    task.status !== 'done' &&
    !prPending &&
    !isPlanSubmitted;
  const canDismiss = !demo && isAssignee && prRejected && !isPlanSubmitted;
  const canEdit = !demo && perms.edit;
  const isPlanFormal =
    isPlan && (!!task.accepted_at || !!task.started_at || task.plan_status === 'approved');
  const canReviewPlan =
    !demo && isPlan && perms.manage && !isAssignee && task.plan_status === 'plan_pending';
  const canDelete = !demo && task.status !== 'cancelled' && perms.delete;
  const canRequestCancel = false;
  const hasRating =
    typeof task.supervisor_rating === 'number' &&
    task.supervisor_rating >= 1 &&
    task.supervisor_rating <= 5;
  const canRate = !demo && task.status === 'done' && perms.rate;
  const showRatingBox = false;
  const ratingFormOpen = canRate && (ratingEditing || !hasRating);
  const beginRatingEdit = () => {
    setRatingDraft(hasRating ? task.supervisor_rating || 0 : 0);
    setRatingNoteDraft(task.supervisor_rating_note || '');
    setRatingError('');
    setRatingEditing(true);
  };
  const submitRating = () => {
    if (ratingDraft < 1 || ratingDraft > 5) {
      setRatingError(t('task.rating.errorRange'));
      return;
    }
    rateMutation.mutate({rating: ratingDraft, note: ratingNoteDraft.trim()});
  };
  const openEdit = () => {
    setEditTitle(task.message || (task as any).title || '');
    setEditDetails(task.details || '');
    setEditDue(task.due_at ? String(task.due_at).slice(0, 10) : '');
    setEditAssignees([...(task.assignees || [])]);
    setEditRepeat(
      task.repeat_rule === 'daily' || task.repeat_rule === 'weekdays' ? task.repeat_rule : 'none',
    );
    setMode('edit');
  };
  const submitEdit = () => {
    setEditError('');
    const body: Record<string, unknown> = {
      message: editTitle.trim(),
      details: editDetails.trim(),
      assignees: editAssignees,
      due_at: editDue.trim() ? toIso(editDue.trim()) : null,
      repeat_rule: editRepeat === 'none' ? null : editRepeat,
    };
    editMutation.mutate(body);
  };
  const toggleEditAssignee = (id: string) => {
    setEditAssignees((list) =>
      list.includes(id) ? list.filter((item) => item !== id) : [...list, id],
    );
  };
  return (
    <>
      <Modal
        visible={!!task && !completionPending}
        transparent
        animationType="fade"
        onRequestClose={close}
      >
        <Pressable style={styles.backdrop} onPress={close}>
          <Pressable style={styles.sheet} onPress={(e) => (e as any).stopPropagation?.()}>
            <View style={styles.head}>
              <View style={[styles.tag, {backgroundColor: wf.bg}]}>
                <Text style={[styles.tagText, {color: wf.fg}]}>{taskTagText(wf.label, t)}</Text>
              </View>
              {recur.kind === 'legacy' ? (
                <View style={[styles.tag, {backgroundColor: 'rgba(37,99,235,.12)', marginLeft: 8}]}>
                  <Text style={[styles.tagText, {color: colors.blue}]}>
                    {t('task.repeatBadge')}
                  </Text>
                </View>
              ) : recur.kind === 'active' ? (
                <View style={[styles.tag, {backgroundColor: 'rgba(37,99,235,.12)', marginLeft: 8}]}>
                  <Text style={[styles.tagText, {color: colors.blue}]}>
                    {[
                      t('task.repeatActive'),
                      recur.rule ? recurRuleText(recur.rule, t) : '',
                      recur.nextAt ? t('task.repeatNext', {date: monthDay(recur.nextAt)}) : '',
                    ]
                      .filter(Boolean)
                      .join(' · ')}
                  </Text>
                </View>
              ) : recur.kind === 'stopped' ? (
                <View
                  style={[styles.tag, {backgroundColor: 'rgba(100,116,139,.14)', marginLeft: 8}]}
                >
                  <Text style={[styles.tagText, {color: colors.muted}]}>
                    {recur.stoppedAt
                      ? t('task.repeatStoppedAt', {date: monthDay(recur.stoppedAt)})
                      : t('task.repeatStoppedBadge')}
                  </Text>
                </View>
              ) : null}

              {(recur.kind === 'active' || recur.kind === 'legacy') &&
              !demo &&
              perms.stopRecurring ? (
                <Pressable
                  style={[styles.tag, {backgroundColor: 'rgba(239,68,68,.10)', marginLeft: 8}]}
                  disabled={stopRecur.isPending}
                  onPress={() => stopRecur.mutate()}
                >
                  <Text style={[styles.tagText, {color: colors.red}]}>
                    {stopRecur.isPending ? '…' : t('task.repeatStop')}
                  </Text>
                </Pressable>
              ) : null}
              <View style={{flex: 1}} />
              <Pressable onPress={close} hitSlop={8}>
                <Text style={styles.close}>✕</Text>
              </Pressable>
            </View>
            {stopErr && stopErr.id === task.id ? (
              <Text style={{color: colors.red, fontSize: 12, paddingHorizontal: 20, paddingTop: 6}}>
                {stopErr.msg}
              </Text>
            ) : stoppedLocal && stoppedLocal.id === task.id ? (
              <Text
                style={{color: colors.muted, fontSize: 12, paddingHorizontal: 20, paddingTop: 6}}
              >
                {t('task.repeatStopped')}
              </Text>
            ) : null}

            <ScrollView contentContainerStyle={styles.body}>
              <Text selectable style={styles.title}>
                {translatedTitle || t('task.noTitle')}
              </Text>
              <View
                style={[
                  styles.dueBar,
                  !eff
                    ? styles.dueBarNone
                    : overdue
                      ? styles.dueBarOver
                      : eff.expected
                        ? styles.dueBarExp
                        : styles.dueBarOk,
                ]}
              >
                <Icon name="clock" size={15} color={dueColor} />
                <Text style={[styles.dueBarLabel, {color: dueColor}]}>
                  {isPlan && planDueText
                    ? t('task.planArrange')
                    : eff?.expected
                      ? t('task.expectedDue')
                      : t('task.due')}
                </Text>
                <Text selectable style={[styles.dueBarTime, {color: dueColor}]}>
                  {isPlan && planDueText ? planDueText : eff ? fmt(eff.iso) : t('task.noDue')}
                </Text>
              </View>
              {task.details ? (
                <Text selectable style={styles.details}>
                  {translatedDetails}
                </Text>
              ) : null}

              {!task.workbench_task ? <WorkbenchGoalOnlyNote goal={task.workbench_goal} /> : null}

              {isPlanTask ? (
                <WorkbenchLoopSection
                  itemId={task.id}
                  seriesId={task.series_id}
                  targetUser={
                    (task.assignees || [])[0] && (task.assignees || [])[0] !== me
                      ? (task.assignees || [])[0]
                      : undefined
                  }
                  task={task.workbench_task}
                  goal={task.workbench_goal}
                  refs={task.workbench_refs}
                  demo={demo}
                  plan={{
                    title: task.message,
                    description: task.details,
                    deliverable: task.deliverable_expected,
                  }}
                />
              ) : null}
              {task.attachments?.length ? (
                <View style={styles.attachWrap}>
                  <Text style={styles.attachLabel}>{t('task.attachments')}</Text>
                  <View style={styles.attachGrid}>
                    {task.attachments.map((f, i) => {
                      const item = taskAttachmentItem(f);
                      return isImageAttachment(item) && item.url ? (
                        <Pressable key={f.file_id || f.id || i} onPress={() => setLightbox(item)}>
                          <Image
                            source={{uri: item.url}}
                            style={styles.attachThumb}
                            resizeMode="cover"
                          />
                        </Pressable>
                      ) : (
                        <Pressable
                          key={f.file_id || f.id || i}
                          style={styles.attachChip}
                          onPress={() => setLightbox(item)}
                        >
                          <Icon name="paperclip" size={13} color={colors.text2} />
                          <Text style={styles.attachChipText} numberOfLines={1}>
                            {f.name || t('task.attachment')}
                          </Text>
                        </Pressable>
                      );
                    })}
                  </View>
                </View>
              ) : null}

              <View style={styles.metaGrid}>
                <View style={styles.meta}>
                  <Text style={styles.metaK}>{t('task.assignee')}</Text>
                  <View style={{flexDirection: 'row', flexWrap: 'wrap', gap: 6}}>
                    {(task.assignees || []).length ? (
                      (task.assignees || []).map((u) => (
                        <View key={u} style={{flexDirection: 'row', alignItems: 'center', gap: 4}}>
                          <Avatar name={nameOf(u)} username={u} size={18} />
                          <Text selectable style={styles.metaV}>
                            {nameOf(u)}
                          </Text>
                        </View>
                      ))
                    ) : (
                      <Text selectable style={styles.metaV}>
                        {t('task.unassigned')}
                      </Text>
                    )}
                  </View>
                </View>
                <View style={styles.meta}>
                  <Text style={styles.metaK}>{t('task.dispatcher')}</Text>
                  {task.created_by ? (
                    <View style={{flexDirection: 'row', alignItems: 'center', gap: 4}}>
                      <Avatar name={nameOf(task.created_by)} username={task.created_by} size={18} />
                      <Text selectable style={styles.metaV}>
                        {nameOf(task.created_by)}
                      </Text>
                    </View>
                  ) : (
                    <Text selectable style={styles.metaV}>
                      —
                    </Text>
                  )}
                </View>
                {isPlan && task.quadrant ? (
                  <Meta k={t('task.priority')} v={t('plan.quad.' + task.quadrant)} />
                ) : task.priority ? (
                  <Meta k={t('task.priority')} v={priorityLabel(task.priority)} />
                ) : null}
                {slotLabel ? <Meta k={t('task.scheduleLabel')} v={slotLabel} /> : null}

                {isPlan && seriesStat && seriesStat.chunks >= 2 ? (
                  <Meta
                    k={t('task.seriesTotal')}
                    v={t('task.seriesTotalVal', {
                      h: round1h(seriesStat.total_actual_hours),
                      n: seriesStat.chunks,
                      from: (seriesStat.first_date || '').slice(5).replace('-', '/'),
                      to: (seriesStat.last_date || '').slice(5).replace('-', '/'),
                    })}
                  />
                ) : null}
              </View>

              {pr && prPending ? (
                <View style={[styles.noteBox, styles.prBox]}>
                  <Text selectable style={styles.prLabel}>
                    {t('task.pendingReview', {type: prType(pr.type)})}
                  </Text>
                  {pr.reason ? (
                    <Text selectable style={styles.noteText}>
                      {t('task.reasonLabel', {reason: pr.reason})}
                    </Text>
                  ) : null}
                  {pr.target_date || prPlanDate ? (
                    <Text selectable style={styles.noteText}>
                      {t('task.targetDateLabel', {
                        date:
                          (isPlan ? prPlanDate || jstDate(pr.target_date) : fmt(pr.target_date)) +
                          (isPlan && prHours != null ? ` · ${round1h(prHours)}H` : ''),
                      })}
                    </Text>
                  ) : null}
                  {pr.target_assignee ? (
                    <Text selectable style={styles.noteText}>
                      {t('task.transferToLabel', {name: '@' + nameOf(pr.target_assignee)})}
                    </Text>
                  ) : null}
                  {pr.capacity_warning ? (
                    <Text selectable style={styles.prCapWarn}>
                      ⚠{' '}
                      {typeof pr.capacity_warning === 'string'
                        ? pr.capacity_warning
                        : t('task.capacityOver')}
                    </Text>
                  ) : null}
                </View>
              ) : null}

              {showRatingBox ? (
                <View style={styles.ratingBox}>
                  <View style={styles.ratingHead}>
                    <Text style={styles.sectionLabel}>{t('task.rating.title')}</Text>
                    <Text style={styles.ratingPrivacy}>{t('task.rating.privacyHint')}</Text>
                  </View>
                  {ratingFormOpen ? (
                    <>
                      <View style={styles.starsRow}>
                        {[1, 2, 3, 4, 5].map((n) => (
                          <Pressable
                            key={n}
                            onPress={() => setRatingDraft(n)}
                            hitSlop={4}
                            style={styles.starHit}
                          >
                            <Text
                              style={[
                                styles.starGlyph,
                                n <= ratingDraft ? styles.starOn : styles.starOff,
                              ]}
                            >
                              {n <= ratingDraft ? '★' : '☆'}
                            </Text>
                          </Pressable>
                        ))}
                        <Text style={styles.ratingValue}>
                          {ratingDraft > 0 ? `${ratingDraft}/5` : t('task.rating.unselected')}
                        </Text>
                      </View>
                      <TextInput
                        style={styles.ratingNote}
                        placeholder={t('task.rating.notePlaceholder')}
                        placeholderTextColor={colors.muted}
                        multiline
                        maxLength={500}
                        value={ratingNoteDraft}
                        onChangeText={setRatingNoteDraft}
                      />
                      {ratingError ? <Text style={styles.ratingError}>{ratingError}</Text> : null}
                      <View style={styles.ratingActions}>
                        {hasRating ? (
                          <Pressable
                            style={styles.ghost}
                            onPress={() => {
                              setRatingEditing(false);
                              setRatingError('');
                            }}
                          >
                            <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                          </Pressable>
                        ) : null}
                        <Pressable
                          style={[
                            styles.primary,
                            (rateMutation.isPending || ratingDraft < 1) && {opacity: 0.5},
                          ]}
                          disabled={rateMutation.isPending || ratingDraft < 1}
                          onPress={submitRating}
                        >
                          <Text style={styles.primaryText}>{t('task.rating.submit')}</Text>
                        </Pressable>
                      </View>
                    </>
                  ) : hasRating ? (
                    <>
                      <View style={styles.starsRow}>
                        {[1, 2, 3, 4, 5].map((n) => (
                          <Text
                            key={n}
                            style={[
                              styles.starGlyph,
                              n <= (task.supervisor_rating || 0) ? styles.starOn : styles.starOff,
                            ]}
                          >
                            {n <= (task.supervisor_rating || 0) ? '★' : '☆'}
                          </Text>
                        ))}
                        <Text style={styles.ratingValue}>{`${task.supervisor_rating}/5`}</Text>
                      </View>
                      {task.supervisor_rating_note ? (
                        <Text selectable style={styles.noteText}>
                          {task.supervisor_rating_note}
                        </Text>
                      ) : null}
                      <Text style={styles.ratingMeta}>
                        {t('task.rating.ratedBy', {
                          name: task.supervisor_rated_by ? nameOf(task.supervisor_rated_by) : '—',
                          time: fmt(task.supervisor_rated_at),
                        })}
                      </Text>
                      {canRate ? (
                        <View style={styles.ratingActions}>
                          <Pressable style={styles.ghost} onPress={beginRatingEdit}>
                            <Text style={styles.ghostText}>{t('task.rating.editRating')}</Text>
                          </Pressable>
                        </View>
                      ) : null}
                    </>
                  ) : canRate ? (
                    <View style={styles.ratingActions}>
                      <Pressable style={styles.primary} onPress={beginRatingEdit}>
                        <Text style={styles.primaryText}>{t('task.rating.startRating')}</Text>
                      </Pressable>
                    </View>
                  ) : null}
                </View>
              ) : null}

              {task.completion_files?.length ? (
                <View style={styles.attachWrap}>
                  <Text style={styles.attachLabel}>{t('task.completionFiles')}</Text>
                  <AttachmentList items={task.completion_files} size={56} />
                </View>
              ) : null}

              {voiceReminders.length ? (
                <View style={styles.voiceSection}>
                  <View style={styles.voiceHead}>
                    <Icon name="phone" size={15} color={colors.green} />
                    <Text style={styles.sectionLabel}>{t('task.voice.title')}</Text>
                  </View>
                  {voiceReminders.map((reminder) => {
                    const statusColor = voiceReminderStatusColor(reminder.status);
                    return (
                      <View key={reminder.id} style={styles.voiceRow}>
                        <View style={[styles.voiceStatusDot, {backgroundColor: statusColor}]} />
                        <View style={styles.voiceContent}>
                          <View style={styles.voiceLine}>
                            <Text style={styles.voiceLabel}>
                              {t(`task.voice.trigger.${reminder.trigger_type}`)}
                            </Text>
                            <Text style={[styles.voiceStatus, {color: statusColor}]}>
                              {t(`task.voice.status.${reminder.status}`)}
                            </Text>
                          </View>
                          <Text style={styles.voiceMeta}>
                            {t('task.voice.meta', {
                              name: nameOf(reminder.target_username),
                              attempt: reminder.attempt,
                              time: fmt(reminder.updated_at || reminder.scheduled_at),
                            })}
                          </Text>
                          {reminder.outcome ? (
                            <Text style={styles.voiceOutcome}>
                              {t(`task.voice.outcome.${reminder.outcome}`)}
                            </Text>
                          ) : null}
                          {reminder.summary ? (
                            <Text selectable style={styles.voiceSummary}>
                              {reminder.summary}
                            </Text>
                          ) : null}
                        </View>
                      </View>
                    );
                  })}
                </View>
              ) : null}
              <Text style={styles.sectionLabel}>{t('task.timeline')}</Text>
              <View style={styles.timeline}>
                {timeline.map((it, i) => (
                  <View key={i} style={styles.tlRow}>
                    <View style={[styles.tlDot, styles[`dot_${it.cls}` as const]]} />
                    <View style={{flex: 1}}>
                      <View style={styles.tlTop}>
                        <Text
                          selectable
                          style={[styles.tlLabel, it.cls === 'future' && styles.tlFuture]}
                        >
                          {it.label}
                        </Text>
                        {it.time ? (
                          <Text selectable style={styles.tlTime}>
                            {fmt(it.time)}
                          </Text>
                        ) : null}
                      </View>
                      {it.desc ? (
                        <LinkifiedText style={styles.tlDesc}>{it.desc}</LinkifiedText>
                      ) : null}
                    </View>
                  </View>
                ))}
              </View>

              {!demo ? (
                <View style={styles.comments}>
                  <Text style={styles.cmtHead}>{t('task.comments')}</Text>
                  {(commentsQ.data?.comments || []).map((c: any, i: number) => (
                    <View key={i} style={styles.cmt}>
                      <View style={{flexDirection: 'row', alignItems: 'center', gap: 6}}>
                        <Avatar
                          name={c.author_display || c.author_username || t('task.anonymous')}
                          username={c.author_username}
                          size={22}
                        />
                        <Text selectable style={styles.cmtAuthor}>
                          {c.author_display || c.author_username || t('task.anonymous')}
                        </Text>
                        <Text selectable style={styles.cmtTime}>
                          {fmt(c.created_at)}
                        </Text>
                        {c.mm_sync_status === 'error' ? (
                          <Text style={styles.cmtErr}>{t('task.notSynced')}</Text>
                        ) : null}
                      </View>
                      <LinkifiedText style={styles.cmtBody}>{c.body}</LinkifiedText>
                      {Array.isArray(c.attachments) && c.attachments.length ? (
                        <AttachmentList items={c.attachments} size={56} />
                      ) : null}
                    </View>
                  ))}
                  {cmtAtt.displayItems.length ? (
                    <AttachmentList
                      items={cmtAtt.displayItems}
                      size={56}
                      onRemove={(a) => cmtAtt.remove(a.file_id || a.id || '')}
                    />
                  ) : null}
                  {cmtAtt.err ? <Text style={styles.cmtErr}>{cmtAtt.err}</Text> : null}
                  <View style={styles.cmtComposer}>
                    <Pressable
                      style={styles.cmtAttachBtn}
                      onPress={cmtAtt.add}
                      disabled={cmtAtt.busy}
                    >
                      <Icon
                        name="paperclip"
                        size={16}
                        color={cmtAtt.busy ? colors.brand : colors.text2}
                      />
                    </Pressable>
                    <AutoGrowInput
                      style={styles.cmtInput}
                      minHeight={38}
                      maxHeight={140}
                      placeholder={t('task.commentPlaceholder')}
                      placeholderTextColor={colors.muted}
                      value={comment}
                      onChangeText={setComment}
                    />
                    <Pressable
                      style={[
                        styles.cmtSend,
                        ((!comment.trim() && cmtAtt.items.length === 0) || cmtAtt.busy) && {
                          opacity: 0.4,
                        },
                      ]}
                      disabled={
                        (!comment.trim() && cmtAtt.items.length === 0) ||
                        cmtAtt.busy ||
                        postComment.isPending
                      }
                      onPress={() =>
                        postComment.mutate({
                          body: comment.trim(),
                          attachments: cmtAtt.items.length ? cmtAtt.items : undefined,
                        })
                      }
                    >
                      <Text style={styles.primaryText}>{t('chat.send')}</Text>
                    </Pressable>
                  </View>
                </View>
              ) : null}
            </ScrollView>

            {mode === 'view' &&
            (canReview ||
              canReviewPlan ||
              canAccept ||
              canStart ||
              inProgress ||
              canCompletePlan ||
              canDismiss ||
              canEdit ||
              canDelete ||
              canRequestCancel) ? (
              <View style={styles.foot}>
                {act.isPending || editMutation.isPending || planReview.isPending ? (
                  <ActivityIndicator color={colors.brand} />
                ) : null}
                {canReviewPlan ? (
                  planRetOpen ? (
                    <>
                      <TextInput
                        style={styles.planRetInput}
                        value={planRetReason}
                        onChangeText={setPlanRetReason}
                        placeholder={t('plan.returnReason')}
                        placeholderTextColor={colors.muted}
                        autoFocus
                      />
                      <Pressable
                        style={styles.ghost}
                        onPress={() => {
                          setPlanRetOpen(false);
                          setPlanRetReason('');
                        }}
                      >
                        <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                      </Pressable>
                      <Pressable
                        style={styles.primary}
                        disabled={planReview.isPending}
                        onPress={() =>
                          planReview.mutate({approve: false, reason: planRetReason.trim()})
                        }
                      >
                        <Text style={styles.primaryText}>{t('plan.return')}</Text>
                      </Pressable>
                    </>
                  ) : (
                    <>
                      <Pressable style={styles.ghost} onPress={() => setPlanRetOpen(true)}>
                        <Text style={[styles.ghostText, {color: colors.red}]}>
                          {t('plan.return')}
                        </Text>
                      </Pressable>
                      <Pressable
                        style={styles.primary}
                        disabled={planReview.isPending}
                        onPress={() => planReview.mutate({approve: true})}
                      >
                        <Text style={styles.primaryText}>{t('plan.approve')}</Text>
                      </Pressable>
                    </>
                  )
                ) : null}
                {canEdit ? (
                  <Pressable
                    style={styles.ghost}
                    onPress={() => (isPlan && onEditPlan ? onEditPlan(task) : openEdit())}
                  >
                    <Text style={styles.ghostText}>{t('task.edit')}</Text>
                  </Pressable>
                ) : null}
                {canDelete ? (
                  <Pressable
                    style={[styles.ghost, del.isPending && {opacity: 0.5}]}
                    disabled={del.isPending}
                    onPress={() => del.mutate()}
                  >
                    <Text style={[styles.ghostText, {color: colors.red}]}>
                      {del.isPending ? '…' : t('task.delete')}
                    </Text>
                  </Pressable>
                ) : null}
                {canRequestCancel ? (
                  <Pressable style={styles.ghost} onPress={() => setMode('requestCancel')}>
                    <Text style={[styles.ghostText, {color: colors.red}]}>
                      {t('task.requestCancel')}
                    </Text>
                  </Pressable>
                ) : null}
                {canReview ? (
                  <>
                    <Pressable style={styles.ghost} onPress={() => setMode('reject')}>
                      <Text style={styles.ghostText}>{t('task.return')}</Text>
                    </Pressable>
                    <Pressable
                      style={styles.primary}
                      onPress={() =>
                        act.mutate({path: 'approve-request', body: {note: t('task.approve')}})
                      }
                    >
                      <Text style={styles.primaryText}>{t('task.approve')}</Text>
                    </Pressable>
                  </>
                ) : null}
                {canDismiss ? (
                  <Pressable style={styles.primary} onPress={() => acceptStart.mutate()}>
                    <Text style={styles.primaryText}>{t('task.acceptStart')}</Text>
                  </Pressable>
                ) : null}
                {canAccept ? (
                  <>
                    <Pressable
                      style={[styles.ghost, {marginLeft: 'auto'}]}
                      onPress={() => setMode('decline')}
                    >
                      <Text style={styles.ghostText}>{t('task.decline')}</Text>
                    </Pressable>
                    <Pressable style={styles.ghost} onPress={() => setMode('receive')}>
                      <Text style={styles.ghostText}>{t('task.rescheduleTransfer')}</Text>
                    </Pressable>
                    <Pressable
                      style={[styles.primary, acceptStart.isPending && {opacity: 0.5}]}
                      disabled={acceptStart.isPending}
                      onPress={() => acceptStart.mutate()}
                    >
                      <Text style={styles.primaryText}>{t('task.receiveStart')}</Text>
                    </Pressable>
                  </>
                ) : null}
                {canStart ? (
                  <Pressable
                    style={[styles.primary, {marginLeft: 'auto'}]}
                    onPress={() => act.mutate({path: 'start'})}
                  >
                    <Text style={styles.primaryText}>{t('task.start')}</Text>
                  </Pressable>
                ) : null}
                {inProgress ? (
                  <>
                    {task.progress_state === 'delayed' || task.progress_state === 'blocked' ? (
                      <Pressable
                        style={[styles.ghost, {marginLeft: 'auto'}]}
                        onPress={() => act.mutate({path: 'progress', body: {state: 'normal'}})}
                      >
                        <Text style={styles.ghostText}>{t('task.resumeNormal')}</Text>
                      </Pressable>
                    ) : null}
                    <Pressable
                      style={[
                        styles.ghost,
                        task.progress_state !== 'delayed' &&
                          task.progress_state !== 'blocked' && {marginLeft: 'auto'},
                      ]}
                      onPress={() => setMode('progress')}
                    >
                      <Text style={styles.ghostText}>{t('task.reportProgress')}</Text>
                    </Pressable>
                    <Pressable style={styles.primary} onPress={() => setMode('complete')}>
                      <Text style={styles.primaryText}>{t('task.complete')}</Text>
                    </Pressable>
                  </>
                ) : null}

                {canCompletePlan ? (
                  <Pressable
                    style={[styles.primary, {marginLeft: 'auto'}]}
                    onPress={() => setMode('complete')}
                  >
                    <Text style={styles.primaryText}>{t('task.settleToday')}</Text>
                  </Pressable>
                ) : null}
              </View>
            ) : null}

            {mode === 'receive' ? (
              <View style={styles.formFoot}>
                <View style={styles.segRow}>
                  {(['accept', 'reschedule', 'transfer'] as const).map((a) => (
                    <Pressable
                      key={a}
                      style={[styles.seg, recvAction === a && styles.segOn]}
                      onPress={() => setRecvAction(a)}
                    >
                      <Text style={[styles.segText, recvAction === a && styles.segTextOn]}>
                        {a === 'accept'
                          ? t('task.receive')
                          : a === 'reschedule'
                            ? t('task.applyReschedule')
                            : t('task.applyTransfer')}
                      </Text>
                    </Pressable>
                  ))}
                </View>
                {recvAction === 'reschedule' ? (
                  isPlan ? (
                    <PlanDayHours
                      date={targetDate}
                      hours={pHours}
                      fallbackHours={task.estimate_hours || 2}
                      excludeId={task.id}
                      onDate={setTargetDate}
                      onHours={setPHours}
                    />
                  ) : (
                    <View style={{gap: 4}}>
                      <Text style={styles.formLabel}>{t('task.newDueTime')}</Text>
                      <DateTimeField value={targetDate} onChange={setTargetDate} />
                    </View>
                  )
                ) : null}
                {recvAction === 'transfer' ? (
                  <ScrollView
                    horizontal
                    style={styles.candRow}
                    showsHorizontalScrollIndicator={false}
                  >
                    {transferCandidates.map((c) => (
                      <Pressable
                        key={c.id}
                        style={[styles.cand, targetAssignee === c.id && styles.candOn]}
                        onPress={() => setTargetAssignee(c.id)}
                      >
                        <Text
                          style={[styles.candText, targetAssignee === c.id && styles.candTextOn]}
                        >
                          {c.name}
                        </Text>
                      </Pressable>
                    ))}
                  </ScrollView>
                ) : null}
                {recvAction !== 'accept' ? (
                  <TextInput
                    style={styles.formInput}
                    placeholder={t('task.reasonMin5')}
                    placeholderTextColor={colors.muted}
                    value={note}
                    onChangeText={setNote}
                  />
                ) : null}
                <View style={styles.formBtns}>
                  <Pressable style={styles.ghost} onPress={reset}>
                    <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                  </Pressable>
                  <Pressable
                    style={[
                      styles.primary,
                      !receiveValid(recvAction, note, targetDate, targetAssignee) && {opacity: 0.4},
                    ]}
                    disabled={!receiveValid(recvAction, note, targetDate, targetAssignee)}
                    onPress={() =>
                      recvAction === 'accept'
                        ? acceptStart.mutate()
                        : act.mutate({
                            path: 'receive',
                            body:
                              recvAction === 'reschedule'
                                ? isPlan
                                  ? {
                                      action: 'reschedule',
                                      plan_date: targetDate,
                                      estimate_hours:
                                        pHours || String(round1h(task.estimate_hours || 0)),
                                      target_date: targetDate ? targetDate + 'T19:00:00+09:00' : '',
                                      reason: note.trim(),
                                    }
                                  : {
                                      action: 'reschedule',
                                      target_date: targetDate,
                                      reason: note.trim(),
                                    }
                                : {
                                    action: 'transfer',
                                    target_assignee: targetAssignee,
                                    reason: note.trim(),
                                  },
                          })
                    }
                  >
                    <Text style={styles.primaryText}>
                      {recvAction === 'accept' ? t('task.receiveStart') : t('task.submit')}
                    </Text>
                  </Pressable>
                </View>
              </View>
            ) : null}

            {mode === 'progress' ? (
              <View style={styles.formFoot}>
                <View style={styles.segRow}>
                  {(['delayed', 'blocked'] as const).map((s) => (
                    <Pressable
                      key={s}
                      style={[styles.seg, progState === s && styles.segOn]}
                      onPress={() => setProgState(s)}
                    >
                      <Text style={[styles.segText, progState === s && styles.segTextOn]}>
                        {s === 'delayed' ? t('task.prDelay') : t('task.prBlock')}
                      </Text>
                    </Pressable>
                  ))}
                </View>
                <TextInput
                  style={styles.formInput}
                  placeholder={t('task.noteMin5')}
                  placeholderTextColor={colors.muted}
                  value={note}
                  onChangeText={setNote}
                />
                {isPlan ? (
                  <PlanDayHours
                    date={eta}
                    hours={pHours}
                    fallbackHours={task.estimate_hours || 2}
                    excludeId={task.id}
                    onDate={setEta}
                    onHours={setPHours}
                  />
                ) : (
                  <View style={{gap: 4}}>
                    <Text style={styles.formLabel}>
                      {progState === 'delayed'
                        ? t('task.etaNewDoneRequired')
                        : t('task.etaResumeOptional')}
                    </Text>
                    <DateTimeField value={eta} onChange={setEta} />
                  </View>
                )}
                <View style={styles.formBtns}>
                  <Pressable style={styles.ghost} onPress={reset}>
                    <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                  </Pressable>
                  <Pressable
                    style={[
                      styles.primary,
                      (!progressValid(progState, note, eta) || (isPlan && !eta)) && {opacity: 0.4},
                    ]}
                    disabled={!progressValid(progState, note, eta) || (isPlan && !eta)}
                    onPress={() =>
                      act.mutate({
                        path: 'progress',
                        body: isPlan
                          ? {
                              state: progState,
                              note: note.trim(),
                              plan_date: eta,
                              estimate_hours: pHours || String(round1h(task.estimate_hours || 0)),
                              ...(eta.trim()
                                ? {expected_completion_at: eta + 'T19:00:00+09:00'}
                                : {}),
                            }
                          : {
                              state: progState,
                              note: note.trim(),
                              ...(eta.trim() ? {expected_completion_at: eta} : {}),
                            },
                      })
                    }
                  >
                    <Text style={styles.primaryText}>{t('task.submit')}</Text>
                  </Pressable>
                </View>
              </View>
            ) : null}

            {mode === 'complete' ? (
              <View style={styles.formFoot}>
                {isPlan ? (
                  <>
                    <View style={styles.segRow}>
                      {(task.continues_from
                        ? (['done'] as const)
                        : (['done', 'continue'] as const)
                      ).map((m) => (
                        <Pressable
                          key={m}
                          style={[styles.seg, settleMode === m && styles.segOn]}
                          onPress={() => {
                            setSettleMode(m);
                            setSettleErr('');
                            if (m === 'continue' && !continueDate) {
                              setContinueDate(nextWorkingDay(todayYmdJst()));
                              const est = round1h(task.estimate_hours || 0);
                              const todayH = actualHours ? Number(actualHours) : est;
                              setContinueHours(
                                String(
                                  est > 0
                                    ? round1h(Math.max(0, est - todayH))
                                    : round1h(task.estimate_hours || 2),
                                ),
                              );
                            }
                          }}
                        >
                          <Text style={[styles.segText, settleMode === m && styles.segTextOn]}>
                            {m === 'done' ? t('task.settleDone') : t('task.settleContinue')}
                          </Text>
                        </Pressable>
                      ))}
                    </View>
                    {task.continues_from ? (
                      <Text style={styles.capHint}>{t('task.rollNoMoreContinue')}</Text>
                    ) : null}
                    <View style={{gap: 4}}>
                      <Text style={styles.formLabel}>{t('task.actualHoursLabel')}</Text>
                      <View style={styles.hoursWrap}>
                        {PLAN_HOURS.map((h) => {
                          const sel = actualHours
                            ? Number(actualHours) === h
                            : round1h(task.estimate_hours || 0) === h;
                          return (
                            <Pressable
                              key={h}
                              style={[styles.dayPill, sel && styles.dayPillOn]}
                              onPress={() => {
                                setActualHours(String(h));
                                const est = round1h(task.estimate_hours || 0);
                                if (settleMode === 'continue' && est > 0) {
                                  const cap = round1h(Math.max(0, est - h));
                                  if (!continueHours || Number(continueHours) > cap)
                                    setContinueHours(String(cap));
                                }
                              }}
                            >
                              <Text style={[styles.dayPillTxt, sel && styles.dayPillTxtOn]}>
                                {h}H
                              </Text>
                            </Pressable>
                          );
                        })}
                      </View>
                    </View>
                    <Text style={styles.formLabel}>
                      {settleMode === 'continue'
                        ? t('task.phaseSummaryHint')
                        : t('task.todaySummaryHint')}
                    </Text>
                  </>
                ) : null}

                {(!isPlan || settleMode === 'done') &&
                task.deliverable_type &&
                task.deliverable_expected ? (
                  <View style={styles.delivReq}>
                    <Icon name="paperclip" size={13} color={colors.brand} />
                    <Text style={styles.delivReqTxt}>
                      {t('task.deliverableNeed')}：{task.deliverable_expected}
                      <Text style={styles.delivReqType}>
                        {' '}
                        · {t('plan.deliv.' + task.deliverable_type)}
                      </Text>
                    </Text>
                  </View>
                ) : null}
                <AutoGrowInput
                  style={[styles.formInput, styles.completionInput]}
                  minHeight={92}
                  maxHeight={180}
                  placeholder={
                    isPlan
                      ? settleMode === 'continue'
                        ? t('task.phaseSummaryPh')
                        : t('task.todaySummaryPh')
                      : t('task.completionNoteMin5')
                  }
                  placeholderTextColor={colors.muted}
                  value={note}
                  onChangeText={setNote}
                />
                {(!isPlan || settleMode === 'done') &&
                (task.deliverable_type === 'link' || task.deliverable_type === 'data') ? (
                  <TextInput
                    style={styles.formInput}
                    placeholder={t('task.deliverableValuePh')}
                    placeholderTextColor={colors.muted}
                    value={delivValue}
                    onChangeText={setDelivValue}
                  />
                ) : null}

                {isPlan && settleMode === 'continue' ? (
                  <>
                    {(() => {
                      const est = round1h(task.estimate_hours || 0);
                      const todayH = actualHours ? Number(actualHours) : est;
                      const cap = est > 0 ? round1h(Math.max(0, est - todayH)) : undefined;
                      return (
                        <>
                          <PlanDayHours
                            date={continueDate}
                            hours={continueHours}
                            fallbackHours={task.estimate_hours || 2}
                            excludeId={task.id}
                            maxHours={cap}
                            onDate={(d) => {
                              setContinueDate(d);
                              setSettleErr('');
                            }}
                            onHours={setContinueHours}
                          />
                          {cap != null ? (
                            cap > 0 ? (
                              <Text style={styles.capHint}>
                                {t('task.chainRemainHint', {
                                  left: cap,
                                  est,
                                  today: round1h(todayH),
                                })}
                              </Text>
                            ) : (
                              <Text style={[styles.capHint, styles.capOver]}>
                                {t('task.chainRemainZero')}
                              </Text>
                            )
                          ) : null}
                        </>
                      );
                    })()}
                    {settleErr ? (
                      <View style={{gap: 6}}>
                        <Text style={styles.cmtErr}>{settleErr}</Text>
                        <Pressable
                          style={[styles.dayPill, allowRestDay && styles.dayPillOn]}
                          onPress={() => setAllowRestDay((v) => !v)}
                        >
                          <Text style={[styles.dayPillTxt, allowRestDay && styles.dayPillTxtOn]}>
                            {t('task.allowRestDay')}
                          </Text>
                        </Pressable>
                      </View>
                    ) : null}
                  </>
                ) : null}
                <View style={styles.fileRow}>
                  <Pressable
                    style={[styles.ghost, attBusy && {opacity: 0.5}]}
                    onPress={completeAtt.add}
                    disabled={attBusy}
                  >
                    <Text style={styles.ghostText}>{t('task.addAttachment')}</Text>
                  </Pressable>
                  {completeAtt.displayItems.length ? (
                    <AttachmentList
                      items={completeAtt.displayItems}
                      size={56}
                      onRemove={(a) => completeAtt.remove(a.file_id || a.id || '')}
                    />
                  ) : null}
                </View>
                {attErr ? <Text style={styles.cmtErr}>{attErr}</Text> : null}
                {(() => {
                  const dt = task.deliverable_type;
                  const isContinue = isPlan && settleMode === 'continue';
                  const enforceDeliv = !isContinue;
                  const hasReq = enforceDeliv && !!dt && !!task.deliverable_expected;
                  const delivOk = !hasReq
                    ? true
                    : dt === 'file'
                      ? files.length > 0
                      : dt === 'link' || dt === 'data'
                        ? !!delivValue.trim()
                        : true;
                  const chainEst = round1h(task.estimate_hours || 0);
                  const chainCap =
                    chainEst > 0
                      ? round1h(
                          Math.max(0, chainEst - (actualHours ? Number(actualHours) : chainEst)),
                        )
                      : undefined;
                  const contOk =
                    !isContinue ||
                    (!!continueDate &&
                      Number(continueHours) > 0 &&
                      (chainCap == null ||
                        (chainCap > 0 && Number(continueHours) <= chainCap + 1e-9)));
                  const busy = completionPending || settleContinue.isPending;
                  const ready = note.trim().length >= 5 && !attBusy && delivOk && contOk && !busy;
                  const ah = actualHours ? Number(actualHours) : task.estimate_hours || undefined;
                  return (
                    <View style={styles.formBtns}>
                      <Pressable style={styles.ghost} onPress={reset}>
                        <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                      </Pressable>
                      <Pressable
                        style={[styles.primary, !ready && {opacity: 0.4}]}
                        disabled={!ready}
                        onPress={() => {
                          if (isContinue) {
                            setSettleErr('');
                            settleContinue.mutate({
                              actual_hours: ah,
                              phase_note: note.trim(),
                              continue_date: continueDate,
                              continue_hours: Number(continueHours),
                              allow_rest_day: allowRestDay,
                            });
                          } else {
                            submitComplete({
                              taskId: task.id,
                              body: {
                                completion_note: note.trim(),
                                files,
                                deliverable: delivValue.trim() || undefined,
                                actual_hours: ah,
                              },
                            });
                          }
                        }}
                      >
                        <Text style={styles.primaryText}>
                          {isContinue ? t('task.confirmSettleContinue') : t('task.confirmComplete')}
                        </Text>
                      </Pressable>
                    </View>
                  );
                })()}
              </View>
            ) : null}

            {mode === 'reject' ? (
              <View style={styles.foot}>
                <TextInput
                  style={styles.rejectInput}
                  placeholder={t('task.returnReasonMin3')}
                  placeholderTextColor={colors.muted}
                  value={note}
                  onChangeText={setNote}
                />
                <Pressable style={styles.ghost} onPress={reset}>
                  <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable
                  style={[styles.primary, note.trim().length < 3 && {opacity: 0.4}]}
                  disabled={note.trim().length < 3}
                  onPress={() => act.mutate({path: 'reject-request', body: {note: note.trim()}})}
                >
                  <Text style={styles.primaryText}>{t('task.confirmReturn')}</Text>
                </Pressable>
              </View>
            ) : null}

            {mode === 'decline' ? (
              <View style={styles.foot}>
                <TextInput
                  style={styles.rejectInput}
                  placeholder={t('task.declineReasonMin5')}
                  placeholderTextColor={colors.muted}
                  value={note}
                  onChangeText={setNote}
                />
                <Pressable style={styles.ghost} onPress={reset}>
                  <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable
                  style={[styles.primary, note.trim().length < 5 && {opacity: 0.4}]}
                  disabled={note.trim().length < 5 || act.isPending}
                  onPress={() => act.mutate({path: 'decline', body: {reason: note.trim()}})}
                >
                  <Text style={styles.primaryText}>{t('task.confirmDecline')}</Text>
                </Pressable>
              </View>
            ) : null}

            {mode === 'delete' ? (
              <View style={styles.foot}>
                <Text style={{flex: 1, fontSize: 13, color: colors.text2, lineHeight: 18}}>
                  {t('task.deleteConfirm', {title: task.message || ''})}
                </Text>
                <Pressable style={styles.ghost} onPress={reset}>
                  <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                </Pressable>
                <Pressable
                  style={[styles.danger, del.isPending && {opacity: 0.5}]}
                  disabled={del.isPending}
                  onPress={() => del.mutate()}
                >
                  <Text style={styles.primaryText}>{t('task.delete')}</Text>
                </Pressable>
              </View>
            ) : null}

            {mode === 'requestCancel' ? (
              <View style={styles.formFoot}>
                <Text style={styles.formLabel}>{t('task.requestCancelHint')}</Text>
                <TextInput
                  style={styles.formInput}
                  placeholder={t('task.reasonMin5')}
                  placeholderTextColor={colors.muted}
                  value={note}
                  onChangeText={setNote}
                />
                <View style={styles.formBtns}>
                  <Pressable style={styles.ghost} onPress={reset}>
                    <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                  </Pressable>
                  <Pressable
                    style={[
                      styles.primary,
                      (note.trim().length < 5 || reqCancel.isPending) && {opacity: 0.4},
                    ]}
                    disabled={note.trim().length < 5 || reqCancel.isPending}
                    onPress={() => reqCancel.mutate(note)}
                  >
                    <Text style={styles.primaryText}>{t('task.submit')}</Text>
                  </Pressable>
                </View>
              </View>
            ) : null}

            {mode === 'edit' ? (
              <View style={styles.formFoot}>
                <TextInput
                  style={styles.rejectInput}
                  placeholder={t('task.titlePlaceholder')}
                  placeholderTextColor={colors.muted}
                  value={editTitle}
                  onChangeText={setEditTitle}
                />
                <TextInput
                  style={[styles.rejectInput, {minHeight: 60, marginTop: 8}]}
                  placeholder={t('task.detailsPlaceholder')}
                  placeholderTextColor={colors.muted}
                  value={editDetails}
                  onChangeText={setEditDetails}
                  multiline
                />
                <View style={{gap: 6, marginTop: 8}}>
                  <Text style={styles.formLabel}>
                    {t('task.due')}（{t('common.optional')}）
                  </Text>
                  <DateTimeField value={editDue} onChange={setEditDue} />
                </View>
                <View style={{gap: 6, marginTop: 8}}>
                  <Text style={styles.formLabel}>{t('task.assignee')}</Text>
                  <View style={styles.editChips}>
                    {editCandidates.map((c) => {
                      const on = editAssignees.includes(c.id);
                      return (
                        <Pressable
                          key={c.id}
                          style={[styles.cand, on && styles.candOn]}
                          onPress={() => toggleEditAssignee(c.id)}
                        >
                          <Text style={[styles.candText, on && styles.candTextOn]}>{c.name}</Text>
                        </Pressable>
                      );
                    })}
                  </View>
                </View>
                <View style={{gap: 6, marginTop: 8}}>
                  <Text style={styles.formLabel}>{t('task.fieldRecurrence')}</Text>
                  <View style={styles.segRow}>
                    {(
                      [
                        {key: 'none', labelKey: 'task.recurrenceNone'},
                        {key: 'daily', labelKey: 'task.recurrenceDaily'},
                        {key: 'weekdays', labelKey: 'task.recurrenceWeekdays'},
                      ] as const
                    ).map((o) => {
                      const on = o.key === editRepeat;
                      return (
                        <Pressable
                          key={o.key}
                          style={[styles.seg, on && styles.segOn]}
                          onPress={() => setEditRepeat(o.key)}
                        >
                          <Text style={[styles.segText, on && styles.segTextOn]}>
                            {t(o.labelKey)}
                          </Text>
                        </Pressable>
                      );
                    })}
                  </View>
                </View>
                {editMutation.isError && editError ? (
                  <Text style={styles.errText}>{editError}</Text>
                ) : null}
                <View style={{flexDirection: 'row', marginTop: 10}}>
                  <Pressable style={styles.ghost} onPress={reset}>
                    <Text style={styles.ghostText}>{t('common.cancel')}</Text>
                  </Pressable>
                  <Pressable
                    style={[
                      styles.primary,
                      {marginLeft: 'auto'},
                      !editTitle.trim() && {opacity: 0.4},
                    ]}
                    disabled={!editTitle.trim() || editMutation.isPending}
                    onPress={submitEdit}
                  >
                    <Text style={styles.primaryText}>{t('common.save')}</Text>
                  </Pressable>
                </View>
              </View>
            ) : null}
          </Pressable>
        </Pressable>
      </Modal>
      {lightbox ? <Lightbox item={lightbox} onClose={() => setLightbox(null)} /> : null}
    </>
  );
}
function receiveValid(a: string, note: string, date: string, assignee: string): boolean {
  if (a === 'accept') return true;
  if (note.trim().length < 5) return false;
  if (a === 'reschedule') return !!date.trim();
  if (a === 'transfer') return !!assignee;
  return false;
}
function progressValid(state: string, note: string, eta: string): boolean {
  if (note.trim().length < 5) return false;
  if (state === 'delayed') return !!eta.trim();
  return true;
}
function voiceReminderStatusColor(status: string): string {
  if (status === 'acknowledged' || status === 'answered') return colors.green;
  if (status === 'ringing' || status === 'claimed') return colors.blue;
  if (status === 'failed' || status === 'unreachable' || status === 'exhausted') return colors.red;
  if (status === 'no_answer') return colors.orange;
  return colors.muted;
}
function Meta({k, v}: {k: string; v: string}) {
  return (
    <View style={styles.meta}>
      <Text style={styles.metaK}>{k}</Text>
      <Text selectable style={styles.metaV}>
        {v}
      </Text>
    </View>
  );
}
const styles = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  sheet: {
    width: 520,
    maxWidth: '100%',
    maxHeight: '86%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    overflow: 'hidden',
  },
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: 16,
    paddingVertical: 13,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  tag: recordUi.pill,
  tagText: recordUi.pillText,
  close: {fontSize: 16, color: colors.muted},
  body: {padding: 18, gap: 16},
  title: {fontSize: 18, fontWeight: typography.weight.bold, color: colors.text, lineHeight: 26},
  dueBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    alignSelf: 'flex-start',
    marginTop: 8,
    paddingHorizontal: 12,
    paddingVertical: 8,
    borderRadius: radii.control,
    borderWidth: 1,
  },
  dueBarOver: {backgroundColor: 'rgba(239,68,68,.08)', borderColor: 'rgba(239,68,68,.30)'},
  dueBarExp: {backgroundColor: 'rgba(245,158,11,.10)', borderColor: 'rgba(245,158,11,.32)'},
  dueBarOk: {backgroundColor: 'rgba(37,99,235,.08)', borderColor: 'rgba(37,99,235,.26)'},
  dueBarNone: {backgroundColor: colors.surface2, borderColor: colors.border},
  dueBarLabel: {fontSize: 12.5, fontWeight: typography.weight.medium},
  dueBarTime: {fontSize: 14.5, fontWeight: typography.weight.bold},
  dueBarBadge: {
    fontSize: 11,
    color: '#b91c1c',
    fontWeight: typography.weight.bold,
    backgroundColor: 'rgba(239,68,68,.14)',
    paddingHorizontal: 6,
    paddingVertical: 2,
    borderRadius: 6,
    overflow: 'hidden',
  },
  details: {
    fontSize: 13.5,
    color: colors.text2,
    lineHeight: 20,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    padding: 12,
  },
  attachWrap: {gap: 6, marginTop: 4},
  attachLabel: {fontSize: 12, color: colors.muted, fontWeight: typography.weight.bold},
  attachGrid: {flexDirection: 'row', flexWrap: 'wrap', gap: 8},
  attachThumb: {width: 96, height: 96, borderRadius: radii.card, backgroundColor: colors.surface2},
  attachChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 7,
    maxWidth: 200,
  },
  attachChipText: {fontSize: 12.5, color: colors.text2},
  metaGrid: recordUi.metaGrid,
  meta: {gap: 3},
  metaK: {fontSize: 11, color: colors.muted, textTransform: 'uppercase' as any},
  metaV: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  noteBox: {backgroundColor: colors.surface2, borderRadius: radii.control, padding: 12, gap: 3},
  noteText: {fontSize: 13, color: colors.text2, lineHeight: 19},
  prBox: {backgroundColor: 'rgba(245,158,11,.12)'},
  prCapWarn: {fontSize: 12.5, color: '#b91c1c', fontWeight: typography.weight.medium, marginTop: 2},
  prLabel: {fontSize: 12, color: '#b45309', fontWeight: typography.weight.bold, marginBottom: 2},
  sectionLabel: {
    fontSize: 12,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    textTransform: 'uppercase' as any,
    letterSpacing: 0.5,
  },
  ratingBox: {gap: 8, backgroundColor: colors.surface2, borderRadius: radii.card, padding: 14},
  ratingHead: {
    flexDirection: 'row',
    alignItems: 'baseline',
    justifyContent: 'space-between',
    gap: 8,
    flexWrap: 'wrap',
  },
  ratingPrivacy: {fontSize: 11, color: colors.muted},
  starsRow: {flexDirection: 'row', alignItems: 'center', gap: 4},
  starHit: {paddingVertical: 2, paddingHorizontal: 2},
  starGlyph: {fontSize: 22, lineHeight: 24},
  starOn: {color: '#f59e0b'},
  starOff: {color: colors.border},
  ratingValue: {fontSize: 12.5, color: colors.text2, marginLeft: 6},
  ratingNote: {
    backgroundColor: colors.surface,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 8,
    fontSize: 13.5,
    color: colors.text,
    minHeight: 60,
    textAlignVertical: 'top' as const,
  },
  ratingMeta: {fontSize: 11.5, color: colors.muted},
  ratingError: {fontSize: 12, color: colors.red},
  ratingActions: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10},
  timeline: {gap: 8},
  voiceSection: {gap: 8, paddingVertical: 2},
  voiceHead: {flexDirection: 'row', alignItems: 'center', gap: 7},
  voiceRow: {
    flexDirection: 'row',
    gap: 10,
    paddingVertical: 9,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  voiceStatusDot: {width: 9, height: 9, borderRadius: 5, marginTop: 4},
  voiceContent: {flex: 1, minWidth: 0, gap: 3},
  voiceLine: {
    flexDirection: 'row',
    alignItems: 'baseline',
    justifyContent: 'space-between',
    gap: 10,
    flexWrap: 'wrap',
  },
  voiceLabel: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  voiceStatus: {fontSize: 12, fontWeight: typography.weight.bold},
  voiceMeta: {fontSize: 11.5, color: colors.muted, lineHeight: 16},
  voiceOutcome: {fontSize: 12.5, color: colors.text2, lineHeight: 18},
  voiceSummary: {fontSize: 12.5, color: colors.text2, lineHeight: 18},
  tlRow: recordUi.card,
  tlDot: {width: 10, height: 10, borderRadius: 5, marginTop: 3},
  dot_done: {backgroundColor: colors.brand},
  dot_future: {backgroundColor: colors.border},
  dot_reject: {backgroundColor: '#ef4444'},
  dot_warn: {backgroundColor: '#f59e0b'},
  tlTop: {flexDirection: 'row', justifyContent: 'space-between', alignItems: 'baseline'},
  tlLabel: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  tlFuture: {color: colors.muted, fontWeight: typography.weight.regular},
  tlTime: {fontSize: 12, color: colors.muted},
  tlDesc: {fontSize: 12.5, color: colors.text2, lineHeight: 18, marginTop: 2},
  comments: {gap: 10},
  cmtHead: {
    fontSize: 12,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    textTransform: 'uppercase' as any,
    letterSpacing: 0.5,
  },
  cmt: {
    gap: 4,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 12,
  },
  cmtAuthor: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.medium},
  cmtTime: {fontSize: 11, color: colors.muted, fontWeight: typography.weight.regular},
  cmtErr: {fontSize: 11, color: '#ef4444'},
  cmtBody: {fontSize: 13.5, color: colors.text2, lineHeight: 19},
  cmtComposer: {flexDirection: 'row', alignItems: 'flex-end', gap: 8},
  cmtAttachBtn: {
    width: 38,
    height: 38,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
    alignItems: 'center',
    justifyContent: 'center',
  },
  cmtInput: {
    flex: 1,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 8,
    fontSize: 13.5,
    color: colors.text,
    minHeight: 38,
  },
  planRetInput: {
    flex: 1,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 8,
    fontSize: 13,
    color: colors.text,
    minHeight: 36,
  },
  cmtSend: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 9,
  },
  foot: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    padding: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  formFoot: {
    gap: 10,
    padding: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  formInput: {
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 13.5,
    color: colors.text,
  },
  completionInput: {textAlignVertical: 'top' as const},
  formLabel: {fontSize: 12, color: colors.text2, fontWeight: typography.weight.medium},
  hoursWrap: {flexDirection: 'row', flexWrap: 'wrap', gap: 6},
  capHint: {fontSize: 11.5, color: colors.text2, marginTop: 2},
  capOver: {color: '#b91c1c', fontWeight: typography.weight.medium},
  dayPill: {
    paddingHorizontal: 11,
    paddingVertical: 6,
    borderRadius: 999,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  dayPillOn: {backgroundColor: colors.brand, borderColor: colors.brand},
  dayPillTxt: {fontSize: 12, color: colors.text2, fontWeight: typography.weight.medium},
  dayPillTxtOn: {color: '#fff'},
  errText: {fontSize: 12, color: colors.red},
  formBtns: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10},
  segRow: {flexDirection: 'row', gap: 8},
  seg: {
    flex: 1,
    paddingVertical: 8,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
    alignItems: 'center',
  },
  segOn: {backgroundColor: colors.brand},
  segText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  segTextOn: {color: '#fff'},
  candRow: {flexDirection: 'row'},
  editChips: {flexDirection: 'row', flexWrap: 'wrap', gap: 8},
  cand: {
    paddingVertical: 7,
    paddingHorizontal: 12,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
    marginRight: 8,
  },
  candOn: {backgroundColor: colors.brand},
  candText: {fontSize: 13, color: colors.text2},
  candTextOn: {color: '#fff'},
  fileRow: {flexDirection: 'row', alignItems: 'center', flexWrap: 'wrap', gap: 8},
  delivReq: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    backgroundColor: 'rgba(37,99,235,.08)',
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 8,
  },
  delivReqTxt: {flex: 1, fontSize: 12.5, color: colors.text2},
  delivReqType: {color: colors.brand, fontWeight: typography.weight.medium},
  fileChip: {
    fontSize: 12,
    color: colors.text2,
    backgroundColor: colors.surface2,
    paddingHorizontal: 8,
    paddingVertical: 4,
    borderRadius: 6,
    maxWidth: 160,
  },
  ghost: recordUi.ghost,
  ghostText: recordUi.ghostText,
  primary: recordUi.primary,
  danger: recordUi.danger,
  primaryText: recordUi.primaryText,
  rejectInput: {
    flex: 1,
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 9,
    fontSize: 13.5,
    color: colors.text,
  },
});
