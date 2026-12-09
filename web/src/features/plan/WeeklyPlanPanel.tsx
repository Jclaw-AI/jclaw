import React, {useEffect, useRef, useState} from 'react';
import {ActivityIndicator, Pressable, ScrollView, StyleSheet, Text, View} from 'react-native';
import {useMutation, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {RetroPanel} from './RetroPanel';
import {useI18n} from '../../i18n';
import {DynamicText} from '../../shared/i18n/dynamicText';
import {setPlanDayOrder} from '../../shared/api/endpoints';
import {
  DAILY_HOURS,
  PlanItem,
  PlanQuadrant,
  PlanStatus,
  QUADRANTS,
  slotLabel,
  todayYmdJst,
  useWeekPlan,
  usePlanMutations,
  weekCapacity,
  weekdayLabel,
} from '../../data/plan';
import {friendlyError} from '../../data/friendlyError';
const STATUS_TINT: Record<
  PlanStatus,
  {
    bg: string;
    fg: string;
  }
> = {
  draft: {bg: colors.surface2, fg: colors.muted},
  plan_pending: {bg: 'rgba(245,158,11,.14)', fg: '#b45309'},
  approved: {bg: 'rgba(22,163,74,.12)', fg: '#15803d'},
  returned: {bg: 'rgba(239,68,68,.12)', fg: '#b91c1c'},
};
function round1(n: number): number {
  return Math.round((n || 0) * 10) / 10;
}
export function WeeklyPlanPanel({
  me,
  weekOf,
  demo,
  onNew,
  onPrevWeek,
  onNextWeek,
  onOpenItem,
  onInsertDay,
  user,
  readOnly,
  focusDate,
}: {
  me: string;
  weekOf: string;
  demo?: boolean;
  onNew: () => void;
  onPrevWeek?: () => void;
  onNextWeek?: () => void;
  onOpenItem?: (item: PlanItem) => void;
  onInsertDay?: (date: string, remain: number) => void;
  user?: string;
  readOnly?: boolean;
  focusDate?: string;
}) {
  const {t, locale} = useI18n();
  const [view, setView] = useState<'plan' | 'retro'>('plan');
  const [doneOpen, setDoneOpen] = useState<Set<string>>(new Set());
  const {data, isLoading} = useWeekPlan(weekOf, !demo, user);
  const scrollRef = useRef<ScrollView>(null);
  const dayNodes = useRef<Map<string, any>>(new Map());
  const scrollToDay = (key: string) => {
    const node: any = dayNodes.current.get(key);
    if (!node) return;
    if (typeof node.scrollIntoView === 'function') {
      node.scrollIntoView({block: 'start', behavior: 'smooth'});
      return;
    }
    const sv: any = scrollRef.current;
    if (sv && typeof node.measureLayout === 'function') {
      const target = typeof sv.getInnerViewNode === 'function' ? sv.getInnerViewNode() : sv;
      node.measureLayout(
        target,
        (_x: number, y: number) => sv.scrollTo({y: Math.max(0, y - 8), animated: true}),
        () => {},
      );
    }
  };
  useEffect(() => {
    if (!focusDate) return;
    setDoneOpen((prev) => (prev.has(focusDate) ? prev : new Set(prev).add(focusDate)));
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      raf2 = requestAnimationFrame(() => scrollToDay(focusDate));
    });
    const timer = setTimeout(() => scrollToDay(focusDate), 180);
    return () => {
      cancelAnimationFrame(raf1);
      cancelAnimationFrame(raf2);
      clearTimeout(timer);
    };
  }, [focusDate, weekOf, isLoading]);
  const {submit} = usePlanMutations(weekOf);
  const qc = useQueryClient();
  const reorder = useMutation({
    mutationFn: (v: {date: string; ids: string[]}) => setPlanDayOrder(v.date, v.ids),
    onSuccess: () => {
      qc.invalidateQueries({queryKey: ['plan-week']});
      qc.invalidateQueries({queryKey: ['tasks']});
    },
  });
  const moveRow = (rows: PlanItem[], date: string, index: number, dir: -1 | 1) => {
    const to = index + dir;
    if (to < 0 || to >= rows.length || reorder.isPending) return;
    const ids = rows.map((r) => r.id);
    [ids[index], ids[to]] = [ids[to], ids[index]];
    reorder.mutate({date, ids});
  };
  const items = data?.items || [];
  const cap = data?.capacity;
  const dist = data?.distribution;
  const planned = cap?.planned_hours ?? items.reduce((s, it) => s + (it.estimate_hours || 0), 0);
  const capacity = weekCapacity(cap?.working_days);
  const over = planned > capacity;
  const pct = capacity > 0 ? Math.min(100, Math.round((planned / capacity) * 100)) : 0;
  const pendingCount = items.filter(
    (it) => it.plan_status === 'draft' || it.plan_status === 'returned',
  ).length;
  const distOrder: PlanQuadrant[] = ['core', 'growth', 'chore', 'explore'];
  const distTotal = dist ? distOrder.reduce((s, q) => s + (dist[q]?.hours || 0), 0) : 0;
  const today = todayYmdJst();
  const dayList = data?.days && data.days.length ? data.days : null;
  const matched = new Set<string>();
  const groups: {
    key: string;
    weekday: string;
    dateMD: string;
    holiday: boolean;
    hours: number;
    rows: PlanItem[];
  }[] = [];
  if (dayList) {
    for (const d of dayList) {
      const rows = items
        .filter((it) => (it.plan_date || '').slice(0, 10) === d.date)
        .slice()
        .sort((a, b) => {
          if (!!a.slot_overflow !== !!b.slot_overflow) return a.slot_overflow ? 1 : -1;
          if (a.slot_start && b.slot_start)
            return a.slot_start < b.slot_start ? -1 : a.slot_start > b.slot_start ? 1 : 0;
          if (a.slot_start || b.slot_start) return a.slot_start ? -1 : 1;
          if (a.day_order != null && b.day_order != null) return a.day_order - b.day_order;
          return 0;
        });
      rows.forEach((it) => matched.add(it.id));
      groups.push({
        key: d.date,
        weekday: weekdayLabel(d.date, locale),
        dateMD: d.date.slice(5).replace('-', '/'),
        holiday: !!d.is_holiday,
        hours: rows.reduce((s, it) => s + (it.estimate_hours || 0), 0),
        rows,
      });
    }
  }
  const rest = items.filter((it) => !matched.has(it.id));
  if (rest.length || !dayList) {
    groups.push({
      key: '__rest',
      weekday: '',
      dateMD: dayList ? t('plan.unscheduled') : t('plan.weekItems'),
      holiday: false,
      hours: rest.reduce((s, it) => s + (it.estimate_hours || 0), 0),
      rows: rest,
    });
  }
  const md = (s: string) => {
    const p = s.split('-');
    return `${Number(p[1])}/${Number(p[2])}`;
  };
  const weekRange =
    dayList && dayList.length
      ? `${md(dayList[0].date)} – ${md(dayList[dayList.length - 1].date)}`
      : weekOf;
  return (
    <View style={styles.pane}>
      <View style={styles.head}>
        <View style={styles.vtog}>
          <Pressable
            style={[styles.vtogBtn, view === 'plan' && styles.vtogOn]}
            onPress={() => setView('plan')}
          >
            <Text style={[styles.vtogTxt, view === 'plan' && styles.vtogTxtOn]}>
              {t('plan.tabPlan')}
            </Text>
          </Pressable>

          {readOnly ? null : (
            <Pressable
              style={[styles.vtogBtn, view === 'retro' && styles.vtogOn]}
              onPress={() => setView('retro')}
            >
              <Text style={[styles.vtogTxt, view === 'retro' && styles.vtogTxtOn]}>
                {t('plan.retro')}
              </Text>
            </Pressable>
          )}
        </View>
        {onPrevWeek ? (
          <Pressable hitSlop={6} onPress={onPrevWeek}>
            <Icon name="chevronLeft" size={16} color={colors.muted} />
          </Pressable>
        ) : null}
        <Text style={styles.week}>{weekRange}</Text>
        {onNextWeek ? (
          <Pressable hitSlop={6} onPress={onNextWeek}>
            <Icon name="chevronRight" size={16} color={colors.muted} />
          </Pressable>
        ) : null}
        <View style={{flex: 1}} />
        {view === 'plan' && !readOnly ? (
          <Pressable style={styles.newBtn} onPress={onNew}>
            <Icon name="plus" size={14} color="#fff" />
            <Text style={styles.newBtnText}>{t('plan.new')}</Text>
          </Pressable>
        ) : null}
      </View>
      {view === 'retro' && !readOnly ? (
        <RetroPanel weekOf={weekOf} demo={demo} />
      ) : (
        <>
          <ScrollView ref={scrollRef} contentContainerStyle={{padding: 14, gap: 12}}>
            <View style={styles.capCard}>
              <View style={styles.capTop}>
                <Text style={styles.capLabel}>{t('plan.weekHours')}</Text>
                <Text style={styles.capNums}>
                  <Text style={[styles.capBig, over && {color: '#b91c1c'}]}>{round1(planned)}</Text>{' '}
                  / {round1(capacity)}H
                  {over ? (
                    <Text style={{color: '#b91c1c'}}> · {t('plan.over')}</Text>
                  ) : (
                    <Text style={{color: colors.muted}}>
                      {' '}
                      · {t('plan.canAdd', {h: round1(Math.max(0, capacity - planned))})}
                    </Text>
                  )}
                </Text>
              </View>
              <View style={styles.capTrack}>
                <View
                  style={[
                    styles.capFill,
                    {width: `${pct}%`, backgroundColor: over ? '#dc2626' : '#16a34a'},
                  ]}
                />
              </View>
              {dist && distTotal > 0 ? (
                <>
                  <Text style={styles.compLabel}>{t('plan.composition')}</Text>
                  <View style={styles.compBar}>
                    {distOrder.map((q) => {
                      const h = dist[q]?.hours || 0;
                      if (h <= 0) return null;
                      return (
                        <View key={q} style={{flexGrow: h, backgroundColor: QUADRANTS[q].color}} />
                      );
                    })}
                  </View>
                  <View style={styles.legend}>
                    {distOrder.map((q) => (
                      <View key={q} style={styles.legendItem}>
                        <View style={[styles.dot, {backgroundColor: QUADRANTS[q].color}]} />
                        <Text style={styles.legendText}>
                          {t('plan.quad.' + q)} {round1(dist[q]?.hours || 0)}H
                        </Text>
                      </View>
                    ))}
                  </View>
                </>
              ) : null}
            </View>

            {isLoading ? (
              <View style={{padding: 20, alignItems: 'center'}}>
                <ActivityIndicator color={colors.brand} />
              </View>
            ) : !items.length && !dayList ? (
              <View style={styles.empty}>
                <Text style={styles.emptyText}>{t('plan.emptyWeek')}</Text>
                {readOnly ? null : (
                  <Pressable style={styles.emptyBtn} onPress={onNew}>
                    <Text style={styles.emptyBtnText}>{t('plan.addItem')}</Text>
                  </Pressable>
                )}
              </View>
            ) : (
              groups.map((g) => (
                <View
                  key={g.key}
                  ref={(n) => {
                    if (n) dayNodes.current.set(g.key, n);
                    else dayNodes.current.delete(g.key);
                  }}
                  style={[
                    styles.dayCard,
                    g.holiday && styles.dayCardHol,
                    focusDate === g.key && styles.dayCardFocus,
                  ]}
                >
                  <View style={styles.dayHeadBar}>
                    {g.weekday ? (
                      <View style={[styles.dayBadge, g.holiday && styles.dayBadgeHol]}>
                        <Text style={[styles.dayBadgeTxt, g.holiday && {color: colors.muted}]}>
                          {g.weekday}
                        </Text>
                      </View>
                    ) : null}
                    <Text style={[styles.dayDate, g.holiday && {color: colors.muted}]}>
                      {g.dateMD}
                    </Text>
                    <View style={{flex: 1}} />
                    {g.holiday ? (
                      <Text style={styles.dayHoliday}>{t('plan.holidayNoPlan')}</Text>
                    ) : g.rows.length ? (
                      <Text style={styles.dayHours}>
                        {t('plan.scheduledHours', {h: round1(g.hours)})}
                      </Text>
                    ) : null}
                  </View>
                  {g.rows.length || !g.holiday ? (
                    <View style={styles.dayBody}>
                      {(() => {
                        const act = g.rows.filter(
                          (x) => x.status !== 'done' && x.status !== 'cancelled',
                        );
                        const fin = g.rows.filter(
                          (x) => x.status === 'done' || x.status === 'cancelled',
                        );
                        const open = doneOpen.has(g.key);
                        const shownRows = open ? [...act, ...fin] : act;
                        return (
                          <>
                            {shownRows.map((it) => {
                              const ai = act.findIndex((x) => x.id === it.id);
                              const canMove =
                                ai >= 0 && !demo && !readOnly && g.key === today && act.length > 1;
                              const orderIds = [...act.map((x) => x.id), ...fin.map((x) => x.id)];
                              return (
                                <ItemRow
                                  key={it.id}
                                  item={it}
                                  moving={reorder.isPending}
                                  onOpen={() => onOpenItem?.(it)}
                                  onMoveUp={
                                    canMove && ai > 0
                                      ? () => {
                                          const ids = [...orderIds];
                                          [ids[ai - 1], ids[ai]] = [ids[ai], ids[ai - 1]];
                                          reorder.mutate({date: g.key, ids});
                                        }
                                      : undefined
                                  }
                                  onMoveDown={
                                    canMove && ai < act.length - 1
                                      ? () => {
                                          const ids = [...orderIds];
                                          [ids[ai + 1], ids[ai]] = [ids[ai], ids[ai + 1]];
                                          reorder.mutate({date: g.key, ids});
                                        }
                                      : undefined
                                  }
                                />
                              );
                            })}
                            {fin.length ? (
                              <Pressable
                                style={styles.doneFold}
                                onPress={() =>
                                  setDoneOpen((prev) => {
                                    const n = new Set(prev);
                                    if (n.has(g.key)) n.delete(g.key);
                                    else n.add(g.key);
                                    return n;
                                  })
                                }
                              >
                                <Text style={styles.doneFoldTxt}>
                                  {t('ct.doneFold', {n: fin.length})} {open ? '▾' : '▸'}
                                </Text>
                              </Pressable>
                            ) : null}
                          </>
                        );
                      })()}
                      {!g.holiday && !g.rows.length ? (
                        <Text style={styles.dayEmpty}>{t('plan.dayNoItem')}</Text>
                      ) : null}

                      {!g.holiday &&
                      !readOnly &&
                      g.key !== '__rest' &&
                      g.key >= today &&
                      onInsertDay &&
                      !demo &&
                      round1(DAILY_HOURS - g.hours) > 0 ? (
                        <Pressable
                          style={styles.gapBtn}
                          onPress={() => onInsertDay(g.key, round1(DAILY_HOURS - g.hours))}
                        >
                          <Icon name="plus" size={11} color={colors.brand} />
                          <Text style={styles.gapTxt}>
                            {t('plan.fillGap', {h: round1(DAILY_HOURS - g.hours)})}
                          </Text>
                        </Pressable>
                      ) : null}
                    </View>
                  ) : null}
                </View>
              ))
            )}
          </ScrollView>

          {items.length && !readOnly ? (
            <>
              {reorder.isError ? (
                <Text style={styles.footErr}>
                  {t('plan.reorderFailed', {msg: friendlyError(reorder.error, t, 'plan:reorder')})}
                </Text>
              ) : null}
              {submit.isError ? (
                <Text style={styles.footErr}>
                  {t('pool.submitFailed', {msg: friendlyError(submit.error, t, 'plan:submit')})}
                </Text>
              ) : null}
              <View style={styles.foot}>
                <Text style={styles.footHint}>
                  {pendingCount > 0
                    ? t('plan.draftPending', {n: pendingCount})
                    : t('plan.submitted')}
                </Text>
                <Pressable
                  style={[
                    styles.submit,
                    (submit.isPending || demo || pendingCount === 0) && {opacity: 0.5},
                  ]}
                  disabled={submit.isPending || demo || pendingCount === 0}
                  onPress={() => submit.mutate()}
                >
                  <Icon name="check" size={14} color="#fff" />
                  <Text style={styles.submitText}>
                    {submit.isPending ? t('plan.submitting') : t('plan.submit')}
                  </Text>
                </Pressable>
              </View>
            </>
          ) : null}
        </>
      )}
    </View>
  );
}
function ItemRow({
  item,
  onOpen,
  onMoveUp,
  onMoveDown,
  moving,
}: {
  item: PlanItem;
  onOpen: () => void;
  onMoveUp?: () => void;
  onMoveDown?: () => void;
  moving?: boolean;
}) {
  const {t, locale} = useI18n();
  const q = QUADRANTS[item.quadrant || 'chore'];
  const slot = slotLabel(item);
  const ps = (item.plan_status || 'draft') as PlanStatus;
  let stLabel = t('plan.status.' + ps);
  let st = STATUS_TINT[ps];
  if (ps === 'approved') {
    if (item.status === 'cancelled') {
      stLabel = t('task.tlCancelled');
      st = {bg: colors.surface2, fg: colors.muted};
    } else if (item.status === 'done' && item.rolled_over) {
      stLabel = t('task.tlRolledOver');
      st = {bg: 'rgba(245,158,11,.14)', fg: '#b45309'};
    } else if (item.status === 'done') {
      stLabel = t('task.tlDone');
      st = {bg: 'rgba(22,163,74,.12)', fg: '#15803d'};
    } else {
      stLabel = t('task.tlInProgress');
      st = {bg: 'rgba(37,99,235,.12)', fg: colors.brand};
    }
  }
  return (
    <Pressable style={styles.row} onPress={onOpen}>
      <View style={[styles.qDot, {backgroundColor: q.color}]} />
      <View style={{flex: 1, minWidth: 0}}>
        <Text style={styles.rowTitle} numberOfLines={1}>
          <DynamicText value={item.title} locale={locale} />
          {item.source === 'assigned' ? (
            <Text style={styles.insTag}> ·{t('plan.assignedBadge')}</Text>
          ) : null}
        </Text>
        <View style={styles.rowMeta}>
          {slot ? <Text style={styles.slotText}>{slot}</Text> : null}
          {item.slot_overflow ? (
            <Text style={styles.overflowText}>{t('plan.slotOverflow')}</Text>
          ) : null}
          <Text style={styles.metaText}>
            <Icon name="clock" size={11} color={colors.muted} /> {round1(item.estimate_hours || 0)}H
          </Text>
          {item.recurrence && item.recurrence !== 'none' ? (
            <Text style={styles.metaText}>{t('plan.rec.' + item.recurrence)}</Text>
          ) : null}
          {item.deliverable_expected ? (
            <Text style={styles.metaText} numberOfLines={1}>
              <Icon name="paperclip" size={11} color={colors.muted} />{' '}
              <DynamicText value={item.deliverable_expected} locale={locale} />
            </Text>
          ) : null}
        </View>
      </View>
      <View style={[styles.stChip, {backgroundColor: st.bg}]}>
        <Text style={[styles.stText, {color: st.fg}]}>{stLabel}</Text>
      </View>
      {onMoveUp || onMoveDown ? (
        <View style={[styles.moveCol, moving && {opacity: 0.4}]}>
          <Pressable hitSlop={4} disabled={!onMoveUp} onPress={onMoveUp} accessibilityLabel="up">
            <Icon name="chevronUp" size={13} color={onMoveUp ? colors.text2 : colors.border} />
          </Pressable>
          <Pressable
            hitSlop={4}
            disabled={!onMoveDown}
            onPress={onMoveDown}
            accessibilityLabel="down"
          >
            <Icon name="chevronDown" size={13} color={onMoveDown ? colors.text2 : colors.border} />
          </Pressable>
        </View>
      ) : null}
      <Icon name="chevronRight" size={14} color={colors.muted} />
    </Pressable>
  );
}
const styles = StyleSheet.create({
  pane: {flex: 1, backgroundColor: colors.bg, minWidth: 0},
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    paddingHorizontal: 14,
    paddingVertical: 9,
    backgroundColor: colors.surface2,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  title: {fontSize: 14, fontWeight: typography.weight.medium, color: colors.text},
  vtog: {
    flexDirection: 'row',
    gap: 4,
    backgroundColor: colors.surface,
    borderRadius: 999,
    padding: 2,
  },
  vtogBtn: {paddingHorizontal: 12, paddingVertical: 5, borderRadius: 999},
  vtogOn: {backgroundColor: colors.brand},
  vtogTxt: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  vtogTxtOn: {color: '#fff'},
  week: {fontSize: 12, color: colors.muted},
  newBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 7,
  },
  newBtnText: {fontSize: 12.5, color: '#fff', fontWeight: typography.weight.medium},
  capCard: {backgroundColor: colors.surface2, borderRadius: radii.card, padding: 12, gap: 8},
  capTop: {flexDirection: 'row', alignItems: 'baseline', justifyContent: 'space-between'},
  capLabel: {fontSize: 12, color: colors.text2},
  capNums: {fontSize: 12.5, color: colors.text2},
  capBig: {fontSize: 17, fontWeight: typography.weight.bold, color: colors.text},
  capTrack: {height: 8, borderRadius: 999, backgroundColor: colors.surface, overflow: 'hidden'},
  capFill: {height: '100%', borderRadius: 999},
  compLabel: {fontSize: 11, color: colors.text2, marginTop: 2},
  compBar: {flexDirection: 'row', height: 7, borderRadius: 999, overflow: 'hidden', gap: 4},
  legend: {flexDirection: 'row', flexWrap: 'wrap', gap: 12},
  legendItem: {flexDirection: 'row', alignItems: 'center', gap: 5},
  legendText: {fontSize: 11, color: colors.text2},
  dot: {width: 8, height: 8, borderRadius: 4},
  dayCard: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    overflow: 'hidden',
    backgroundColor: colors.surface,
  },
  dayCardFocus: {borderColor: colors.brand, borderWidth: 1.5},
  dayCardHol: {opacity: 0.7},
  dayHeadBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 10,
    paddingVertical: 6,
    backgroundColor: colors.surface2,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  dayBadge: {
    minWidth: 26,
    paddingHorizontal: 6,
    paddingVertical: 2,
    borderRadius: 6,
    backgroundColor: 'rgba(37,99,235,.10)',
    alignItems: 'center',
  },
  dayBadgeHol: {backgroundColor: colors.surface},
  dayBadgeTxt: {fontSize: 11.5, fontWeight: typography.weight.bold, color: colors.brand},
  dayDate: {fontSize: 12, color: colors.text2, fontWeight: typography.weight.medium},
  dayBody: {padding: 8, gap: 6},
  dayHours: {fontSize: 11, color: colors.muted},
  dayHoliday: {fontSize: 11, color: colors.muted},
  dayEmpty: {fontSize: 11.5, color: colors.muted, paddingVertical: 4, textAlign: 'center'},
  doneFold: {
    paddingVertical: 8,
    alignItems: 'center',
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  doneFoldTxt: {fontSize: 12, color: colors.muted, fontWeight: typography.weight.medium},
  gapBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 4,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.brand,
    borderStyle: 'dashed',
    borderRadius: radii.control,
    paddingVertical: 6,
    marginTop: 2,
  },
  gapTxt: {fontSize: 11.5, color: colors.brand, fontWeight: typography.weight.medium},
  empty: {alignItems: 'center', gap: 10, padding: 28},
  emptyText: {fontSize: 13, color: colors.muted},
  emptyBtn: {
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 16,
    paddingVertical: 9,
  },
  emptyBtnText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    paddingHorizontal: 11,
    paddingVertical: 9,
  },
  qDot: {width: 9, height: 9, borderRadius: 5, flex: 0},
  rowTitle: {fontSize: 13, fontWeight: typography.weight.medium, color: colors.text},
  insTag: {fontSize: 10.5, color: '#7c3aed'},
  rowMeta: {flexDirection: 'row', alignItems: 'center', flexWrap: 'wrap', gap: 9, marginTop: 3},
  metaText: {fontSize: 11.5, color: colors.text2, maxWidth: 200},
  slotText: {
    fontSize: 11.5,
    color: colors.text,
    fontWeight: typography.weight.bold,
    fontVariant: ['tabular-nums'],
  },
  overflowText: {fontSize: 11, color: '#b45309', fontWeight: typography.weight.bold},
  moveCol: {gap: 2, alignItems: 'center'},
  stChip: {borderRadius: 999, paddingHorizontal: 8, paddingVertical: 3},
  stText: {fontSize: 11, fontWeight: typography.weight.medium},
  foot: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 16,
    paddingVertical: 11,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  footErr: {fontSize: 12, color: '#b91c1c', paddingHorizontal: 16, paddingTop: 8},
  footHint: {flex: 1, fontSize: 12, color: colors.muted},
  submit: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 16,
    paddingVertical: 9,
  },
  submitText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
});
