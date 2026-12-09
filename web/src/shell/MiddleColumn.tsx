import React, {useState} from 'react';
import {
  ActivityIndicator,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import {colors, radii, typography} from '../theme/tokens';
import {Avatar} from '../components/Avatar';
import {Icon} from '../components/Icon';
import {
  Task,
  taskEffectiveDue,
  taskStatusTag,
  taskTagText,
  isoLocalMonthDayHm,
  isoLocalDate,
  taskScheduleLabel,
  ViewerRole,
} from '../data/model';
import {recurStatus} from '../data/recurStatus';
import {useMemberName} from '../data/names';
import {
  currentMonday,
  PlanItem,
  usePlanReview,
  useWeekPlan,
  weekdayLabel,
  weekOfDate,
} from '../data/plan';
import {
  buildMyTaskBuckets,
  pickMyTaskBucket,
  planDateOf,
  taskAssignees,
  type MyTaskStatus,
  type TimeRange,
} from '../data/myTasksView';
import {ErrorBoundary} from '../components/ErrorBoundary';
import {useI18n} from '../i18n';
import {DynamicText} from '../shared/i18n/dynamicText';
import {recordUi} from '../shared/ui/recordUi';
function TimeRangeBar({
  range,
  onRange,
  customDate,
  onCustomDate,
}: {
  range: TimeRange;
  onRange: (r: TimeRange) => void;
  customDate: string;
  onCustomDate: (d: string) => void;
}) {
  const {t} = useI18n();
  const ranges: {
    key: TimeRange;
    label: string;
  }[] = [
    {key: 'today', label: t('range.today')},
    {key: 'week', label: t('range.week')},
    {key: 'month', label: t('range.month')},
    {key: 'all', label: t('range.all')},
  ];
  const custom = !!customDate;
  return (
    <View style={styles.timeBarWrap}>
      <View style={styles.timeBar}>
        {ranges.map((r) => (
          <Pressable
            key={r.key}
            onPress={() => {
              onCustomDate('');
              onRange(r.key);
            }}
            style={[styles.timeChip, !custom && range === r.key && styles.timeChipOn]}
          >
            <Text
              numberOfLines={1}
              style={[styles.timeChipText, !custom && range === r.key && styles.timeChipTextOn]}
            >
              {r.label}
            </Text>
          </Pressable>
        ))}
      </View>
      {Platform.OS === 'web' ? (
        <View style={[styles.datePickerWrap, custom && styles.datePickerWrapOn]}>
          <Icon name="calendar" size={13} color={custom ? colors.brand : colors.muted} />
          {custom ? (
            <Text style={styles.datePickerText} numberOfLines={1}>
              {shortMonthDay(customDate)}
            </Text>
          ) : null}
          <input
            type="date"
            value={customDate}
            aria-label={t('range.pickDate')}
            title={t('range.pickDate')}
            onChange={(e) => onCustomDate(e.target.value)}
            onClick={(e) => {
              try {
                (e.currentTarget as any).showPicker?.();
              } catch {}
            }}
            style={
              {
                position: 'absolute',
                top: 0,
                left: 0,
                width: '100%',
                height: '100%',
                opacity: 0,
                border: 'none',
                padding: 0,
                margin: 0,
                cursor: 'pointer',
              } as any
            }
          />
          {custom ? (
            <Pressable
              onPress={() => onCustomDate('')}
              hitSlop={6}
              style={styles.datePickerClear}
              accessibilityLabel={t('common.clear')}
            >
              <Icon name="close" size={12} color={colors.muted} />
            </Pressable>
          ) : null}
        </View>
      ) : null}
    </View>
  );
}
function shortMonthDay(ymd: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd || '');
  return m ? `${Number(m[2])}/${Number(m[3])}` : ymd;
}
export function MiddleColumn({
  role,
  me,
  tasks,
  live,
  liveNote,
  onTask,
  planMode,
  onPlanItem,
  planWeekOf,
  taskHasMore,
  taskLoadingMore,
  onLoadMoreTasks,
  taskLoadError,
  onRetryTasks,
}: {
  role: ViewerRole;
  me: string;
  planMode?: boolean;
  onPlanItem?: (item: PlanItem, mode: 'owner' | 'manager') => void;
  planWeekOf?: string;
  taskHasMore?: boolean;
  taskLoadingMore?: boolean;
  onLoadMoreTasks?: () => void;
  taskLoadError?: boolean;
  onRetryTasks?: () => void;
  tasks: Task[];
  live: boolean;
  liveNote?: string;
  onTask?: (t: Task) => void;
}) {
  const {t} = useI18n();
  const planWeek = planWeekOf || weekOfDate(currentMonday());
  const planWeekData = useWeekPlan(planWeek, !!planMode);
  const planPending: Task[] = (planMode ? planWeekData.data?.items || [] : [])
    .filter((it) => it.plan_status === 'plan_pending' || it.plan_status === 'returned')
    .map(
      (it) =>
        ({
          id: it.id,
          message: it.title,
          status: 'open',
          assignees: [me],
          due_at: it.due_at,
          plan_status: it.plan_status,
          estimate_hours: it.estimate_hours,
          plan_date: it.plan_date,
          quadrant: it.quadrant,
          deliverable_expected: it.deliverable_expected,
        }) as Task,
    );
  const isManagerRole = role === 'manager' || role === 'boss';
  const reviewData = usePlanReview(planWeek, !!planMode && isManagerRole);
  const subReviews: Task[] = (((reviewData.data as any)?.subordinates || []) as any[]).flatMap(
    (s) =>
      ((s.items || []) as any[])
        .filter((it) => it.plan_status === 'plan_pending')
        .map(
          (it) =>
            ({
              id: it.id,
              message: it.title,
              status: 'open',
              assignees: [s.user],
              plan_status: 'plan_pending',
              estimate_hours: it.estimate_hours,
              plan_date: it.plan_date,
              quadrant: it.quadrant,
            }) as Task,
        ),
  );
  const planItemMap = new Map<
    string,
    {
      item: PlanItem;
      mode: 'owner' | 'manager';
    }
  >();
  (planMode ? planWeekData.data?.items || [] : []).forEach((it) => {
    if (it.plan_status === 'plan_pending' || it.plan_status === 'returned')
      planItemMap.set(it.id, {item: it, mode: 'owner'});
  });
  (((reviewData.data as any)?.subordinates || []) as any[]).forEach((s) =>
    ((s.items || []) as any[]).forEach((it) => {
      if (it.plan_status === 'plan_pending')
        planItemMap.set(it.id, {item: {...it, owner: s.user} as PlanItem, mode: 'manager'});
    }),
  );
  const [timeRange, setTimeRange] = useState<TimeRange>('week');
  const [customDate, setCustomDate] = useState('');
  return (
    <View style={styles.col}>
      <View style={styles.head}>
        <View style={styles.titleRow}>
          <Text style={styles.title}>{t('wb.title')}</Text>
          {!live ? (
            <View style={styles.demo}>
              <Text style={styles.demoText}>
                {t('wb.demo')}
                {liveNote ? ` · ${liveNote}` : ''}
              </Text>
            </View>
          ) : (
            <View style={[styles.demo, styles.liveTag]}>
              <View style={styles.liveDot} />
              <Text style={[styles.demoText, styles.liveTagText]}>{t('wb.live')}</Text>
            </View>
          )}
        </View>
      </View>

      <TimeRangeBar
        range={timeRange}
        onRange={setTimeRange}
        customDate={customDate}
        onCustomDate={setCustomDate}
      />

      <ScrollView
        style={styles.body}
        contentContainerStyle={styles.bodyContent}
        scrollEventThrottle={200}
        onScroll={({nativeEvent}) => {
          const remaining =
            nativeEvent.contentSize.height -
            nativeEvent.layoutMeasurement.height -
            nativeEvent.contentOffset.y;
          if (remaining < 180 && taskHasMore && !taskLoadingMore) onLoadMoreTasks?.();
        }}
      >
        <ErrorBoundary
          name="TaskTab"
          title={t('task.sectionCrashed')}
          retryLabel={t('common.retry')}
          onRetry={onRetryTasks}
          resetKeys={[tasks, timeRange, customDate]}
        >
          <TaskTab
            tasks={tasks}
            me={me}
            onTask={onTask}
            viewMode="received"
            timeRange={timeRange}
            customDate={customDate}
            planPending={planPending}
            subReviews={subReviews}
            planItemMap={planItemMap}
            onPlanItem={onPlanItem}
            loadError={taskLoadError}
            onRetry={onRetryTasks}
          />
        </ErrorBoundary>
        {taskLoadingMore ? (
          <View style={styles.pageFooter}>
            <ActivityIndicator color={colors.brand} />
          </View>
        ) : null}
      </ScrollView>
    </View>
  );
}
function TaskTab({
  tasks,
  me,
  onTask,
  viewMode = 'received',
  deptUsernames,
  timeRange,
  customDate,
  planPending = [],
  subReviews = [],
  planItemMap,
  onPlanItem,
  loadError,
  onRetry,
}: {
  tasks: Task[];
  me: string;
  onTask?: (t: Task) => void;
  viewMode?: 'sent' | 'received' | 'dept';
  loadError?: boolean;
  onRetry?: () => void;
  deptUsernames?: string[];
  timeRange: TimeRange;
  customDate: string;
  planPending?: Task[];
  subReviews?: Task[];
  planItemMap?: Map<
    string,
    {
      item: PlanItem;
      mode: 'owner' | 'manager';
    }
  >;
  onPlanItem?: (item: PlanItem, mode: 'owner' | 'manager') => void;
}) {
  const {t, locale} = useI18n();
  const [status, setStatus] = useState<MyTaskStatus>('open');
  const nameOf = useMemberName();
  const actionableIds = new Set<string>();
  const buckets = buildMyTaskBuckets({
    tasks,
    me,
    viewMode,
    deptUsernames,
    timeRange,
    customDate,
    actionableIds,
    planPending,
    subReviews,
  });
  const {scoped, open, pending, done} = buckets;
  const shown = pickMyTaskBucket(buckets, status);
  return (
    <>
      <View style={styles.statCard}>
        {[
          {k: viewMode === 'sent' ? t('task.sent') : t('task.received'), v: String(scoped.length)},
          {k: t('task.open'), v: String(open.length)},
          {k: t('task.pending'), v: String(pending.length)},
          {k: t('task.done'), v: String(done.length)},
        ].map((it, i) => (
          <View key={it.k} style={[styles.statCell, i === 3 && styles.statLast]}>
            <Text style={styles.statV}>{it.v}</Text>
            <Text style={styles.statK}>{it.k}</Text>
          </View>
        ))}
      </View>

      <View style={styles.filterRow}>
        {(
          [
            {k: 'open', label: t('task.open')},
            {k: 'pending', label: t('task.pending')},
            {k: 'done', label: t('task.done')},
            {k: 'all', label: t('task.all')},
          ] as const
        ).map((f) => (
          <Pressable
            key={f.k}
            onPress={() => setStatus(f.k)}
            style={[styles.filterChip, status === f.k && styles.filterChipOn]}
          >
            <Text style={[styles.filterText, status === f.k && styles.filterTextOn]}>
              {f.label}
            </Text>
          </Pressable>
        ))}
      </View>

      {loadError ? (
        <View style={styles.loadError}>
          <Text style={styles.emptyText}>{t('task.loadFailed')}</Text>
          {onRetry ? (
            <Pressable onPress={onRetry} accessibilityRole="button" style={styles.retryBtn}>
              <Text style={styles.retryText}>{t('common.retry')}</Text>
            </Pressable>
          ) : null}
        </View>
      ) : !shown.length ? (
        <Empty text={t('task.emptyFiltered')} />
      ) : null}
      {shown.map((tk) => {
        const tag =
          tk.plan_status === 'plan_pending'
            ? {label: t('plan.status.plan_pending'), fg: '#b45309', bg: 'rgba(245,158,11,.14)'}
            : tk.plan_status === 'returned'
              ? {label: t('plan.status.returned'), fg: '#b91c1c', bg: 'rgba(239,68,68,.12)'}
              : taskStatusTag(tk);
        const planMeta = planItemMap?.get(tk.id);
        const approve = actionableIds.has(tk.id) || planMeta?.mode === 'manager';
        const slotLabel = taskScheduleLabel(tk);
        const eff = taskEffectiveDue(tk);
        const isPlanT = !!tk.plan_kind || tk.estimate_hours != null;
        const planEffDay = isPlanT
          ? (tk.progress_state === 'delayed' || tk.progress_state === 'blocked') &&
            tk.progress_expected_at
            ? isoLocalDate(tk.progress_expected_at)
            : planDateOf(tk)
          : '';
        const planSeg = isPlanT
          ? [
              planEffDay
                ? `${weekdayLabel(planEffDay, locale)} ${planEffDay.slice(5).replace('-', '/')}`
                : '',
              tk.estimate_hours != null ? `${Math.round((tk.estimate_hours || 0) * 10) / 10}H` : '',
            ]
              .filter(Boolean)
              .join(' ')
          : '';
        const dueSeg = isPlanT
          ? planSeg || t('task.noDue')
          : eff
            ? `${t('task.due')} ${isoLocalMonthDayHm(eff.iso)}`
            : t('task.noDue');
        const meta = [
          slotLabel,
          dueSeg,
          taskAssignees(tk).length ? taskAssignees(tk).map(nameOf).join('、') : '',
        ]
          .filter(Boolean)
          .join(' · ');
        return (
          <Pressable
            key={tk.id}
            style={styles.taskRow}
            onPress={() => (planMeta ? onPlanItem?.(planMeta.item, planMeta.mode) : onTask?.(tk))}
          >
            <View style={styles.rowMain}>
              <DynamicText
                value={tk.message}
                locale={locale}
                style={styles.taskTitle}
                numberOfLines={1}
              />
              <View style={{flexDirection: 'row', alignItems: 'center', gap: 4, marginTop: 3}}>
                {taskAssignees(tk)
                  .slice(0, 3)
                  .map((a) => (
                    <Avatar key={a} name={nameOf(a)} username={a} size={16} />
                  ))}
                <Text style={styles.rowSub}>{meta}</Text>
              </View>
            </View>
            <View style={{alignItems: 'flex-end', gap: 4}}>
              <View style={{flexDirection: 'row', alignItems: 'center', gap: 4}}>
                {(() => {
                  const r = recurStatus(tk);
                  if (r.kind === 'none') return null;
                  const stopped = r.kind === 'stopped';
                  return (
                    <View
                      style={[
                        styles.chip,
                        {
                          backgroundColor: stopped
                            ? 'rgba(100,116,139,.14)'
                            : 'rgba(37,99,235,.12)',
                        },
                      ]}
                    >
                      <Text
                        style={[styles.chipText, {color: stopped ? colors.muted : colors.blue}]}
                      >
                        {t(
                          r.kind === 'active'
                            ? 'task.repeatActive'
                            : stopped
                              ? 'task.repeatStoppedBadge'
                              : 'task.repeatBadge',
                        )}
                      </Text>
                    </View>
                  );
                })()}
                <View style={[styles.chip, {backgroundColor: tag.bg}]}>
                  <Text style={[styles.chipText, {color: tag.fg}]}>
                    {taskTagText(tag.label, t)}
                  </Text>
                </View>
              </View>
              {approve ? <Text style={styles.approveHint}>{t('task.needApprove')}</Text> : null}
            </View>
          </Pressable>
        );
      })}
    </>
  );
}
function Empty({text}: {text: string}) {
  return (
    <View style={styles.empty}>
      <Icon name="calendar" size={26} color="#cfcfd6" />
      <Text style={styles.emptyText}>{text}</Text>
    </View>
  );
}
const styles = StyleSheet.create({
  col: {
    width: '100%',
    flex: 1,
    minHeight: 0,
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: colors.border,
    backgroundColor: '#fbfbfd',
  },
  head: {paddingHorizontal: 14, paddingTop: 16, paddingBottom: 10},
  titleRow: {flexDirection: 'row', alignItems: 'center', gap: 8, marginBottom: 12},
  title: {fontSize: 16, fontWeight: typography.weight.bold, color: colors.text, letterSpacing: 0.2},
  demo: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    backgroundColor: colors.surface2,
    borderRadius: radii.badge,
    paddingHorizontal: 7,
    paddingVertical: 2,
  },
  demoText: {fontSize: 10, color: colors.muted},
  liveTag: {backgroundColor: 'rgba(22,163,74,.12)'},
  liveDot: {width: 5, height: 5, borderRadius: 3, backgroundColor: '#16a34a'},
  liveTagText: {color: '#15803d', fontWeight: typography.weight.medium},
  timeBarWrap: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 12,
    paddingTop: 6,
    paddingBottom: 10,
  },
  timeBar: {flex: 1, flexDirection: 'row', backgroundColor: '#ececef', borderRadius: 9, padding: 3},
  timeChip: {
    flex: 1,
    minWidth: 0,
    paddingVertical: 7,
    paddingHorizontal: 2,
    borderRadius: 7,
    alignItems: 'center',
  },
  timeChipOn: {
    backgroundColor: colors.surface,
    ...Platform.select({web: {boxShadow: '0 1px 2px rgba(15,23,42,0.08)'} as any, default: {}}),
  },
  timeChipText: {
    fontSize: 11.5,
    color: colors.text2,
    ...Platform.select({web: {whiteSpace: 'nowrap'} as any, default: {}}),
  },
  timeChipTextOn: {color: colors.text, fontWeight: typography.weight.medium},
  datePickerWrap: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: 9,
    paddingHorizontal: 10,
    alignSelf: 'stretch',
    justifyContent: 'center',
    position: 'relative',
  },
  datePickerWrapOn: {borderColor: colors.brand, backgroundColor: colors.brandSoft},
  datePickerText: {fontSize: 12, color: colors.brand, fontWeight: typography.weight.medium},
  datePickerClear: {position: 'relative', zIndex: 1},
  filterRow: {
    flexDirection: 'row',
    backgroundColor: '#ececef',
    borderRadius: 8,
    marginBottom: 10,
    padding: 3,
  },
  filterChip: {flex: 1, paddingVertical: 6, borderRadius: 6, alignItems: 'center'},
  filterChipOn: {
    backgroundColor: colors.surface,
    ...Platform.select({web: {boxShadow: '0 1px 2px rgba(15,23,42,0.08)'} as any, default: {}}),
  },
  filterText: {fontSize: 12, color: colors.text2},
  filterTextOn: {color: colors.text, fontWeight: typography.weight.medium},
  empty: {alignItems: 'center', gap: 10, paddingTop: 56},
  loadError: {alignItems: 'center', gap: 10, paddingTop: 40},
  retryBtn: {
    paddingVertical: 6,
    paddingHorizontal: 14,
    borderRadius: 6,
    backgroundColor: colors.brand,
  },
  retryText: {fontSize: 12, color: '#fff', fontWeight: typography.weight.medium},
  emptyText: {fontSize: 12.5, color: colors.muted},
  body: {flex: 1},
  bodyContent: {paddingHorizontal: 12, paddingBottom: 16, paddingTop: 8, gap: 2},
  statCard: {
    flexDirection: 'row',
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: '#ececed',
    borderRadius: radii.card,
    marginBottom: 12,
    ...Platform.select({web: {boxShadow: '0 1px 3px rgba(15,23,42,0.04)'} as any, default: {}}),
  },
  statCell: {
    flex: 1,
    alignItems: 'center',
    paddingVertical: 12,
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: '#f0f0f2',
  },
  statLast: {borderRightWidth: 0},
  statV: {...recordUi.metaV, fontSize: 17},
  statK: {...recordUi.metaK, marginTop: 3},
  pageFooter: {minHeight: 44, alignItems: 'center', justifyContent: 'center'},
  rowMain: {flex: 1, minWidth: 0},
  rowSub: {fontSize: 11, color: colors.muted, marginTop: 1},
  chip: {borderRadius: radii.pill, paddingHorizontal: 8, paddingVertical: 3},
  chipText: {fontSize: 11, fontWeight: typography.weight.medium},
  taskRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    paddingVertical: 11,
    paddingHorizontal: 12,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    marginBottom: 8,
  },
  taskTitle: {fontSize: 13, fontWeight: typography.weight.medium, color: colors.text},
  approveHint: {fontSize: 10, color: colors.brand, fontWeight: typography.weight.medium},
});
