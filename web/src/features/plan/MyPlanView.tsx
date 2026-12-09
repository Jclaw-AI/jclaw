import React, {useState} from 'react';
import {Pressable, ScrollView, StyleSheet, Text, View} from 'react-native';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {useI18n} from '../../i18n';
import {Task, taskEffectiveDate, taskIsOverdue, taskStatusTag, taskTagText} from '../../data/model';
import {taskAwaitingAccept, taskInProgress} from '../../data/taskLifecycle';
import {
  DAILY_HOURS,
  mondayOf,
  PlanItem,
  shiftDays,
  todayYmdJst,
  useMonthLoad,
  weekdayLabel,
  weekOfDate,
} from '../../data/plan';
import {WeeklyPlanPanel} from './WeeklyPlanPanel';
import {WeekNavBar} from './WeekNavBar';
import {WorkDirectoryPanel} from './WorkbenchWorkPicker';
import type {WorkSelection} from '../../data/workbenchDirectory';
type Range = 'today' | 'week' | 'month';
const round1 = (n: number) => Math.round((n || 0) * 10) / 10;
function lsGet(k: string, def: boolean): boolean {
  if (typeof window === 'undefined' || !window.localStorage) return def;
  const v = window.localStorage.getItem(k);
  return v === null ? def : v === '1';
}
function lsSet(k: string, v: boolean) {
  if (typeof window !== 'undefined' && window.localStorage)
    window.localStorage.setItem(k, v ? '1' : '0');
}
export function MyPlanView({
  tasks,
  me,
  demo,
  weekMonday,
  pickedDate,
  onWeekMonday,
  onPickDay,
  onNew,
  onOpenItem,
  onInsertDay,
  onPlanWork,
  onOpenTask,
}: {
  tasks: Task[];
  me: string;
  demo?: boolean;
  weekMonday: string;
  pickedDate?: string;
  onWeekMonday: (mondayYmd: string) => void;
  onPickDay: (dateYmd: string) => void;
  onNew: () => void;
  onOpenItem: (item: PlanItem) => void;
  onInsertDay?: (date: string, remain: number) => void;
  onPlanWork?: (sel: Exclude<WorkSelection, null>) => void;
  onOpenTask?: (id: string) => void;
}) {
  const {t} = useI18n();
  const [range, setRange] = useState<Range>('week');
  const weekOf = weekOfDate(weekMonday);
  return (
    <View style={styles.root}>
      <CompletionStrip
        tasks={tasks}
        me={me}
        range={range}
        onRange={setRange}
        onOpenTask={onOpenTask}
      />
      <WeekNavBar
        weekMonday={weekMonday}
        picked={pickedDate}
        onPickDay={onPickDay}
        onWeek={(mon) => onWeekMonday(mon)}
      />

      {!demo && onPlanWork ? <WorkDirectoryPanel onPlan={onPlanWork} /> : null}
      <View
        style={{
          flex: 1,
          minHeight: 0,
          borderTopWidth: StyleSheet.hairlineWidth,
          borderTopColor: colors.border,
        }}
      >
        <WeeklyPlanPanel
          me={me}
          weekOf={weekOf}
          demo={demo}
          onNew={onNew}
          onOpenItem={onOpenItem}
          onInsertDay={onInsertDay}
          focusDate={pickedDate}
        />
      </View>
    </View>
  );
}
type StatKey = 'all' | 'done' | 'inProgress' | 'pending' | 'overdue';
function CompletionStrip({
  tasks,
  me,
  range,
  onRange,
  onOpenTask,
}: {
  tasks: Task[];
  me: string;
  range: Range;
  onRange?: (r: Range) => void;
  onOpenTask?: (id: string) => void;
}) {
  const {t} = useI18n();
  const [open, setOpen] = useState<StatKey | null>(null);
  const meL = me.toLowerCase();
  const mine = tasks.filter((t0) =>
    (t0.assignees || []).some((a) => (a || '').toLowerCase() === meL),
  );
  const today = todayYmdJst();
  const ranged = mine.filter((t0) => {
    const d = taskEffectiveDate(t0);
    if (range === 'today') return d === today;
    if (range === 'month') return d.startsWith(today.slice(0, 7));
    return d >= mondayOf(today) && d <= today;
  });
  const active = ranged.filter((t0) => t0.status !== 'done' && t0.status !== 'cancelled');
  const lists: Record<StatKey, Task[]> = {
    all: ranged,
    done: ranged.filter((t0) => t0.status === 'done'),
    inProgress: active.filter(taskInProgress),
    pending: active.filter(taskAwaitingAccept),
    overdue: active.filter((t0) => taskIsOverdue(t0)),
  };
  const total = ranged.length;
  const done = lists.done.length;
  const pct = total > 0 ? Math.round((done / total) * 100) : 0;
  const RANGES: [Range, string][] = [
    ['today', t('range.today')],
    ['week', t('range.week')],
    ['month', t('range.month')],
  ];
  const toggle = (k: StatKey) => setOpen((cur) => (cur === k ? null : k));
  const shown = open
    ? [...lists[open]].sort((a, b) => taskEffectiveDate(a).localeCompare(taskEffectiveDate(b)))
    : [];
  const openLabel: Record<StatKey, string> = {
    all: t('plan.stats.all'),
    done: t('task.done'),
    inProgress: t('staff.inProgress'),
    pending: t('staff.pendingAccept'),
    overdue: t('staff.overdue'),
  };
  return (
    <View>
      <View style={styles.strip}>
        <Pressable
          onPress={() => toggle('all')}
          style={[styles.rateBtn, open === 'all' && styles.statOn]}
        >
          <Text style={styles.stripRate}>{pct}%</Text>
          <Text style={styles.stripFrac}>
            {done}/{total}
          </Text>
        </Pressable>
        <View style={styles.rangeRow}>
          {RANGES.map(([k, label]) => (
            <Pressable
              key={k}
              onPress={() => onRange?.(k)}
              style={[styles.rChip, range === k && styles.rChipOn]}
            >
              <Text style={[styles.rChipText, range === k && styles.rChipTextOn]}>{label}</Text>
            </Pressable>
          ))}
        </View>
        <View style={{flex: 1}} />
        <Stat
          label={t('task.done')}
          value={done}
          color={colors.green}
          on={open === 'done'}
          onPress={() => toggle('done')}
        />
        <Stat
          label={t('staff.inProgress')}
          value={lists.inProgress.length}
          color={colors.brand}
          on={open === 'inProgress'}
          onPress={() => toggle('inProgress')}
        />
        <Stat
          label={t('staff.pendingAccept')}
          value={lists.pending.length}
          color={colors.orange}
          on={open === 'pending'}
          onPress={() => toggle('pending')}
        />
        <Stat
          label={t('staff.overdue')}
          value={lists.overdue.length}
          color="#ef4444"
          on={open === 'overdue'}
          onPress={() => toggle('overdue')}
        />
      </View>
      {open ? (
        <View style={styles.drill}>
          <View style={styles.drillHead}>
            <Text style={styles.drillTitle}>
              {openLabel[open]} · {shown.length}
            </Text>
            <Text style={styles.drillScope} numberOfLines={1}>
              {t('plan.stats.scope')}
            </Text>
            <Pressable
              onPress={() => setOpen(null)}
              hitSlop={8}
              accessibilityLabel={t('common.close')}
            >
              <Icon name="close" size={14} color={colors.muted} />
            </Pressable>
          </View>
          {shown.length === 0 ? (
            <Text style={styles.drillEmpty}>{t('plan.stats.empty')}</Text>
          ) : (
            <ScrollView style={styles.drillList}>
              {shown.map((task) => {
                const tag = taskStatusTag(task);
                return (
                  <Pressable
                    key={task.id}
                    onPress={() => onOpenTask?.(task.id)}
                    style={({hovered}: any) => [styles.drillRow, hovered && styles.drillRowHover]}
                  >
                    <Text style={styles.drillDate}>{taskEffectiveDate(task).slice(5)}</Text>
                    <Text style={styles.drillName} numberOfLines={1}>
                      {task.message}
                    </Text>
                    <View style={[styles.drillTag, {backgroundColor: tag.bg}]}>
                      <Text style={[styles.drillTagText, {color: tag.fg}]}>
                        {taskTagText(tag.label, t)}
                      </Text>
                    </View>
                  </Pressable>
                );
              })}
            </ScrollView>
          )}
        </View>
      ) : null}
    </View>
  );
}
function Stat({
  label,
  value,
  color,
  on,
  onPress,
}: {
  label: string;
  value: number;
  color: string;
  on?: boolean;
  onPress?: () => void;
}) {
  return (
    <Pressable
      onPress={onPress}
      style={[styles.stat, on && styles.statOn]}
      accessibilityRole="button"
    >
      <Text style={[styles.statVal, {color}]}>{value}</Text>
      <Text style={styles.statLabel}>{label}</Text>
    </Pressable>
  );
}
function satTint(hours: number, daily: number): string {
  if (hours <= 0) return 'transparent';
  const r = daily > 0 ? hours / daily : 0;
  if (r > 1) return 'rgba(239,68,68,.20)';
  if (r >= 0.8) return 'rgba(245,158,11,.22)';
  if (r >= 0.4) return 'rgba(22,163,74,.22)';
  return 'rgba(22,163,74,.11)';
}
function MonthCalendar({
  y,
  m,
  demo,
  selWeekOf,
  onPickDate,
  onInsertDay,
}: {
  y: number;
  m: number;
  demo?: boolean;
  selWeekOf: string;
  onPickDate: (ymd: string) => void;
  onInsertDay?: (date: string, remain: number) => void;
}) {
  const {t} = useI18n();
  const {data} = useMonthLoad(y, m, !demo);
  const byDate = data?.byDate || {};
  const holidays: Record<string, string> = data?.holidays || {};
  const isHoliday = (ds: string) => Object.prototype.hasOwnProperty.call(holidays, ds);
  const daily = DAILY_HOURS;
  const todayYmd = todayYmdJst();
  const [hover, setHover] = useState<string>('');
  const [selected, setSelected] = useState<string>('');
  const first = new Date(y, m - 1, 1);
  const firstDow = (first.getDay() + 6) % 7;
  const start = new Date(y, m - 1, 1 - firstDow);
  const cells: Date[] = [];
  for (let i = 0; i < 35; i++)
    cells.push(new Date(start.getFullYear(), start.getMonth(), start.getDate() + i));
  const WD = [
    t('cal.wd.mon'),
    t('cal.wd.tue'),
    t('cal.wd.wed'),
    t('cal.wd.thu'),
    t('cal.wd.fri'),
    t('cal.wd.sat'),
    t('cal.wd.sun'),
  ];
  const hov = hover ? byDate[hover] : null;
  const hovHoliday = !!hover && isHoliday(hover);
  const hovOver = (hov?.hours || 0) > daily;
  const hint = hover
    ? `${hover.slice(5).replace('-', '/')} · ${
        hovHoliday
          ? holidays[hover] || t('plan.holidayNoPlan')
          : `${t('plan.scheduledHours', {h: round1(hov?.hours || 0)})} / ${t('plan.capacityLabel')} ${round1(daily)}H · ${hov?.count || 0} ${t('plan.itemsUnit')}${hovOver ? ' · ' + t('plan.over') : ''}`
      }`
    : '';
  return (
    <View style={styles.cal}>
      <View style={styles.wdRow}>
        {WD.map((w, i) => (
          <Text key={i} style={[styles.wd, i >= 5 && {color: colors.muted}]}>
            {w}
          </Text>
        ))}
      </View>
      <View style={styles.grid}>
        {cells.map((dt, i) => {
          const cy = dt.getFullYear(),
            cm = dt.getMonth() + 1,
            cd = dt.getDate();
          const ds = `${cy}-${String(cm).padStart(2, '0')}-${String(cd).padStart(2, '0')}`;
          const inMonth = cm === m && cy === y;
          const dow = (dt.getDay() + 6) % 7;
          const holiday = isHoliday(ds);
          const off = dow >= 5 || holiday || ds < todayYmd;
          const inSel = weekOfDate(ds) === selWeekOf;
          const hours = byDate[ds]?.hours || 0;
          const tint = off ? 'transparent' : satTint(hours, daily);
          return (
            <Pressable
              key={i}
              disabled={off}
              onPress={() => {
                setSelected(ds);
                onPickDate(ds);
              }}
              onHoverIn={() => setHover(ds)}
              onHoverOut={() => setHover((h) => (h === ds ? '' : h))}
              style={[styles.cell, inSel && styles.cellSel]}
            >
              <View
                style={[
                  styles.cellInner,
                  {backgroundColor: tint},
                  off && styles.cellOff,
                  hover === ds && styles.cellHover,
                  selected === ds && styles.cellPicked,
                ]}
              >
                <Text
                  style={[
                    styles.cellNum,
                    !inMonth && styles.cellDim,
                    ds === todayYmd && styles.cellToday,
                  ]}
                >
                  {cd}
                </Text>
                {hours > 0 && !off ? (
                  <Text style={styles.cellHrs}>{round1(hours)}H</Text>
                ) : holiday ? (
                  <Text style={styles.cellHol} numberOfLines={1}>
                    {holidays[ds] || t('plan.holidayShort')}
                  </Text>
                ) : null}
              </View>
            </Pressable>
          );
        })}
      </View>

      {selected ? (
        (() => {
          const sd = byDate[selected];
          const h = round1(sd?.hours || 0);
          const remain = round1(Math.max(0, daily - h));
          const over = h > daily;
          const [sy, sm, sday] = selected.split('-').map(Number);
          const wd = WD[(new Date(sy, sm - 1, sday).getDay() + 6) % 7];
          return (
            <View style={styles.dayCard}>
              <View style={{flex: 1, minWidth: 0}}>
                <Text style={styles.dayCardTitle}>
                  {selected.slice(5).replace('-', '/')} {wd} · {t('plan.scheduledHours', {h})} /{' '}
                  {round1(daily)}H
                </Text>
                <Text style={[styles.dayCardSub, over && {color: '#b45309'}]}>
                  {over
                    ? t('plan.over')
                    : h >= daily
                      ? t('plan.dayFull')
                      : t('plan.dayLeft', {h: remain})}
                  {sd?.count ? ` · ${sd.count}${t('plan.itemsUnit')}` : ''}
                </Text>
              </View>
              {onInsertDay && remain > 0 ? (
                <Pressable style={styles.dayCardBtn} onPress={() => onInsertDay(selected, remain)}>
                  <Icon name="plus" size={12} color="#fff" />
                  <Text style={styles.dayCardBtnTxt}>{t('plan.addForDay', {h: remain})}</Text>
                </Pressable>
              ) : null}
            </View>
          );
        })()
      ) : (
        <View style={styles.legend}>
          {hint ? (
            <Text style={styles.hint} numberOfLines={1}>
              {hint}
            </Text>
          ) : (
            <>
              <Lg c="rgba(22,163,74,.11)" />
              <Lg c="rgba(22,163,74,.22)" />
              <Lg c="rgba(245,158,11,.22)" />
              <Lg c="rgba(239,68,68,.20)" />
              <Text style={styles.lgTxt}>{t('plan.weekHours')}</Text>
            </>
          )}
        </View>
      )}
    </View>
  );
}
function Lg({c}: {c: string}) {
  return <View style={{width: 13, height: 9, borderRadius: 3, backgroundColor: c}} />;
}
const styles = StyleSheet.create({
  root: {flex: 1, backgroundColor: colors.bg, minWidth: 0},
  secHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    paddingHorizontal: 14,
    paddingVertical: 9,
    backgroundColor: colors.surface2,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  secTitle: {fontSize: 14, fontWeight: typography.weight.medium, color: colors.text},
  toggle: {
    width: 24,
    height: 24,
    borderRadius: 6,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  monthNav: {flexDirection: 'row', alignItems: 'center', gap: 8},
  monthTxt: {fontSize: 12, color: colors.text2},
  wkRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 14,
    paddingBottom: 10,
  },
  wkNav: {
    width: 28,
    height: 32,
    borderRadius: radii.control,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  wkLabel: {
    fontSize: 11.5,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    fontVariant: ['tabular-nums'],
  },
  wkStrip: {flex: 1, flexDirection: 'row', gap: 6},
  dayChip: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
    paddingVertical: 5,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  dayChipOn: {backgroundColor: colors.brand, borderColor: colors.brand},
  dayChipWd: {fontSize: 10, color: colors.muted, fontWeight: typography.weight.medium},
  dayChipNum: {
    fontSize: 12.5,
    color: colors.text,
    fontWeight: typography.weight.bold,
    fontVariant: ['tabular-nums'],
  },
  dayChipTxtOn: {color: '#fff'},
  dayChipDot: {width: 4, height: 4, borderRadius: 2, backgroundColor: colors.brand, marginTop: 1},
  todayBtn: {
    paddingHorizontal: 10,
    paddingVertical: 7,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  todayBtnOn: {backgroundColor: colors.brandSoft, borderColor: colors.brand},
  todayTxt: {fontSize: 11.5, color: colors.text2},
  todayTxtOn: {color: colors.brand, fontWeight: typography.weight.bold},
  rangeRow: {flexDirection: 'row', gap: 5},
  rChip: {
    paddingHorizontal: 10,
    paddingVertical: 4,
    borderRadius: radii.pill,
    backgroundColor: colors.surface2,
  },
  rChipOn: {backgroundColor: colors.brand},
  rChipText: {fontSize: 11.5, color: colors.text2, fontWeight: typography.weight.medium},
  rChipTextOn: {color: '#fff'},
  strip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    backgroundColor: colors.surface2,
    borderRadius: radii.card,
    paddingHorizontal: 12,
    paddingVertical: 9,
    marginHorizontal: 14,
    marginBottom: 8,
  },
  stripRate: {fontSize: 20, fontWeight: typography.weight.bold, color: colors.text},
  stripFrac: {fontSize: 12, color: colors.muted},
  stat: {
    alignItems: 'center',
    minWidth: 44,
    paddingHorizontal: 4,
    paddingVertical: 2,
    borderRadius: 6,
    cursor: 'pointer',
  } as any,
  statOn: {backgroundColor: colors.surface},
  rateBtn: {
    flexDirection: 'row',
    alignItems: 'baseline',
    gap: 6,
    paddingHorizontal: 4,
    borderRadius: 6,
    cursor: 'pointer',
  } as any,
  drill: {
    marginHorizontal: 14,
    marginTop: -4,
    marginBottom: 8,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    backgroundColor: colors.surface,
    overflow: 'hidden',
  },
  drillHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  drillTitle: {fontSize: 12, fontWeight: typography.weight.bold, color: colors.text},
  drillScope: {flex: 1, fontSize: 11, color: colors.muted},
  drillEmpty: {fontSize: 12, color: colors.muted, paddingHorizontal: 12, paddingVertical: 10},
  drillList: {maxHeight: 220},
  drillRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 12,
    paddingVertical: 7,
  },
  drillRowHover: {backgroundColor: colors.surface2},
  drillDate: {fontSize: 11, color: colors.muted, width: 36, fontVariant: ['tabular-nums']},
  drillName: {flex: 1, fontSize: 12.5, color: colors.text},
  drillTag: {paddingHorizontal: 7, paddingVertical: 2, borderRadius: 999},
  drillTagText: {fontSize: 10.5, fontWeight: typography.weight.semibold},
  statVal: {fontSize: 16, fontWeight: typography.weight.bold},
  statLabel: {fontSize: 10.5, color: colors.muted, marginTop: 1},
  cal: {paddingHorizontal: 14, paddingBottom: 8, gap: 4},
  wdRow: {flexDirection: 'row'},
  wd: {flex: 1, textAlign: 'center', fontSize: 10.5, color: colors.text2, paddingVertical: 2},
  grid: {flexDirection: 'row', flexWrap: 'wrap'},
  cell: {width: `${100 / 7}%`, padding: 2, borderRadius: 8},
  cellSel: {backgroundColor: 'rgba(37,99,235,.07)'},
  cellInner: {height: 38, borderRadius: 7, alignItems: 'center', justifyContent: 'center'},
  cellOff: {backgroundColor: colors.surface2},
  cellHover: {borderWidth: 1.5, borderColor: colors.brand},
  cellNum: {fontSize: 13, color: colors.text, fontWeight: typography.weight.medium},
  cellDim: {color: colors.muted, fontWeight: typography.weight.regular},
  cellToday: {color: colors.brand, fontWeight: typography.weight.bold},
  cellHrs: {fontSize: 10, color: colors.text2, marginTop: 1},
  cellOffTxt: {fontSize: 9, color: colors.muted, marginTop: 1},
  cellHol: {fontSize: 8.5, color: '#b45309', marginTop: 1, maxWidth: '96%'},
  legend: {flexDirection: 'row', alignItems: 'center', gap: 6, minHeight: 16, paddingHorizontal: 2},
  lgTxt: {fontSize: 10.5, color: colors.muted, marginLeft: 2},
  hint: {fontSize: 11.5, color: colors.text2},
  cellPicked: {borderWidth: 2, borderColor: colors.brand},
  dayCard: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    backgroundColor: colors.surface2,
    borderRadius: radii.card,
    paddingHorizontal: 12,
    paddingVertical: 8,
    marginTop: 2,
  },
  dayCardTitle: {fontSize: 12.5, color: colors.text, fontWeight: typography.weight.medium},
  dayCardSub: {fontSize: 11.5, color: colors.text2, marginTop: 2},
  dayCardBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 7,
  },
  dayCardBtnTxt: {fontSize: 12, color: '#fff', fontWeight: typography.weight.medium},
});
