import React, {useEffect, useMemo, useState} from 'react';
import {
  ActivityIndicator,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {AutoGrowInput} from '../../components/AutoGrowInput';
import {DateTimeField} from '../../components/DateTimeField';
import {Icon} from '../../components/Icon';
import {MiniTaskEditor, MiniTaskTarget} from '../../components/MiniTaskEditor';
import {PersonSaturation} from '../../components/PersonSaturation';
import {DynamicText} from '../../shared/i18n/dynamicText';
import {workflowTag} from '../../data/model';
import {
  claimPlanPoolItem,
  claimTaskPoolItem,
  createPlanItem,
  deletePlanItem,
  deleteTask,
  dispatchPlanPoolItem,
  listTaskPool,
  patchPlanItem,
  patchTask,
} from '../../shared/api/endpoints';
import {Task} from '../../shared/api/types';
import {
  DeliverableType,
  PlanItem,
  PlanKind,
  PlanValue,
  currentWeekOf,
  fetchPlanPool,
  jstDateOf,
  mondayOf,
  shiftDays,
  todayYmdJst,
} from '../../data/plan';
import {readViewerActions} from '../../data/taskViewerActions';
import {useI18n} from '../../i18n';
import {colors, radii, typography} from '../../theme/tokens';
export type TaskPoolPrefill = {
  title: string;
  description?: string;
  sourceLabel?: string;
  sourceRef?: string;
};
type PoolView = 'inbox' | 'planned';
type PoolFilter = 'all' | 'today' | 'week' | 'month';
type InboxRow = {
  kind: 'plan' | 'task';
  id: string;
  title: string;
  source: string;
  category: 'meeting' | 'capture' | 'publish';
  item?: PlanItem;
  task?: ClaimedPoolTask;
};
type Draft = {
  title: string;
  description: string;
  planKind: PlanKind;
  valueLevel: PlanValue;
  hours: string;
  deliverable: string;
  deliverableType: DeliverableType;
  weekOf: string;
  sourceLabel: string;
  department: string;
};
export const INCOMPLETE_DELIVERABLE = '待补全'; // i18n-ignore
export const SOURCE_PREFIX = '来源：'; // i18n-ignore
const MEETING_MARK = '会议'; // i18n-ignore
const HOURS_OPTS = Array.from({length: 16}, (_, i) => (i + 1) * 0.5);
const stripTitlePrefix = (title?: string) => (title || '').replace(/^【.+?】\s*[-–—:：]?\s*/, '');
const rowKey = (row: InboxRow) => `${row.kind}:${row.id}`;
const mdLabel = (ymd: string) => {
  const p = (ymd || '').split('-');
  return p.length >= 3 ? `${Number(p[1])}/${Number(p[2])}` : ymd;
};
function matchCreatedFilter(
  createdAt: string | undefined,
  filter: PoolFilter,
  filterDate: string,
): boolean {
  if (!filterDate && filter === 'all') return true;
  const d = jstDateOf(createdAt);
  if (!d) return false;
  if (filterDate) return d === filterDate;
  const today = todayYmdJst();
  if (filter === 'today') return d === today;
  if (filter === 'week') {
    const monday = mondayOf(today);
    return d >= monday && d <= shiftDays(monday, 6);
  }
  return d.slice(0, 7) === today.slice(0, 7);
}
const emptyDraft = (): Draft => ({
  title: '',
  description: '',
  planKind: 'initiative',
  valueLevel: 'normal',
  hours: '1',
  deliverable: '',
  deliverableType: 'note',
  weekOf: currentWeekOf(),
  sourceLabel: '',
  department: '',
});
export function TaskPoolScreen({
  demo = false,
  me = '',
  canDispatch = false,
  dispatchCandidates = [],
  onOpenTask,
  prefill,
  onPrefillConsumed,
}: {
  demo?: boolean;
  me?: string;
  canDispatch?: boolean;
  dispatchCandidates?: {
    id: string;
    name: string;
  }[];
  onOpenTask: (taskId: string, task?: ClaimedPoolTask) => void;
  prefill?: TaskPoolPrefill;
  onPrefillConsumed?: () => void;
}) {
  const {t, locale} = useI18n();
  const queryClient = useQueryClient();
  const [view, setView] = useState<PoolView>('inbox');
  const [filter, setFilter] = useState<PoolFilter>('week');
  const [filterDate, setFilterDate] = useState('');
  const [demoItems, setDemoItems] = useState<PlanItem[]>(DEMO_POOL_ITEMS);
  const [captureTitle, setCaptureTitle] = useState('');
  const [captureContext, setCaptureContext] = useState<TaskPoolPrefill>();
  const [captureFocus, setCaptureFocus] = useState(false);
  const [capturing, setCapturing] = useState(false);
  const [captureError, setCaptureError] = useState('');
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchText, setBatchText] = useState('');
  const [batchBusy, setBatchBusy] = useState(false);
  const [batchError, setBatchError] = useState('');
  const [editorOpen, setEditorOpen] = useState(false);
  const [editing, setEditing] = useState<PlanItem | null>(null);
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const [saving, setSaving] = useState(false);
  const [editorError, setEditorError] = useState('');
  const [checked, setChecked] = useState<Set<string>>(() => new Set());
  const [assign, setAssign] = useState<InboxRow | null>(null);
  const [assignTo, setAssignTo] = useState('');
  const [assignHours, setAssignHours] = useState(2);
  const [assignDate, setAssignDate] = useState(todayYmdJst());
  const [assignBusy, setAssignBusy] = useState(false);
  const [assignError, setAssignError] = useState('');
  const [confirmRows, setConfirmRows] = useState<InboxRow[] | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState('');
  const [miniTask, setMiniTask] = useState<MiniTaskTarget | null>(null);
  const query = useQuery({
    queryKey: ['plan-pool'],
    queryFn: fetchPlanPool,
    retry: 1,
    enabled: !demo,
    refetchInterval: demo ? false : 60000,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: true,
    placeholderData: (prev: any) => prev,
  });
  const claimQuery = useQuery({
    queryKey: ['task-pool'],
    queryFn: listTaskPool,
    enabled: !demo,
    retry: 1,
    refetchInterval: demo ? false : 60000,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: true,
    placeholderData: (prev: any) => prev,
  });
  const claimableTasks: ClaimedPoolTask[] = demo
    ? DEMO_CLAIM_POOL
    : ((claimQuery.data?.tasks || []) as ClaimedPoolTask[]);
  const departments = useMemo(() => query.data?.departments || [], [query.data?.departments]);
  const viewerDept = query.data?.viewer_dept || '';
  const [deptSel, setDeptSel] = useState('');
  const captureDept =
    deptSel || (departments.includes(viewerDept) ? viewerDept : departments[0] || '');
  const items = useMemo(
    () => (demo ? demoItems : query.data?.items || []),
    [demo, demoItems, query.data?.items],
  );
  const scopedItems = useMemo(
    () =>
      items.filter(
        (item) =>
          matchCreatedFilter(item.created_at, filter, filterDate) &&
          (!deptSel || (item.department || '') === deptSel),
      ),
    [items, filter, filterDate, deptSel],
  );
  const scopedTasks = useMemo(
    () =>
      claimableTasks.filter(
        (task) =>
          matchCreatedFilter(task.created_at, filter, filterDate) &&
          (!deptSel || (task.department || '') === deptSel),
      ),
    [claimableTasks, filter, filterDate, deptSel],
  );
  const inboxItems = scopedItems.filter(isInboxItem);
  const meLc = (me || '').toLowerCase();
  const isMine = (item?: PlanItem) => !item?.owner || item.owner.toLowerCase() === meLc;
  const plannedItems = scopedItems
    .filter(
      (item) => isPlannedItem(item) && (!!extractSource(item.description) || !!item.pool_origin),
    )
    .sort((a, b) =>
      (a.plan_date || '9999') < (b.plan_date || '9999')
        ? -1
        : (a.plan_date || '9999') > (b.plan_date || '9999')
          ? 1
          : (a.owner || '').localeCompare(b.owner || ''),
    );
  const ownerName = (u?: string) => {
    if (!u) return me || '-';
    const c = dispatchCandidates.find((x) => x.id.toLowerCase() === u.toLowerCase());
    return c?.name || `@${u}`;
  };
  const inboxRows: InboxRow[] = useMemo(() => {
    const rows: InboxRow[] = inboxItems.map((item) => {
      const src = extractSource(item.description);
      return {
        kind: 'plan' as const,
        id: item.id,
        title: stripTitlePrefix(item.title),
        source: src,
        category: src && src.includes(MEETING_MARK) ? ('meeting' as const) : ('capture' as const),
        item,
      };
    });
    for (const task of scopedTasks) {
      rows.push({
        kind: 'task',
        id: task.id,
        title: stripTitlePrefix(task.message),
        source: task.created_by ? `@${task.created_by}` : '',
        category: task.source_type === 'call_summary_item' ? 'meeting' : 'publish',
        task,
      });
    }
    return rows;
  }, [inboxItems, scopedTasks]);
  const taskRowActions = (row: InboxRow) =>
    row.kind === 'task' ? readViewerActions((row.task as any)?.viewer_actions) : null;
  const rowDeletable = (row: InboxRow) =>
    row.kind === 'plan' ? canDispatch : (taskRowActions(row)?.delete ?? canDispatch);
  const checkedRows = inboxRows.filter((row) => checked.has(rowKey(row)) && rowDeletable(row));
  useEffect(() => {
    if (!prefill?.title) return;
    setCaptureTitle(prefill.title);
    setCaptureContext(prefill);
    setView('inbox');
    onPrefillConsumed?.();
  }, [onPrefillConsumed, prefill]);
  async function refresh() {
    await invalidateAfterMutation();
  }
  async function quickCapture() {
    const title = captureTitle.trim();
    if (!title || capturing) return;
    const sourceLine = captureContext?.sourceLabel
      ? `${SOURCE_PREFIX}${captureContext.sourceLabel}${captureContext.sourceRef ? ` · ${captureContext.sourceRef}` : ''}`
      : '';
    setCapturing(true);
    setCaptureError('');
    try {
      const input: Record<string, unknown> = {
        title,
        description: [sourceLine, captureContext?.description || ''].filter(Boolean).join('\n'),
        plan_kind: 'initiative',
        value_level: 'normal',
        estimate_hours: 0,
        deliverable_expected: INCOMPLETE_DELIVERABLE,
        deliverable_type: 'note',
        week_of: currentWeekOf(),
        recurrence: 'none',
      };
      if (canDispatch && captureDept) input.department = captureDept;
      if (demo) {
        setDemoItems((current) => [
          {
            id: `pool-demo-${Date.now()}`,
            ...(input as Partial<PlanItem>),
            title,
            plan_status: 'draft',
          },
          ...current,
        ]);
      } else {
        await createPlanItem(input);
      }
      setCaptureTitle('');
      setCaptureContext(undefined);
      setFilter('all');
      setFilterDate('');
      setView('inbox');
      if (!demo) await refresh();
    } catch (error: any) {
      setCaptureError(t('pool.captureFailed', {msg: String(error?.message || error)}));
    } finally {
      setCapturing(false);
    }
  }
  const batchLines = batchText
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);
  async function batchCapture() {
    if (!batchLines.length || batchBusy) return;
    setBatchBusy(true);
    setBatchError('');
    let doneCount = 0;
    try {
      for (const line of batchLines) {
        const input: Record<string, unknown> = {
          title: line,
          description: '',
          plan_kind: 'initiative',
          value_level: 'normal',
          estimate_hours: 0,
          deliverable_expected: INCOMPLETE_DELIVERABLE,
          deliverable_type: 'note',
          week_of: currentWeekOf(),
          recurrence: 'none',
        };
        if (canDispatch && captureDept) input.department = captureDept;
        if (demo) {
          setDemoItems((current) => [
            {
              id: `pool-demo-${Date.now()}-${Math.random()}`,
              ...(input as Partial<PlanItem>),
              title: line,
              plan_status: 'draft',
            },
            ...current,
          ]);
        } else {
          await createPlanItem(input);
        }
        doneCount += 1;
      }
      setBatchText('');
      setBatchOpen(false);
      setFilter('all');
      setFilterDate('');
      setView('inbox');
      if (!demo) await refresh();
    } catch (error: any) {
      setBatchText(batchLines.slice(doneCount).join('\n'));
      setBatchError(t('pool.captureFailed', {msg: String(error?.message || error)}));
      if (doneCount > 0 && !demo) await refresh();
    } finally {
      setBatchBusy(false);
    }
  }
  function openEdit(item: PlanItem) {
    setEditing(item);
    setEditorError('');
    setDraft({
      title: (item.title || '').replace(/^【.+?】\s*[-–—:：]?\s*/, ''),
      description: stripRefLines(stripSource(item.description)),
      planKind: item.plan_kind || 'initiative',
      valueLevel: item.value_level || 'normal',
      hours: String(item.estimate_hours || 1),
      deliverable:
        item.deliverable_expected === INCOMPLETE_DELIVERABLE ? '' : item.deliverable_expected || '',
      deliverableType: item.deliverable_type || 'note',
      weekOf: item.week_of || currentWeekOf(),
      sourceLabel: extractSource(item.description),
      department: item.department || '',
    });
    setEditorOpen(true);
  }
  function closeEditor() {
    if (saving) return;
    setEditorOpen(false);
    setEditing(null);
    setDraft(emptyDraft());
    setEditorError('');
  }
  async function save() {
    if (!editing) return;
    if (!draft.title.trim()) {
      setEditorError(t('pool.validateTitle'));
      return;
    }
    const sourceLine = draft.sourceLabel ? `${SOURCE_PREFIX}${draft.sourceLabel}` : '';
    const input: Record<string, unknown> = {
      title: draft.title.trim(),
      description: [sourceLine, draft.description.trim()].filter(Boolean).join('\n'),
      plan_kind: editing.plan_kind || 'initiative',
      value_level: editing.value_level || 'normal',
      estimate_hours: Number(editing.estimate_hours) || 0,
      deliverable_expected: editing.deliverable_expected || INCOMPLETE_DELIVERABLE,
      deliverable_type: editing.deliverable_type || 'note',
      week_of: editing.week_of || currentWeekOf(),
      recurrence: editing.recurrence || 'none',
    };
    if (draft.department && draft.department !== (editing.department || '')) {
      input.department = draft.department;
    }
    setSaving(true);
    setEditorError('');
    try {
      if (demo) {
        setDemoItems((current) =>
          current.map((item) =>
            item.id === editing.id ? {...item, ...(input as Partial<PlanItem>)} : item,
          ),
        );
      } else {
        await patchPlanItem(editing.id, input);
      }
      closeEditorAfterSave();
      if (!demo) await refresh();
    } catch (error: any) {
      setEditorError(t('pool.saveFailed', {msg: String(error?.message || error)}));
    } finally {
      setSaving(false);
    }
  }
  async function remove() {
    if (!editing) return;
    setSaving(true);
    setEditorError('');
    try {
      if (demo) {
        setDemoItems((current) => current.filter((item) => item.id !== editing.id));
      } else {
        await deletePlanItem(editing.id);
      }
      closeEditorAfterSave();
      if (!demo) await refresh();
    } catch (error: any) {
      setEditorError(t('pool.deleteFailed', {msg: String(error?.message || error)}));
    } finally {
      setSaving(false);
    }
  }
  function closeEditorAfterSave() {
    setEditorOpen(false);
    setEditing(null);
    setDraft(emptyDraft());
    setEditorError('');
  }
  function toggleChecked(row: InboxRow) {
    setChecked((prev) => {
      const next = new Set(prev);
      const key = rowKey(row);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }
  function openAssign(row: InboxRow) {
    setAssign(row);
    setAssignTo('');
    setAssignHours(2);
    setAssignDate(todayYmdJst());
    setAssignError('');
  }
  async function invalidateAfterMutation() {
    await Promise.all([
      queryClient.invalidateQueries({queryKey: ['plan-pool']}),
      queryClient.invalidateQueries({queryKey: ['task-pool']}),
      queryClient.invalidateQueries({queryKey: ['tasks']}),
      queryClient.invalidateQueries({queryKey: ['plan-week']}),
    ]);
  }
  async function doAssign() {
    if (!assign || assignBusy) return;
    const target = canDispatch ? assignTo : me;
    if (!target) return;
    setAssignBusy(true);
    setAssignError('');
    try {
      if (demo) {
        if (assign.kind === 'plan') {
          setDemoItems((current) => current.filter((item) => item.id !== assign.id));
        } else if (!canDispatch) {
          onOpenTask(assign.id, assign.task);
        }
        setAssign(null);
        return;
      }
      if (assign.kind === 'plan' && assign.item) {
        const res = canDispatch
          ? await dispatchPlanPoolItem({
              id: assign.id,
              target_user: target,
              estimate_hours: assignHours,
              plan_date: assignDate,
            })
          : await claimPlanPoolItem({
              id: assign.id,
              estimate_hours: assignHours,
              plan_date: assignDate,
            });
        if (res && (res.error || res.ok === false)) {
          setAssignError(
            res.error
              ? String(res.error)
              : t(canDispatch ? 'pool.dispatchFailed' : 'pool.claimFailed', {msg: ''}),
          );
          return;
        }
        queryClient.setQueryData(['plan-pool'], (previous: any) =>
          previous?.items
            ? {...previous, items: previous.items.filter((it: any) => it?.id !== assign.id)}
            : previous,
        );
        setAssign(null);
        await invalidateAfterMutation();
      } else if (canDispatch) {
        const res: any = await dispatchPlanPoolItem({
          id: assign.id,
          target_user: target,
          estimate_hours: assignHours,
          plan_date: assignDate,
        });
        if (res && res.error) {
          setAssignError(t('pool.dispatchFailed', {msg: String(res.error || '')}));
          return;
        }
        queryClient.setQueryData(['task-pool'], (previous: any) =>
          removeTaskFromList(previous, assign.id),
        );
        setAssign(null);
        await invalidateAfterMutation();
      } else {
        const result = await claimTaskPoolItem(assign.id);
        if (result && result.ok === false) {
          setAssignError(t('pool.claimFailed', {msg: String(result.error || '')}));
          return;
        }
        const claimed = normalizeClaimedTask(result.task);
        queryClient.setQueryData(['task-pool'], (previous: any) =>
          removeTaskFromList(previous, assign.id),
        );
        if (claimed) {
          queryClient.setQueryData(['tasks'], (previous: any) =>
            replaceTaskInList(previous, claimed),
          );
          queryClient.setQueriesData({queryKey: ['chat-msgs']}, (previous: any) =>
            updateClaimedSummaryTask(previous, claimed),
          );
        }
        queryClient.invalidateQueries({queryKey: ['tasks']});
        queryClient.invalidateQueries({queryKey: ['task-pool']});
        queryClient.invalidateQueries({queryKey: ['chat-msgs']});
        const openedId = claimed?.id || result.task?.id || assign.id;
        setAssign(null);
        onOpenTask(openedId, claimed);
      }
    } catch (error: any) {
      setAssignError(
        t(canDispatch ? 'pool.dispatchFailed' : 'pool.claimFailed', {
          msg: String(error?.message || error),
        }),
      );
    } finally {
      setAssignBusy(false);
    }
  }
  async function doDelete() {
    if (!confirmRows?.length || deleteBusy) return;
    setDeleteBusy(true);
    setDeleteError('');
    try {
      for (const row of confirmRows) {
        if (demo) {
          if (row.kind === 'plan') {
            setDemoItems((current) => current.filter((item) => item.id !== row.id));
          }
          continue;
        }
        if (row.kind === 'plan') {
          const res: any = await deletePlanItem(row.id);
          if (res && res.error) throw new Error(String(res.error));
        } else {
          const res = await deleteTask(row.id);
          if (res && res.ok === false) throw new Error(String(res.error || ''));
          queryClient.setQueryData(['task-pool'], (previous: any) =>
            removeTaskFromList(previous, row.id),
          );
        }
      }
      setChecked((prev) => {
        const next = new Set(prev);
        confirmRows.forEach((row) => next.delete(rowKey(row)));
        return next;
      });
      setConfirmRows(null);
      if (!demo) await invalidateAfterMutation();
    } catch (error: any) {
      setDeleteError(t('pool.deleteFailed', {msg: String(error?.message || error)}));
    } finally {
      setDeleteBusy(false);
    }
  }
  const weekShortLabel = (value?: string) => {
    if (!value) return t('pool.notScheduled');
    if (value === currentWeekOf()) return t('pool.thisWeek');
    const match = /-W(\d{2})$/.exec(value);
    return match ? t('pool.weekN', {n: Number(match[1])}) : value;
  };
  const deliverableTypeLabel = (type?: DeliverableType) => {
    const key = {
      file: 'pool.deliverFile',
      link: 'pool.deliverLink',
      data: 'pool.deliverData',
      note: 'pool.deliverNote',
    }[type || 'note'];
    return t(key);
  };
  const itemPill = (
    item: PlanItem,
  ): {
    label: string;
    tone: PillTone;
  } => {
    if (isIncompleteItem(item)) return {label: t('pool.incomplete'), tone: 'red'};
    if (item.plan_status === 'approved') return {label: t('pool.statusRunning'), tone: 'green'};
    if (item.plan_status === 'plan_pending') return {label: t('pool.statusPending'), tone: 'amber'};
    if (item.plan_status === 'returned') return {label: t('pool.statusReturned'), tone: 'red'};
    return {label: t('pool.statusToSort'), tone: 'blue'};
  };
  const categoryLabel = (category: InboxRow['category']) =>
    category === 'meeting'
      ? t('pool.sourceMeeting')
      : category === 'capture'
        ? t('pool.sourceCapture')
        : t('pool.sourceOther');
  return (
    <View style={styles.root}>
      <View style={styles.header}>
        <View style={styles.titleRow}>
          <View style={styles.titleIcon}>
            <Icon name="inbox" size={20} color={colors.brand} />
          </View>
          <View>
            <Text style={styles.title}>{t('pool.title')}</Text>
            <Text style={styles.subtitle}>{t('pool.subtitle')}</Text>
          </View>
        </View>
      </View>

      <View style={styles.captureBand}>
        <View style={styles.captureCopy}>
          <Text style={styles.captureLabel}>{t('pool.quickCapture')}</Text>
          <Text style={styles.captureHint}>{t('pool.quickCaptureHint')}</Text>
        </View>
        <View style={styles.captureRow}>
          <View style={[styles.captureInputWrap, captureFocus && styles.captureInputWrapFocus]}>
            <TextInput
              value={captureTitle}
              onChangeText={setCaptureTitle}
              onSubmitEditing={quickCapture}
              onFocus={() => setCaptureFocus(true)}
              onBlur={() => setCaptureFocus(false)}
              placeholder={t('pool.capturePlaceholder')}
              placeholderTextColor={colors.muted}
              style={styles.captureInput}
            />
            <Pressable
              accessibilityLabel={t('pool.captureAdd')}
              style={[
                styles.captureButton,
                (!captureTitle.trim() || capturing) && styles.buttonDisabled,
              ]}
              disabled={!captureTitle.trim() || capturing}
              onPress={quickCapture}
            >
              {capturing ? (
                <ActivityIndicator size="small" color="#fff" />
              ) : (
                <Icon name="plus" size={16} color="#fff" />
              )}
            </Pressable>
          </View>
          <Pressable
            style={styles.batchLink}
            hitSlop={6}
            onPress={() => {
              setBatchError('');
              setBatchOpen(true);
            }}
          >
            <Text style={styles.batchLinkText}>{t('pool.batch')}</Text>
          </Pressable>
        </View>
        {captureContext?.sourceLabel ? (
          <View style={styles.importContext}>
            <Icon name="inbox" size={14} color={colors.blue} />
            <Text style={styles.importText} numberOfLines={1}>
              {t('pool.captureFrom', {label: captureContext.sourceLabel})}
            </Text>
            <Pressable onPress={() => setCaptureContext(undefined)}>
              <Text style={styles.clearImport}>{t('pool.removeContext')}</Text>
            </Pressable>
          </View>
        ) : null}
        {captureError ? <Text style={styles.inlineError}>{captureError}</Text> : null}
      </View>

      {canDispatch && departments.length ? (
        <View style={styles.deptFilterRow}>
          <Text style={styles.deptRowLabel}>{t('pool.colDept')}</Text>
          <ScrollView
            horizontal
            showsHorizontalScrollIndicator={false}
            contentContainerStyle={styles.deptChips}
          >
            {['', ...departments].map((dept) => {
              const on = deptSel === dept;
              return (
                <Pressable
                  key={dept || 'all'}
                  style={[styles.deptChip, on && styles.deptChipOn]}
                  onPress={() => setDeptSel(dept)}
                >
                  <Text style={[styles.deptChipText, on && styles.deptChipTextOn]}>
                    {dept || t('range.all')}
                  </Text>
                </Pressable>
              );
            })}
          </ScrollView>
        </View>
      ) : null}

      <View style={styles.toolbar}>
        <View style={styles.views}>
          <ViewTab
            label={t('pool.viewInbox')}
            count={inboxRows.length}
            active={view === 'inbox'}
            onPress={() => setView('inbox')}
          />
          <ViewTab
            label={t('pool.viewPlanned')}
            count={plannedItems.length}
            active={view === 'planned'}
            onPress={() => setView('planned')}
          />
        </View>
        <View style={styles.weekFilters}>
          {(
            [
              ['all', t('range.all')],
              ['today', t('range.today')],
              ['week', t('range.week')],
              ['month', t('range.month')],
            ] as Array<[PoolFilter, string]>
          ).map(([key, label]) => {
            const on = !filterDate && filter === key;
            return (
              <Pressable
                key={key}
                style={[styles.weekChip, on && styles.weekChipOn]}
                onPress={() => {
                  setFilter(key);
                  setFilterDate('');
                }}
              >
                <Text style={[styles.weekChipText, on && styles.weekChipTextOn]}>{label}</Text>
              </Pressable>
            );
          })}
          <View style={styles.dateFilterWrap}>
            <DateTimeField
              value={filterDate}
              onChange={setFilterDate}
              dateOnly
              disablePast={false}
            />
          </View>
        </View>
      </View>

      {view === 'inbox' ? (
        <>
          {canDispatch && checkedRows.length ? (
            <View style={styles.batchBar}>
              <Pressable
                style={styles.batchDeleteBtn}
                onPress={() => {
                  setDeleteError('');
                  setConfirmRows(checkedRows);
                }}
              >
                <Icon name="trash" size={14} color="#fff" />
                <Text style={styles.batchDeleteText}>
                  {t('pool.deleteSelected', {n: checkedRows.length})}
                </Text>
              </Pressable>
            </View>
          ) : null}
          {((query.isLoading && !query.data) || (claimQuery.isLoading && !claimQuery.data)) &&
          !demo ? (
            <View style={styles.center}>
              <ActivityIndicator color={colors.brand} />
            </View>
          ) : (query.isError || claimQuery.isError) && !demo ? (
            <View style={styles.center}>
              <Text style={styles.emptyTitle}>{t('pool.loadFailed')}</Text>
              <Pressable
                onPress={() => {
                  query.refetch();
                  claimQuery.refetch();
                }}
              >
                <Text style={styles.retry}>{t('pool.retry')}</Text>
              </Pressable>
            </View>
          ) : inboxRows.length ? (
            <ScrollView style={styles.list} contentContainerStyle={styles.listContent}>
              {inboxRows.map((row) => {
                const on = checked.has(rowKey(row));
                const editable = row.kind !== 'plan' || canDispatch || isMine(row.item);
                return (
                  <Pressable
                    key={rowKey(row)}
                    style={styles.row}
                    onPress={() =>
                      row.kind === 'plan' && row.item
                        ? editable
                          ? openEdit(row.item)
                          : undefined
                        : taskRowActions(row)?.edit === false
                          ? undefined
                          : setMiniTask({
                              id: row.id,
                              title: row.task?.message || row.title,
                              tag: row.task ? workflowTag(row.task as any) : undefined,
                            })
                    }
                  >
                    {canDispatch && rowDeletable(row) ? (
                      <Pressable
                        accessibilityLabel="select"
                        style={[styles.checkbox, on && styles.checkboxOn]}
                        hitSlop={8}
                        onPress={() => toggleChecked(row)}
                      >
                        {on ? <Icon name="check" size={12} color="#fff" /> : null}
                      </Pressable>
                    ) : null}
                    <View style={styles.inboxMain}>
                      <View style={styles.itemTitleRow}>
                        <Text style={styles.itemTitle} numberOfLines={1}>
                          {row.title || t('pool.untitled')}
                        </Text>
                        {row.kind === 'plan' && row.item?.value_level === 'high' ? (
                          <PriorityDot />
                        ) : null}

                        {row.kind === 'plan' && row.item?.owner && !isMine(row.item) ? (
                          <Text style={styles.ownerTag} numberOfLines={1}>
                            {ownerName(row.item.owner)}
                          </Text>
                        ) : null}
                      </View>
                      <Text style={styles.itemSource} numberOfLines={1}>
                        {[
                          row.kind === 'plan' && row.item?.owner && !isMine(row.item)
                            ? ownerName(row.item.owner)
                            : '',
                          (row.source || '').replace(/\s*·\s*[0-9a-f][0-9a-f-]{18,}\s*$/i, '') ||
                            t('pool.manualAdd'),
                          row.kind === 'plan' && row.item?.created_at
                            ? jstDateOf(row.item.created_at).slice(5).replace('-', '/')
                            : '',
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      </Text>
                    </View>
                    <View style={styles.sourceTag}>
                      <Text style={styles.sourceTagText}>{categoryLabel(row.category)}</Text>
                    </View>

                    {row.kind === 'plan' && row.item?.department ? (
                      <View style={styles.deptTag}>
                        <Text style={styles.deptTagText} numberOfLines={1}>
                          {row.item.department}
                        </Text>
                      </View>
                    ) : null}
                    {canDispatch ? (
                      <>
                        <Pressable
                          accessibilityLabel={t('pool.dispatch')}
                          style={({pressed}) => [
                            styles.dispatchBtn,
                            pressed && styles.dispatchPressed,
                          ]}
                          onPress={() => openAssign(row)}
                        >
                          <Icon name="user" size={14} color={colors.brand} />
                          <Text style={styles.dispatchBtnText}>{t('pool.dispatch')}</Text>
                        </Pressable>
                        {rowDeletable(row) ? (
                          <Pressable
                            accessibilityLabel={t('pool.delete')}
                            style={styles.trashBtn}
                            hitSlop={6}
                            onPress={() => {
                              setDeleteError('');
                              setConfirmRows([row]);
                            }}
                          >
                            <Icon name="trash" size={16} color={colors.red} />
                          </Pressable>
                        ) : null}
                      </>
                    ) : (
                      <Pressable
                        accessibilityLabel={t('pool.claim')}
                        style={({pressed}) => [styles.claim, pressed && styles.claimPressed]}
                        onPress={() => openAssign(row)}
                      >
                        <Icon name="check" size={16} color="#fff" />
                        <Text style={styles.claimText}>{t('pool.claim')}</Text>
                      </Pressable>
                    )}
                  </Pressable>
                );
              })}
            </ScrollView>
          ) : (
            <View style={styles.center}>
              <Icon name="inbox" size={30} color={colors.muted} />
              <Text style={styles.emptyTitle}>{t('pool.emptyInbox')}</Text>
              <Text style={styles.emptyText}>{t('pool.emptyHint')}</Text>
            </View>
          )}
        </>
      ) : (
        <>
          <View style={styles.tableHead}>
            <Text style={[styles.headText, styles.colTask]}>{t('pool.colTask')}</Text>
            <Text style={[styles.headText, styles.colOwner]}>{t('pool.colOwner')}</Text>
            <Text style={[styles.headText, styles.colWeek]}>{t('pool.colDate')}</Text>
            <Text style={[styles.headText, styles.colHours]}>{t('pool.colHours')}</Text>
            <Text style={[styles.headText, styles.colStatus]}>{t('pool.colStatus')}</Text>
          </View>
          {query.isLoading && !query.data && !demo ? (
            <View style={styles.center}>
              <ActivityIndicator color={colors.brand} />
            </View>
          ) : query.isError && !demo ? (
            <View style={styles.center}>
              <Text style={styles.emptyTitle}>{t('pool.loadFailed')}</Text>
              <Pressable onPress={() => query.refetch()}>
                <Text style={styles.retry}>{t('pool.retry')}</Text>
              </Pressable>
            </View>
          ) : plannedItems.length ? (
            <ScrollView style={styles.list} contentContainerStyle={styles.listContent}>
              {plannedItems.map((item) => (
                <Pressable
                  key={item.id}
                  style={styles.row}
                  onPress={() => (canDispatch || isMine(item) ? openEdit(item) : undefined)}
                >
                  <View style={styles.colTask}>
                    <View style={styles.itemTitleRow}>
                      <DynamicText
                        value={stripTitlePrefix(item.title)}
                        locale={locale}
                        style={styles.itemTitle}
                        numberOfLines={1}
                      >
                        {t('pool.untitled')}
                      </DynamicText>
                      {item.value_level === 'high' ? <PriorityDot /> : null}
                    </View>
                    <View style={styles.sourceLine}>
                      <Text style={styles.itemSource} numberOfLines={1}>
                        {extractSource(item.description) || t('pool.manualAdd')}
                      </Text>

                      {item.department ? (
                        <View style={styles.deptTag}>
                          <Text style={styles.deptTagText} numberOfLines={1}>
                            {item.department}
                          </Text>
                        </View>
                      ) : null}
                    </View>
                  </View>
                  <Text style={[styles.cellText, styles.colOwner]} numberOfLines={1}>
                    {ownerName(item.owner)}
                  </Text>
                  <Text style={[styles.cellText, styles.colWeek]}>
                    {item.plan_date
                      ? item.plan_date.slice(5).replace('-', '/')
                      : weekShortLabel(item.week_of)}
                  </Text>
                  <Text style={[styles.cellText, styles.colHours]}>
                    {Number(item.estimate_hours) > 0
                      ? `${item.estimate_hours}h`
                      : t('pool.pendingFill')}
                  </Text>
                  <View style={styles.colStatus}>
                    <Pill {...itemPill(item)} />
                  </View>
                </Pressable>
              ))}
            </ScrollView>
          ) : (
            <View style={styles.center}>
              <Icon name="inbox" size={30} color={colors.muted} />
              <Text style={styles.emptyTitle}>{t('pool.emptyPlanned')}</Text>
              <Text style={styles.emptyText}>{t('pool.emptyHint')}</Text>
            </View>
          )}
        </>
      )}

      <MiniTaskEditor target={miniTask} onClose={() => setMiniTask(null)} />

      <TaskPoolEditor
        visible={editorOpen}
        editing={editing}
        draft={draft}
        saving={saving}
        error={editorError}
        canDispatch={canDispatch}
        departments={departments}
        onDraft={setDraft}
        onClose={closeEditor}
        onSave={save}
        onDelete={remove}
      />

      <Modal
        visible={batchOpen}
        transparent
        animationType="fade"
        onRequestClose={() => setBatchOpen(false)}
      >
        <Pressable style={styles.batchBackdrop} onPress={() => !batchBusy && setBatchOpen(false)}>
          <Pressable style={styles.batchSheet} onPress={(e) => (e as any).stopPropagation?.()}>
            <Text style={styles.batchTitle}>{t('pool.batch')}</Text>
            <Text style={styles.batchHint}>{t('pool.batchHint')}</Text>
            <TextInput
              value={batchText}
              onChangeText={setBatchText}
              multiline
              placeholder={t('pool.batchPh')}
              placeholderTextColor={colors.muted}
              style={styles.batchInput}
            />
            {batchError ? <Text style={styles.inlineError}>{batchError}</Text> : null}
            <View style={styles.batchFoot}>
              <Pressable
                style={styles.batchCancel}
                disabled={batchBusy}
                onPress={() => setBatchOpen(false)}
              >
                <Text style={styles.batchCancelText}>{t('common.cancel')}</Text>
              </Pressable>
              <Pressable
                style={[
                  styles.batchSubmit,
                  (!batchLines.length || batchBusy) && styles.buttonDisabled,
                ]}
                disabled={!batchLines.length || batchBusy}
                onPress={batchCapture}
              >
                {batchBusy ? <ActivityIndicator size="small" color="#fff" /> : null}
                <Text style={styles.batchSubmitText}>
                  {t('pool.batchSubmit', {n: batchLines.length})}
                </Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>

      <Modal
        visible={!!assign}
        transparent
        animationType="fade"
        onRequestClose={() => setAssign(null)}
      >
        <Pressable style={styles.batchBackdrop} onPress={() => !assignBusy && setAssign(null)}>
          <Pressable style={styles.batchSheet} onPress={(e) => (e as any).stopPropagation?.()}>
            <Text style={styles.batchTitle}>
              {canDispatch ? t('pool.dispatchTo') : t('pool.claim')}
            </Text>
            <DynamicText
              value={assign?.title}
              locale={locale}
              style={styles.dispatchTaskTitle}
              numberOfLines={2}
            />

            {assign?.kind === 'task' && !canDispatch ? null : (
              <View style={styles.dateRow}>
                <Text style={styles.dateRowLabel}>{t('pool.dispatchDate')}</Text>
                <Pressable
                  style={[styles.dateArrow, assignDate <= todayYmdJst() && styles.buttonDisabled]}
                  disabled={assignDate <= todayYmdJst()}
                  hitSlop={4}
                  onPress={() => setAssignDate(shiftDays(assignDate, -1))}
                >
                  <Icon name="chevronLeft" size={15} color={colors.text2} />
                </Pressable>
                <Text style={styles.dateValue}>{mdLabel(assignDate)}</Text>
                <Pressable
                  style={styles.dateArrow}
                  hitSlop={4}
                  onPress={() => setAssignDate(shiftDays(assignDate, 1))}
                >
                  <Icon name="chevronRight" size={15} color={colors.text2} />
                </Pressable>
              </View>
            )}
            {canDispatch ? (
              <ScrollView style={styles.dispatchList}>
                {dispatchCandidates.map((c) => {
                  const on = assignTo === c.id;
                  return (
                    <Pressable
                      key={c.id}
                      style={[styles.dispatchRow, on && styles.dispatchRowOn]}
                      onPress={() => setAssignTo(c.id)}
                    >
                      <View style={[styles.dispatchDot, on && styles.dispatchDotOn]} />
                      <Text style={[styles.dispatchName, on && styles.dispatchNameOn]}>
                        {c.name}
                      </Text>
                      <PersonSaturation user={c.id} enabled={!demo} compact date={assignDate} />
                    </Pressable>
                  );
                })}
              </ScrollView>
            ) : null}

            {assign?.kind === 'task' && !canDispatch ? null : (
              <>
                <Text style={styles.dispatchHoursLabel}>{t('pool.dispatchHours')}</Text>
                <ScrollView
                  horizontal
                  showsHorizontalScrollIndicator={false}
                  contentContainerStyle={styles.hourChips}
                >
                  {HOURS_OPTS.map((h) => {
                    const on = assignHours === h;
                    return (
                      <Pressable
                        key={h}
                        style={[styles.hourChip, on && styles.hourChipOn]}
                        onPress={() => setAssignHours(h)}
                      >
                        <Text style={[styles.hourChipText, on && styles.hourChipTextOn]}>{h}H</Text>
                      </Pressable>
                    );
                  })}
                </ScrollView>
              </>
            )}
            {assignError ? <Text style={styles.inlineError}>{assignError}</Text> : null}
            <View style={styles.batchFoot}>
              <Pressable
                style={styles.batchCancel}
                disabled={assignBusy}
                onPress={() => setAssign(null)}
              >
                <Text style={styles.batchCancelText}>{t('common.cancel')}</Text>
              </Pressable>
              <Pressable
                style={[
                  styles.batchSubmit,
                  ((canDispatch && !assignTo) || assignBusy) && styles.buttonDisabled,
                ]}
                disabled={(canDispatch && !assignTo) || assignBusy}
                onPress={doAssign}
              >
                {assignBusy ? <ActivityIndicator size="small" color="#fff" /> : null}
                <Text style={styles.batchSubmitText}>
                  {canDispatch ? t('pool.dispatchNow') : t('pool.claimNow')}
                </Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>

      <Modal
        visible={!!confirmRows}
        transparent
        animationType="fade"
        onRequestClose={() => setConfirmRows(null)}
      >
        <Pressable style={styles.batchBackdrop} onPress={() => !deleteBusy && setConfirmRows(null)}>
          <Pressable style={styles.batchSheet} onPress={(e) => (e as any).stopPropagation?.()}>
            <Text style={styles.batchTitle}>{t('pool.deleteConfirm')}</Text>
            <Text style={styles.dispatchTaskTitle} numberOfLines={3}>
              {(confirmRows || [])
                .map((row) => row.title || t('pool.untitled'))
                .slice(0, 3)
                .join(' / ')}
              {(confirmRows?.length || 0) > 3 ? ' …' : ''}
            </Text>
            {deleteError ? <Text style={styles.inlineError}>{deleteError}</Text> : null}
            <View style={styles.batchFoot}>
              <Pressable
                style={styles.batchCancel}
                disabled={deleteBusy}
                onPress={() => setConfirmRows(null)}
              >
                <Text style={styles.batchCancelText}>{t('common.cancel')}</Text>
              </Pressable>
              <Pressable
                style={[
                  styles.batchSubmit,
                  styles.deleteSubmit,
                  deleteBusy && styles.buttonDisabled,
                ]}
                disabled={deleteBusy}
                onPress={doDelete}
              >
                {deleteBusy ? <ActivityIndicator size="small" color="#fff" /> : null}
                <Text style={styles.batchSubmitText}>
                  {(confirmRows?.length || 0) > 1
                    ? t('pool.deleteSelected', {n: confirmRows?.length || 0})
                    : t('pool.delete')}
                </Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>
    </View>
  );
}
type ClaimedPoolTask = Omit<Task, 'status'> & {
  status?: 'open' | 'done' | 'cancelled';
};
const DEMO_CLAIM_POOL: ClaimedPoolTask[] = [
  {
    id: 'task-pool-demo-1',
    message: 'メディアタグ辞書を整理', // i18n-ignore
    details: '各フロアと部屋のプリセットタグを確認。', // i18n-ignore
    status: 'open',
    assignees: [],
    created_by: 'tanaka',
    created_at: '2026-07-13T09:20:00+09:00',
    due_at: '2026-07-16T18:00:00+09:00',
    plan_date: '2026-07-15',
    estimate_hours: 2,
    source_type: 'call_summary_item',
    pool_status: 'available',
    priority: 'normal',
  },
  {
    id: 'task-pool-demo-2',
    message: 'デスクトップ狭幅レイアウトの回帰テスト', // i18n-ignore
    status: 'open',
    assignees: [],
    created_by: 'manager',
    created_at: '2026-07-13T10:05:00+09:00',
    estimate_hours: 1.5,
    source_type: 'call_summary_item',
    pool_status: 'available',
    priority: 'high',
  },
];
function normalizeClaimedTask(raw: any): ClaimedPoolTask | undefined {
  if (!raw?.id) return undefined;
  const metadata = raw.metadata && typeof raw.metadata === 'object' ? raw.metadata : {};
  const status = raw.status === 'done' || raw.status === 'cancelled' ? raw.status : 'open';
  return {
    ...metadata,
    ...raw,
    status,
    message: raw.message || raw.title || '',
    details: raw.details || raw.description || undefined,
    assignees: Array.isArray(raw.assignees) ? raw.assignees : raw.assignee ? [raw.assignee] : [],
    created_by: raw.created_by || raw.creator,
  };
}
function removeTaskFromList(previous: any, taskId: string) {
  if (!previous?.tasks) return previous;
  const tasks = previous.tasks.filter((task: any) => task?.id !== taskId);
  const removed = tasks.length !== previous.tasks.length;
  return removed ? {...previous, tasks, total: tasks.length, count: tasks.length} : previous;
}
function replaceTaskInList(previous: any, task: any) {
  if (!previous?.tasks || !task?.id) return previous;
  const exists = previous.tasks.some((candidate: any) => candidate?.id === task.id);
  if (!exists) return previous;
  return {
    ...previous,
    tasks: previous.tasks.map((candidate: any) => (candidate?.id === task.id ? task : candidate)),
  };
}
function updateClaimedSummaryTask(previous: any, task: any) {
  if (!previous?.posts || !task?.id) return previous;
  const assignee = (task.assignees || [])[0] || '';
  let changed = false;
  const posts = previous.posts.map((post: any) => {
    const summary = post?.jclaw_call_summary;
    if (!Array.isArray(summary?.sections)) return post;
    let postChanged = false;
    const sections = summary.sections.map((section: any) => ({
      ...section,
      items: Array.isArray(section?.items)
        ? section.items.map((item: any) => {
            if (String(item?.task?.id || '') !== task.id) return item;
            changed = true;
            postChanged = true;
            return {
              ...item,
              task: {...item.task, assignee, status: task.status || item.task.status},
            };
          })
        : [],
    }));
    return postChanged ? {...post, jclaw_call_summary: {...summary, sections}} : post;
  });
  return changed ? {...previous, posts} : previous;
}
function TaskPoolEditor({
  visible,
  editing,
  draft,
  saving,
  error,
  canDispatch = false,
  departments = [],
  onDraft,
  onClose,
  onSave,
  onDelete,
}: {
  visible: boolean;
  editing: PlanItem | null;
  draft: Draft;
  saving: boolean;
  error: string;
  canDispatch?: boolean;
  departments?: string[];
  onDraft: (draft: Draft) => void;
  onClose: () => void;
  onSave: () => void;
  onDelete: () => void;
}) {
  const {t} = useI18n();
  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => onDraft({...draft, [key]: value});
  const deptOptions =
    draft.department && !departments.includes(draft.department)
      ? [draft.department, ...departments]
      : departments;
  if (!visible || !editing) return null;
  return (
    <View style={styles.editorLayer}>
      <Pressable style={styles.editorDismiss} onPress={onClose} />
      <View style={styles.editor}>
        <View style={styles.editorHead}>
          <View>
            <Text style={styles.editorEyebrow}>
              {isIncompleteItem(editing) ? t('pool.incomplete') : t('pool.editorDetail')}
            </Text>
            <Text style={styles.editorTitle}>{t('pool.editorTitle')}</Text>
          </View>
          <Pressable
            accessibilityLabel={t('common.close')}
            style={styles.editorClose}
            onPress={onClose}
          >
            <Text style={styles.editorCloseText}>×</Text>
          </Pressable>
        </View>
        {draft.sourceLabel ? (
          <View style={styles.sourceBanner}>
            <Icon name="inbox" size={15} color={colors.blue} />
            <Text style={styles.sourceBannerText} numberOfLines={2}>
              {draft.sourceLabel}
            </Text>
          </View>
        ) : null}
        <ScrollView contentContainerStyle={styles.editorBody}>
          <Field label={t('pool.fieldTitle')}>
            <TextInput
              style={styles.input}
              value={draft.title}
              onChangeText={(value) => set('title', value)}
              placeholder={t('pool.fieldTitlePh')}
              placeholderTextColor={colors.muted}
            />
          </Field>
          <Field label={t('pool.fieldDesc')}>
            <AutoGrowInput
              style={[styles.input, styles.textarea]}
              minHeight={90}
              maxHeight={320}
              value={draft.description}
              onChangeText={(value) => set('description', value)}
              placeholder={t('pool.fieldDescPh')}
              placeholderTextColor={colors.muted}
            />
          </Field>

          {canDispatch && deptOptions.length ? (
            <Field label={t('pool.colDept')}>
              <View style={styles.editorDeptChips}>
                {deptOptions.map((dept) => {
                  const on = draft.department === dept;
                  return (
                    <Pressable
                      key={dept}
                      style={[styles.deptChip, on && styles.deptChipOn]}
                      onPress={() => set('department', dept)}
                    >
                      <Text style={[styles.deptChipText, on && styles.deptChipTextOn]}>{dept}</Text>
                    </Pressable>
                  );
                })}
              </View>
            </Field>
          ) : !canDispatch && draft.department ? (
            <Field label={t('pool.colDept')}>
              <Text style={styles.deptReadonly}>{draft.department}</Text>
            </Field>
          ) : null}
          {error ? <Text style={styles.inlineError}>{error}</Text> : null}
        </ScrollView>
        <View style={styles.editorFooter}>
          <Pressable style={styles.deleteButton} onPress={onDelete} disabled={saving}>
            <Text style={styles.deleteText}>{t('pool.delete')}</Text>
          </Pressable>
          <View style={styles.editorFooterRight}>
            <Pressable style={styles.cancelButton} onPress={onClose}>
              <Text style={styles.cancelText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable style={styles.saveButton} onPress={onSave} disabled={saving}>
              {saving ? (
                <ActivityIndicator size="small" color="#fff" />
              ) : (
                <Icon name="check" size={16} color="#fff" />
              )}
              <Text style={styles.saveText}>{t('plan.save')}</Text>
            </Pressable>
          </View>
        </View>
      </View>
    </View>
  );
}
function ViewTab({
  label,
  count,
  active,
  onPress,
}: {
  label: string;
  count: number;
  active: boolean;
  onPress: () => void;
}) {
  return (
    <Pressable style={[styles.viewTab, active && styles.viewTabOn]} onPress={onPress}>
      <Text style={[styles.viewTabText, active && styles.viewTabTextOn]}>{label}</Text>
      <View style={[styles.viewCount, active && styles.viewCountOn]}>
        <Text style={[styles.viewCountText, active && styles.viewCountTextOn]}>{count}</Text>
      </View>
    </Pressable>
  );
}
function Field({
  label,
  children,
  style,
}: {
  label: string;
  children: React.ReactNode;
  style?: object;
}) {
  return (
    <View style={[styles.field, style]}>
      <Text style={styles.fieldLabel}>{label}</Text>
      {children}
    </View>
  );
}
type PillTone = 'gray' | 'red' | 'amber' | 'green' | 'blue';
const PILL_STYLE: Record<
  PillTone,
  {
    box: object;
    text: object;
  }
> = {
  gray: {
    box: {backgroundColor: colors.surface2, borderColor: colors.border},
    text: {color: colors.text2},
  },
  red: {box: {backgroundColor: '#fff1f0', borderColor: '#f5c6c1'}, text: {color: '#b42318'}},
  amber: {box: {backgroundColor: '#fffaeb', borderColor: '#f1d69e'}, text: {color: '#b54708'}},
  green: {box: {backgroundColor: '#ecfdf3', borderColor: '#b7e5ce'}, text: {color: '#067647'}},
  blue: {box: {backgroundColor: '#eff6ff', borderColor: '#bfdbfe'}, text: {color: '#1d4ed8'}},
};
function Pill({label, tone}: {label: string; tone: PillTone}) {
  return (
    <View style={[styles.pill, PILL_STYLE[tone].box]}>
      <Text style={[styles.pillText, PILL_STYLE[tone].text]}>{label}</Text>
    </View>
  );
}
function PriorityDot() {
  return <View style={styles.priorityDot} />;
}
function isInboxItem(item: PlanItem) {
  return item.plan_status === 'draft' || item.plan_status === 'returned' || !item.plan_status;
}
function isIncompleteDeliverable(value?: string) {
  const deliverable = String(value || '').trim();
  return !deliverable || deliverable === INCOMPLETE_DELIVERABLE;
}
function isIncompleteItem(item: PlanItem) {
  return (
    isInboxItem(item) &&
    (Number(item.estimate_hours) <= 0 || isIncompleteDeliverable(item.deliverable_expected))
  );
}
function isPlannedItem(item: PlanItem) {
  return item.plan_status === 'plan_pending' || item.plan_status === 'approved';
}
function extractSource(description?: string) {
  const line =
    String(description || '')
      .split('\n')[0]
      ?.trim() || '';
  return line.startsWith(SOURCE_PREFIX) ? line.slice(SOURCE_PREFIX.length).trim() : '';
}
function stripSource(description?: string) {
  const lines = String(description || '').split('\n');
  if (lines[0]?.trim().startsWith(SOURCE_PREFIX)) lines.shift();
  return lines.join('\n').trim();
}
function stripRefLines(text: string) {
  return text
    .split('\n')
    .filter((line) => !/^ref:\s*\S/i.test(line.trim()))
    .join('\n')
    .trim();
}
function weekMonday(value: string) {
  const [yearText, weekText] = value.split('-W');
  const jan4 = new Date(Date.UTC(Number(yearText), 0, 4));
  const start = new Date(jan4);
  start.setUTCDate(jan4.getUTCDate() - (jan4.getUTCDay() || 7) + 1 + (Number(weekText) - 1) * 7);
  return start;
}
function isoWeekOfUTC(date: Date) {
  const d = new Date(Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate()));
  d.setUTCDate(d.getUTCDate() + 4 - (d.getUTCDay() || 7));
  const start = new Date(Date.UTC(d.getUTCFullYear(), 0, 1));
  const week = Math.ceil(((d.getTime() - start.getTime()) / 86400000 + 1) / 7);
  return `${d.getUTCFullYear()}-W${String(week).padStart(2, '0')}`;
}
function shiftWeek(value: string, offset: number) {
  const date = weekMonday(value);
  date.setUTCDate(date.getUTCDate() + offset * 7);
  return isoWeekOfUTC(date);
}
const DEMO_POOL_ITEMS: PlanItem[] = [
  {
    id: 'pool-demo-note',
    title: '顧客フィードバックの対応方針を確認', // i18n-ignore
    description: '来源：週次定例 · meeting-demo-01', // i18n-ignore
    value_level: 'normal',
    plan_kind: 'initiative',
    estimate_hours: 0,
    deliverable_expected: INCOMPLETE_DELIVERABLE,
    deliverable_type: 'note',
    week_of: currentWeekOf(),
    plan_status: 'draft',
  },
  {
    id: 'pool-demo-market',
    title: '東京市場の競合分析をまとめる', // i18n-ignore
    description: '来源：手動追加', // i18n-ignore
    value_level: 'high',
    plan_kind: 'initiative',
    estimate_hours: 4,
    deliverable_expected: '競合分析ドキュメント', // i18n-ignore
    deliverable_type: 'file',
    week_of: currentWeekOf(),
    plan_status: 'draft',
  },
  {
    id: 'pool-demo-customer',
    title: '重点顧客のフィードバックをフォロー', // i18n-ignore
    description: '来源：顧客ミーティング · meeting-demo-02', // i18n-ignore
    value_level: 'high',
    plan_kind: 'routine',
    estimate_hours: 2.5,
    deliverable_expected: '顧客フォロー記録', // i18n-ignore
    deliverable_type: 'note',
    week_of: shiftWeek(currentWeekOf(), -1),
    plan_status: 'approved',
  },
];
const styles = StyleSheet.create({
  root: {flex: 1, minWidth: 0, backgroundColor: colors.surface},
  header: {
    minHeight: 76,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 18,
    paddingHorizontal: 20,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  titleRow: {flexDirection: 'row', alignItems: 'center', gap: 11},
  ownerTag: {maxWidth: 120, fontSize: 11, color: colors.muted},
  titleIcon: {
    width: 38,
    height: 38,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.brandSoft,
  },
  title: {fontSize: 18, color: colors.text, fontWeight: typography.weight.bold},
  subtitle: {fontSize: 11.5, color: colors.muted, marginTop: 2},
  buttonDisabled: {opacity: 0.48},
  inlineError: {
    fontSize: 12,
    lineHeight: 17,
    color: colors.red,
    paddingHorizontal: 20,
    paddingTop: 8,
  },
  captureBand: {
    paddingHorizontal: 20,
    paddingVertical: 16,
    backgroundColor: '#fafafa',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  captureCopy: {flexDirection: 'row', alignItems: 'baseline', gap: 10, marginBottom: 8},
  captureLabel: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.bold},
  captureHint: {fontSize: 11, color: colors.muted},
  captureRow: {maxWidth: 760, flexDirection: 'row', alignItems: 'center', gap: 12},
  captureInputWrap: {
    flex: 1,
    height: 44,
    flexDirection: 'row',
    alignItems: 'center',
    paddingLeft: 4,
    paddingRight: 6,
    borderWidth: 1.5,
    borderColor: 'transparent',
    borderRadius: 22,
    backgroundColor: '#f4f4f5',
  },
  captureInputWrapFocus: {borderColor: colors.brand, backgroundColor: colors.surface},
  captureInput: {flex: 1, height: 40, paddingHorizontal: 12, color: colors.text, fontSize: 13},
  captureButton: {
    width: 32,
    height: 32,
    borderRadius: 16,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.brand,
  },
  importContext: {
    maxWidth: 760,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    marginTop: 8,
    paddingHorizontal: 10,
  },
  importText: {flex: 1, fontSize: 11, color: colors.blue},
  clearImport: {fontSize: 11, color: colors.muted},
  toolbar: {
    minHeight: 60,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 14,
    paddingHorizontal: 18,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  views: {flexDirection: 'row', alignSelf: 'stretch'},
  viewTab: {
    minWidth: 104,
    minHeight: 44,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 7,
    paddingHorizontal: 14,
    borderBottomWidth: 2,
    borderBottomColor: 'transparent',
  },
  viewTabOn: {borderBottomColor: colors.brand},
  viewTabText: {fontSize: 12.5, color: colors.muted, fontWeight: typography.weight.medium},
  viewTabTextOn: {color: colors.text, fontWeight: typography.weight.bold},
  viewCount: {
    minWidth: 20,
    height: 20,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 5,
    borderRadius: 6,
    backgroundColor: colors.surface2,
  },
  viewCountOn: {backgroundColor: colors.brandSoft},
  viewCountText: {fontSize: 10, color: colors.muted, fontWeight: typography.weight.bold},
  viewCountTextOn: {color: colors.brandStrong},
  weekFilters: {flexDirection: 'row', alignItems: 'center', gap: 6},
  dateFilterWrap: {minWidth: 118, maxWidth: 150},
  weekChip: {
    height: 30,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 10,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: 7,
    backgroundColor: colors.surface,
  },
  weekChipOn: {borderColor: '#f2b8b5', backgroundColor: colors.brandSoft},
  weekChipText: {fontSize: 11, color: colors.muted, fontWeight: typography.weight.medium},
  weekChipTextOn: {color: colors.brandStrong, fontWeight: typography.weight.bold},
  tableHead: {
    height: 38,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 18,
    backgroundColor: '#fbfbfc',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  headText: {fontSize: 10.5, color: colors.muted, fontWeight: typography.weight.bold},
  list: {flex: 1},
  listContent: {paddingBottom: 20},
  row: {
    minHeight: 72,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 18,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
    backgroundColor: colors.surface,
  },
  colTask: {flex: 1.55, minWidth: 170},
  colWeek: {width: 78},
  colOwner: {width: 96},
  colHours: {width: 62},
  colDeliverable: {flex: 1.05, minWidth: 130},
  colStatus: {width: 92},
  itemTitleRow: {flexDirection: 'row', alignItems: 'center', gap: 7},
  itemTitle: {
    flexShrink: 1,
    fontSize: 13.5,
    color: colors.text,
    fontWeight: typography.weight.medium,
  },
  priorityDot: {width: 6, height: 6, borderRadius: 3, backgroundColor: colors.brand},
  itemSource: {fontSize: 11, color: colors.muted, marginTop: 4},
  cellText: {fontSize: 12, color: colors.text2},
  deliverable: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.medium},
  deliverableType: {fontSize: 10.5, color: colors.muted, marginTop: 3},
  pill: {
    alignSelf: 'flex-start',
    minHeight: 25,
    justifyContent: 'center',
    paddingHorizontal: 8,
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 7,
  },
  pillText: {fontSize: 10.5, fontWeight: typography.weight.bold},
  center: {
    flex: 1,
    minHeight: 240,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
    padding: 24,
  },
  emptyTitle: {fontSize: 14, color: colors.text2, fontWeight: typography.weight.medium},
  emptyText: {fontSize: 11.5, color: colors.muted},
  retry: {fontSize: 12.5, color: colors.blue, fontWeight: typography.weight.bold},
  editorLayer: {
    position: 'absolute',
    top: 0,
    right: 0,
    bottom: 0,
    left: 0,
    zIndex: 20,
    flexDirection: 'row',
    justifyContent: 'flex-end',
    backgroundColor: 'rgba(24,24,27,0.18)',
  },
  editorDismiss: {flex: 1},
  editor: {
    width: 440,
    maxWidth: '100%',
    height: '100%',
    borderLeftWidth: StyleSheet.hairlineWidth,
    borderLeftColor: colors.border,
    backgroundColor: colors.surface,
  },
  editorHead: {
    minHeight: 76,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 18,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  editorEyebrow: {fontSize: 10.5, color: colors.brandStrong, fontWeight: typography.weight.bold},
  editorTitle: {fontSize: 17, color: colors.text, fontWeight: typography.weight.bold, marginTop: 2},
  editorClose: {
    width: 32,
    height: 32,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: 8,
    backgroundColor: colors.surface2,
  },
  editorCloseText: {fontSize: 23, lineHeight: 24, color: colors.text2},
  sourceBanner: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    marginHorizontal: 18,
    marginTop: 14,
    padding: 10,
    borderRadius: 8,
    backgroundColor: '#eef4ff',
  },
  sourceBannerText: {
    flex: 1,
    fontSize: 11.5,
    color: '#254b87',
    fontWeight: typography.weight.medium,
  },
  editorBody: {padding: 18, paddingBottom: 28, gap: 13},
  field: {gap: 6},
  fieldLabel: {fontSize: 11.5, color: colors.text2, fontWeight: typography.weight.medium},
  input: {
    height: 40,
    paddingHorizontal: 11,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: 8,
    backgroundColor: colors.surface,
    color: colors.text,
    fontSize: 13,
  },
  textarea: {paddingTop: 10, textAlignVertical: 'top'},
  editorFooter: {
    minHeight: 66,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 18,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  editorFooterRight: {flexDirection: 'row', gap: 8},
  cancelButton: {
    height: 38,
    justifyContent: 'center',
    paddingHorizontal: 14,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: 8,
  },
  cancelText: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  saveButton: {
    height: 38,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 15,
    borderRadius: 8,
    backgroundColor: colors.brand,
  },
  saveText: {fontSize: 12.5, color: '#fff', fontWeight: typography.weight.bold},
  deleteButton: {height: 38, justifyContent: 'center', paddingHorizontal: 10},
  deleteText: {fontSize: 12.5, color: colors.red, fontWeight: typography.weight.medium},
  claimList: {paddingHorizontal: 24, paddingVertical: 18},
  claimCount: {fontSize: 12, lineHeight: 17, color: colors.muted, marginBottom: 4},
  claimRow: {
    minHeight: 126,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 20,
    paddingVertical: 18,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  claimRowCompact: {alignItems: 'flex-start', flexDirection: 'column', gap: 12},
  taskMain: {flex: 1, minWidth: 0, gap: 6},
  titleLine: {flexDirection: 'row', alignItems: 'center', flexWrap: 'wrap', gap: 8},
  taskTitle: {fontSize: 15, lineHeight: 21, fontWeight: typography.weight.bold, color: colors.text},
  priority: {
    fontSize: 10.5,
    lineHeight: 15,
    color: colors.red,
    backgroundColor: 'rgba(239,68,68,0.08)',
    borderRadius: 5,
    paddingHorizontal: 6,
    paddingVertical: 1,
  },
  details: {fontSize: 13, lineHeight: 18, color: colors.text2, maxWidth: 760},
  metaWrap: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    flexWrap: 'wrap',
    gap: 16,
    marginTop: 4,
  },
  meta: {gap: 1, minWidth: 80},
  metaLabel: {fontSize: 10.5, lineHeight: 14, color: colors.muted},
  metaValue: {fontSize: 12, lineHeight: 17, color: colors.text2},
  claim: {
    minWidth: 92,
    height: 38,
    borderRadius: radii.control,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 7,
    paddingHorizontal: 14,
    backgroundColor: colors.brand,
  },
  claimPressed: {backgroundColor: colors.brandStrong},
  claimText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
  error: {fontSize: 13, lineHeight: 18, color: colors.red, textAlign: 'center'},
  empty: {fontSize: 14, color: colors.text2},
  emptyIcon: {
    width: 42,
    height: 42,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'rgba(22,163,74,0.10)',
  },
  batchLink: {height: 44, justifyContent: 'center'},
  batchLinkText: {fontSize: 12.5, color: colors.brand, fontWeight: typography.weight.medium},
  batchBackdrop: {
    flex: 1,
    backgroundColor: 'rgba(17,17,20,0.42)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 20,
  },
  batchSheet: {
    width: '100%',
    maxWidth: 480,
    backgroundColor: colors.surface,
    borderRadius: 14,
    padding: 18,
    gap: 10,
  },
  batchTitle: {fontSize: 15.5, fontWeight: typography.weight.bold, color: colors.text},
  batchHint: {fontSize: 12.5, color: colors.text2},
  batchInput: {
    minHeight: 140,
    maxHeight: 280,
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    padding: 12,
    fontSize: 13.5,
    color: colors.text,
    textAlignVertical: 'top',
  },
  batchFoot: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10, marginTop: 4},
  batchCancel: {height: 38, justifyContent: 'center', paddingHorizontal: 14},
  batchCancelText: {fontSize: 13, color: colors.text2},
  batchSubmit: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    height: 38,
    paddingHorizontal: 16,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
    justifyContent: 'center',
  },
  batchSubmitText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
  dispatchBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 12,
    height: 34,
    borderRadius: 8,
    borderWidth: 1,
    borderColor: colors.brand,
    marginRight: 8,
  },
  dispatchPressed: {backgroundColor: colors.brandSoft},
  dispatchBtnText: {fontSize: 12.5, color: colors.brand, fontWeight: typography.weight.bold},
  dispatchTaskTitle: {fontSize: 13, color: colors.text2},
  dateRow: {flexDirection: 'row', alignItems: 'center', gap: 6},
  dateRowLabel: {fontSize: 13, color: colors.text2, marginRight: 4},
  dateArrow: {
    width: 28,
    height: 28,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  dateValue: {
    minWidth: 52,
    textAlign: 'center',
    fontSize: 13.5,
    color: colors.text,
    fontWeight: typography.weight.bold,
  },
  dispatchList: {maxHeight: 260},
  dispatchRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 9,
    paddingHorizontal: 10,
    borderRadius: 8,
  },
  dispatchRowOn: {backgroundColor: colors.brandSoft},
  dispatchDot: {width: 14, height: 14, borderRadius: 7, borderWidth: 2, borderColor: colors.border},
  dispatchDotOn: {borderColor: colors.brand, backgroundColor: colors.brand},
  dispatchName: {flex: 1, fontSize: 13.5, color: colors.text},
  dispatchNameOn: {fontWeight: typography.weight.bold},
  dispatchHoursRow: {flexDirection: 'row', alignItems: 'center', gap: 10},
  dispatchHoursLabel: {fontSize: 13, color: colors.text2},
  dispatchHoursInput: {
    width: 90,
    height: 36,
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    fontSize: 13.5,
    color: colors.text,
  },
  hourChips: {flexDirection: 'row', gap: 6, marginTop: 8},
  inboxMain: {flex: 1, minWidth: 0},
  checkbox: {
    width: 18,
    height: 18,
    borderRadius: 5,
    borderWidth: 1.5,
    borderColor: colors.border,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface,
  },
  checkboxOn: {borderColor: colors.brand, backgroundColor: colors.brand},
  sourceTag: {
    minHeight: 24,
    justifyContent: 'center',
    paddingHorizontal: 8,
    borderRadius: 7,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    backgroundColor: colors.surface2,
  },
  sourceTagText: {fontSize: 10.5, color: colors.text2, fontWeight: typography.weight.medium},
  trashBtn: {
    width: 34,
    height: 34,
    alignItems: 'center',
    justifyContent: 'center',
    borderRadius: 8,
  },
  batchBar: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'flex-end',
    gap: 10,
    paddingHorizontal: 18,
    paddingVertical: 8,
    backgroundColor: '#fff7f6',
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  batchDeleteBtn: {
    height: 32,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 12,
    borderRadius: 8,
    backgroundColor: colors.red,
  },
  batchDeleteText: {fontSize: 12, color: '#fff', fontWeight: typography.weight.bold},
  deleteSubmit: {backgroundColor: colors.red},
  hourChip: {
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: 999,
    borderWidth: 1,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  hourChipOn: {borderColor: colors.brand, backgroundColor: colors.brandSoft},
  hourChipText: {fontSize: 12, color: colors.text2},
  hourChipTextOn: {color: colors.brand, fontWeight: typography.weight.bold},
  deptFilterRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 20,
    paddingVertical: 8,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  deptRowLabel: {fontSize: 11, color: colors.text2, fontWeight: typography.weight.medium},
  editorDeptChips: {flexDirection: 'row', flexWrap: 'wrap', gap: 6},
  deptReadonly: {fontSize: 13, color: colors.text},
  deptChips: {flexDirection: 'row', gap: 6},
  deptChip: {
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: 999,
    borderWidth: 1,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  deptChipOn: {borderColor: colors.brand, backgroundColor: colors.brandSoft},
  deptChipText: {fontSize: 11.5, color: colors.text2},
  deptChipTextOn: {color: colors.brand, fontWeight: typography.weight.bold},
  deptTag: {
    maxWidth: 120,
    minHeight: 24,
    justifyContent: 'center',
    paddingHorizontal: 8,
    borderRadius: 7,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    backgroundColor: colors.surface2,
  },
  deptTagText: {fontSize: 10.5, color: colors.muted, fontWeight: typography.weight.medium},
  sourceLine: {flexDirection: 'row', alignItems: 'center', gap: 6},
});
