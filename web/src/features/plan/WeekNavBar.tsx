import React from 'react';
import {Pressable, StyleSheet, Text, View} from 'react-native';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {useI18n} from '../../i18n';
import {shiftDays, todayYmdJst, weekdayLabel, weekOfDate} from '../../data/plan';
export function WeekNavBar({
  weekMonday,
  picked,
  onPickDay,
  onWeek,
}: {
  weekMonday: string;
  picked?: string;
  onPickDay: (d: string) => void;
  onWeek: (mondayYmd: string) => void;
}) {
  const {t, locale} = useI18n();
  const today = todayYmdJst();
  const days = Array.from({length: 7}, (_, i) => shiftDays(weekMonday, i));
  const md = (d: string) => {
    const p = d.split('-');
    return `${Number(p[1])}/${Number(p[2])}`;
  };
  return (
    <View style={styles.wkRow}>
      <Pressable style={styles.wkNav} hitSlop={6} onPress={() => onWeek(shiftDays(weekMonday, -7))}>
        <Icon name="chevronLeft" size={15} color={colors.text2} />
      </Pressable>
      <Text
        style={styles.wkLabel}
        numberOfLines={1}
      >{`${weekOfDate(weekMonday)} · ${md(weekMonday)}-${md(days[6])}`}</Text>
      <View style={styles.wkStrip}>
        {days.map((d) => {
          const on = picked ? d === picked : false;
          const isToday = d === today;
          return (
            <Pressable
              key={d}
              style={[styles.dayChip, on && styles.dayChipOn]}
              onPress={() => onPickDay(d)}
            >
              <Text style={[styles.dayChipWd, on && styles.dayChipTxtOn]}>
                {weekdayLabel(d, locale)}
              </Text>
              <Text style={[styles.dayChipNum, on && styles.dayChipTxtOn]}>{md(d)}</Text>
              {isToday && !on ? <View style={styles.dayChipDot} /> : null}
            </Pressable>
          );
        })}
      </View>
      <Pressable style={styles.wkNav} hitSlop={6} onPress={() => onWeek(shiftDays(weekMonday, 7))}>
        <Icon name="chevronRight" size={15} color={colors.text2} />
      </Pressable>
      <Pressable
        style={[styles.todayBtn, picked === today && styles.todayBtnOn]}
        onPress={() => onPickDay(today)}
      >
        <Text style={[styles.todayTxt, picked === today && styles.todayTxtOn]}>
          {t('day.today')}
        </Text>
      </Pressable>
    </View>
  );
}
const styles = StyleSheet.create({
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
});
