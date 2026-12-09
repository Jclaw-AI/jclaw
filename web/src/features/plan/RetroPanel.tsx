import React from 'react';
import {ActivityIndicator, ScrollView, StyleSheet, Text, View} from 'react-native';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {useI18n} from '../../i18n';
import {DynamicText} from '../../shared/i18n/dynamicText';
import {PlanQuadrant, QUADRANTS, usePlanRetro} from '../../data/plan';
const round1 = (n: number) => Math.round((n || 0) * 10) / 10;
const ORDER: PlanQuadrant[] = ['core', 'growth', 'chore', 'explore'];
export function RetroPanel({
  weekOf,
  username,
  demo,
}: {
  weekOf: string;
  username?: string;
  demo?: boolean;
}) {
  const {t, locale} = useI18n();
  const {data, isLoading} = usePlanRetro(weekOf, !demo, username);
  const s = data?.summary;
  const comp = data?.composition;
  const delivs = data?.deliverables || [];
  if (isLoading)
    return (
      <View style={{padding: 24, alignItems: 'center'}}>
        <ActivityIndicator color={colors.brand} />
      </View>
    );
  if (!s || !s.total) return <Text style={styles.empty}>{t('plan.retroEmpty')}</Text>;
  const rate = s.total > 0 ? Math.round((s.done / s.total) * 100) : 0;
  return (
    <ScrollView contentContainerStyle={{padding: 14, gap: 12}}>
      <View style={styles.sumCard}>
        <View style={styles.sumTop}>
          <View>
            <Text style={styles.sumLabel}>{t('plan.retroRate')}</Text>
            <Text style={styles.sumRate}>
              {rate}
              <Text style={styles.sumPct}>%</Text>
            </Text>
          </View>
          <View style={{alignItems: 'flex-end', gap: 2}}>
            <Text style={styles.sumMeta}>
              {t('plan.retroItems', {done: s.done, total: s.total})}
            </Text>
            <Text style={styles.sumMeta}>
              {t('plan.retroHours', {dh: round1(s.done_hours), ph: round1(s.planned_hours)})}
            </Text>
          </View>
        </View>
        <View style={styles.track}>
          <View
            style={[
              styles.fill,
              {
                width: `${rate}%`,
                backgroundColor: rate >= 80 ? '#16a34a' : rate >= 40 ? '#f59e0b' : '#dc2626',
              },
            ]}
          />
        </View>
      </View>

      {comp ? (
        <View style={styles.section}>
          <Text style={styles.secTitle}>{t('plan.composition')}</Text>
          {ORDER.filter((q) => comp[q] && comp[q].total > 0).map((q) => {
            const c = comp[q];
            const w =
              c.planned_hours > 0
                ? Math.min(100, Math.round((c.done_hours / c.planned_hours) * 100))
                : 0;
            return (
              <View key={q} style={styles.compRow}>
                <View style={[styles.dot, {backgroundColor: QUADRANTS[q].color}]} />
                <Text style={styles.compName}>{t('plan.quad.' + q)}</Text>
                <View style={styles.compTrack}>
                  <View
                    style={[styles.compFill, {width: `${w}%`, backgroundColor: QUADRANTS[q].color}]}
                  />
                </View>
                <Text style={styles.compNums}>
                  {c.done}/{c.total} · {round1(c.done_hours)}/{round1(c.planned_hours)}H
                </Text>
              </View>
            );
          })}
        </View>
      ) : null}

      <View style={styles.section}>
        <Text style={styles.secTitle}>{t('plan.retroDelivList')}</Text>
        {delivs.map((d) => (
          <View key={d.task_id} style={styles.delivRow}>
            <View
              style={[
                styles.dot,
                {backgroundColor: QUADRANTS[d.quadrant || 'chore'].color, marginTop: 4},
              ]}
            />
            <View style={{flex: 1, minWidth: 0}}>
              <DynamicText
                value={d.title}
                locale={locale}
                style={styles.delivTitle}
                numberOfLines={1}
              />
              <Text style={styles.delivMeta} numberOfLines={1}>
                {round1(d.estimate_hours || 0)}H ·{' '}
                {t('plan.deliv.' + (d.deliverable_type || 'note'))}
                {d.deliverable_expected ? ' · ' : ''}
                {d.deliverable_expected ? (
                  <DynamicText value={d.deliverable_expected} locale={locale} />
                ) : null}
              </Text>
              {d.done && d.completion_note ? (
                <Text style={styles.delivNote} numberOfLines={2}>
                  {d.completion_note}
                </Text>
              ) : null}
            </View>
            <View style={[styles.badge, d.done ? styles.badgeDone : styles.badgeOpen]}>
              {d.done ? <Icon name="check" size={11} color="#15803d" /> : null}
              <Text style={[styles.badgeTxt, {color: d.done ? '#15803d' : colors.muted}]}>
                {d.done ? t('plan.retroDelivDone') : t('plan.retroDelivOpen')}
              </Text>
            </View>
          </View>
        ))}
      </View>
    </ScrollView>
  );
}
const styles = StyleSheet.create({
  empty: {fontSize: 13, color: colors.muted, padding: 24, textAlign: 'center'},
  sumCard: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 14,
    gap: 10,
    backgroundColor: colors.surface2,
  },
  sumTop: {flexDirection: 'row', alignItems: 'flex-start', justifyContent: 'space-between'},
  sumLabel: {fontSize: 12, color: colors.text2},
  sumRate: {fontSize: 30, fontWeight: typography.weight.bold, color: colors.text, lineHeight: 34},
  sumPct: {fontSize: 16, fontWeight: typography.weight.medium, color: colors.muted},
  sumMeta: {fontSize: 12.5, color: colors.text2},
  track: {height: 8, borderRadius: 999, backgroundColor: colors.surface, overflow: 'hidden'},
  fill: {height: '100%', borderRadius: 999},
  section: {gap: 8},
  secTitle: {fontSize: 12.5, fontWeight: typography.weight.medium, color: colors.text2},
  compRow: {flexDirection: 'row', alignItems: 'center', gap: 8},
  dot: {width: 9, height: 9, borderRadius: 5},
  compName: {fontSize: 12.5, color: colors.text, width: 60},
  compTrack: {
    flex: 1,
    height: 6,
    borderRadius: 999,
    backgroundColor: colors.surface2,
    overflow: 'hidden',
  },
  compFill: {height: '100%', borderRadius: 999},
  compNums: {fontSize: 11.5, color: colors.muted, minWidth: 92, textAlign: 'right'},
  delivRow: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    gap: 8,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 9,
  },
  delivTitle: {fontSize: 13, fontWeight: typography.weight.medium, color: colors.text},
  delivMeta: {fontSize: 11.5, color: colors.text2, marginTop: 2},
  delivNote: {fontSize: 11.5, color: colors.muted, marginTop: 3},
  badge: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
    borderRadius: 999,
    paddingHorizontal: 8,
    paddingVertical: 3,
  },
  badgeDone: {backgroundColor: 'rgba(22,163,74,.12)'},
  badgeOpen: {backgroundColor: colors.surface2},
  badgeTxt: {fontSize: 11, fontWeight: typography.weight.medium},
});
