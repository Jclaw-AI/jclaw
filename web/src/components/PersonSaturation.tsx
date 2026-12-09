import React from 'react';
import {StyleSheet, Text, View} from 'react-native';
import {useI18n} from '../i18n';
import {
  currentWeekOf,
  DAILY_HOURS,
  useTeamMemberPlan,
  useWeekPlan,
  weekCapacity,
  weekOfDate,
} from '../data/plan';
export function PersonSaturation({
  user,
  enabled = true,
  compact = false,
  date,
}: {
  user: string;
  enabled?: boolean;
  compact?: boolean;
  date?: string;
}) {
  const {t} = useI18n();
  const weekOf = date ? weekOfDate(date) : currentWeekOf();
  const on = enabled && !!user;
  const team = useTeamMemberPlan(weekOf, user, on && !!date);
  const single = useWeekPlan(weekOf, on && !date, user, {poll: false});
  const q = date ? team : single;
  if (!user || !enabled) return null;
  if (q.isLoading) return <Text style={styles.dim}>…</Text>;
  const items = q.data?.items || [];
  const cap = q.data?.capacity;
  let planned: number;
  let capacity: number;
  if (date) {
    planned = items
      .filter((it) => it.status !== 'cancelled' && (it.plan_date || '').slice(0, 10) === date)
      .reduce((s, it) => s + (Number(it.estimate_hours) || 0), 0);
    capacity = DAILY_HOURS;
  } else {
    planned =
      cap?.planned_hours ??
      items
        .filter((it) => it.status !== 'cancelled')
        .reduce((s, it) => s + (Number(it.estimate_hours) || 0), 0);
    capacity = weekCapacity(cap?.working_days);
  }
  const pct = capacity > 0 ? Math.round((planned / capacity) * 100) : 0;
  const color = pct > 100 ? '#b91c1c' : pct >= 80 ? '#b45309' : '#15803d';
  const label = compact
    ? `${Math.round(planned * 10) / 10}/${capacity}H`
    : t(date ? 'sat.day' : 'sat.week', {p: Math.round(planned * 10) / 10, c: capacity, pct});
  return (
    <View style={styles.wrap}>
      <View style={styles.barBg}>
        <View style={[styles.barFill, {width: `${Math.min(100, pct)}%`, backgroundColor: color}]} />
      </View>
      <Text style={[styles.label, {color}]}>{label}</Text>
    </View>
  );
}
const styles = StyleSheet.create({
  wrap: {flexDirection: 'row', alignItems: 'center', gap: 6},
  barBg: {
    width: 52,
    height: 5,
    borderRadius: 3,
    backgroundColor: 'rgba(0,0,0,0.08)',
    overflow: 'hidden',
  },
  barFill: {height: 5, borderRadius: 3},
  label: {fontSize: 11.5, fontWeight: '600'},
  dim: {fontSize: 11.5, color: '#a1a1aa'},
});
