import React, {useState} from 'react';
import {ScrollView, Pressable, StyleSheet, Text, View} from 'react-native';
import Svg, {Circle} from 'react-native-svg';
import {colors, radii, typography} from '../../theme/tokens';
import {Task, taskEffectiveDate, taskIsOverdue} from '../../data/model';
import {taskAwaitingAccept, taskInProgress} from '../../data/taskLifecycle';
import {mondayOf, todayYmdJst} from '../../data/plan';
import {useI18n} from '../../i18n';
type Range = 'today' | 'week' | 'month';
function filterTasks(tasks: Task[], range: Range): Task[] {
  const today = todayYmdJst();
  if (range === 'today') return tasks.filter((t) => taskEffectiveDate(t) === today);
  if (range === 'week') {
    const mon = mondayOf(today);
    return tasks.filter((t) => {
      const d = taskEffectiveDate(t);
      return d >= mon && d <= today;
    });
  }
  const ym = today.slice(0, 7);
  return tasks.filter((t) => taskEffectiveDate(t).startsWith(ym));
}
function Ring({pct, size = 100}: {pct: number; size?: number}) {
  const stroke = 10;
  const r = (size - stroke) / 2;
  const c = 2 * Math.PI * r;
  const offset = c * (1 - Math.min(pct, 1));
  return (
    <Svg width={size} height={size}>
      <Circle
        cx={size / 2}
        cy={size / 2}
        r={r}
        stroke={colors.surface2}
        strokeWidth={stroke}
        fill="none"
      />
      <Circle
        cx={size / 2}
        cy={size / 2}
        r={r}
        stroke={pct >= 0.8 ? colors.green : pct >= 0.5 ? colors.orange : colors.brand}
        strokeWidth={stroke}
        fill="none"
        strokeDasharray={`${c}`}
        strokeDashoffset={offset}
        strokeLinecap="round"
        rotation={-90}
        origin={`${size / 2}, ${size / 2}`}
      />
    </Svg>
  );
}
export function StaffTaskOverview({tasks, me}: {tasks: Task[]; me: string}) {
  const {t} = useI18n();
  const RANGES: {
    key: Range;
    label: string;
  }[] = [
    {key: 'today', label: t('range.today')},
    {key: 'week', label: t('range.week')},
    {key: 'month', label: t('range.month')},
  ];
  const [range, setRange] = useState<Range>('today');
  const meL = me.toLowerCase();
  const myTasks = tasks.filter((t) =>
    (t.assignees || []).some((a) => (a || '').toLowerCase() === meL),
  );
  const ranged = filterTasks(myTasks, range);
  const total = ranged.length;
  const done = ranged.filter((t) => t.status === 'done').length;
  const active = ranged.filter((t) => t.status !== 'done' && t.status !== 'cancelled');
  const inProgress = active.filter(taskInProgress).length;
  const pending = active.filter(taskAwaitingAccept).length;
  const overdue = active.filter((t) => taskIsOverdue(t)).length;
  const pct = total > 0 ? done / total : 0;
  return (
    <ScrollView style={styles.root} contentContainerStyle={styles.inner}>
      <Text style={styles.title}>{t('staff.myCompletion')}</Text>

      <View style={styles.chipRow}>
        {RANGES.map((r) => (
          <Pressable
            key={r.key}
            onPress={() => setRange(r.key)}
            style={[styles.chip, range === r.key && styles.chipOn]}
          >
            <Text style={[styles.chipText, range === r.key && styles.chipTextOn]}>{r.label}</Text>
          </Pressable>
        ))}
      </View>

      <View style={styles.ringWrap}>
        <Ring pct={pct} size={120} />
        <View style={styles.ringLabel}>
          <Text style={styles.pctNum}>{Math.round(pct * 100)}%</Text>
          <Text style={styles.pctSub}>
            {done}/{total}
          </Text>
        </View>
      </View>

      <View style={styles.grid}>
        <StatCard label={t('task.done')} value={done} color={colors.green} />
        <StatCard label={t('staff.inProgress')} value={inProgress} color={colors.brand} />
        <StatCard label={t('staff.pendingAccept')} value={pending} color={colors.orange} />
        <StatCard label={t('staff.overdue')} value={overdue} color="#ef4444" />
      </View>

      {total === 0 ? <Text style={styles.empty}>{t('staff.empty')}</Text> : null}
    </ScrollView>
  );
}
function StatCard({label, value, color}: {label: string; value: number; color: string}) {
  return (
    <View style={styles.statCard}>
      <Text style={[styles.statVal, {color}]}>{value}</Text>
      <Text style={styles.statLabel}>{label}</Text>
    </View>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, backgroundColor: colors.bg},
  inner: {padding: 24, alignItems: 'center'},
  title: {
    fontSize: 18,
    fontWeight: typography.weight.bold,
    color: colors.text,
    marginBottom: 16,
    alignSelf: 'flex-start',
  },
  chipRow: {flexDirection: 'row', gap: 8, marginBottom: 24},
  chip: {
    paddingHorizontal: 16,
    paddingVertical: 7,
    borderRadius: radii.pill,
    backgroundColor: colors.surface2,
  },
  chipOn: {backgroundColor: colors.brand},
  chipText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  chipTextOn: {color: '#fff'},
  ringWrap: {
    position: 'relative',
    width: 120,
    height: 120,
    marginBottom: 24,
    alignItems: 'center',
    justifyContent: 'center',
  },
  ringLabel: {position: 'absolute', alignItems: 'center'},
  pctNum: {fontSize: 28, fontWeight: typography.weight.bold, color: colors.text},
  pctSub: {fontSize: 12, color: colors.muted},
  grid: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    gap: 12,
    width: '100%',
    justifyContent: 'center',
    marginBottom: 16,
  },
  statCard: {
    width: 130,
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    padding: 16,
    alignItems: 'center',
  },
  statVal: {fontSize: 24, fontWeight: typography.weight.bold},
  statLabel: {fontSize: 12, color: colors.muted, marginTop: 4},
  empty: {fontSize: 13, color: colors.muted, marginTop: 8},
});
