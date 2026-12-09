import React, {useMemo, useState} from 'react';
import {Modal, Pressable, ScrollView, StyleSheet, Text, View} from 'react-native';
import {colors, radii, typography} from '../theme/tokens';
import {useI18n} from '../i18n';
const pad = (n: number) => String(n).padStart(2, '0');
function parse(iso?: string): Date | null {
  if (!iso) return null;
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? null : d;
}
function fmtDisplay(iso?: string): string {
  const d = parse(iso);
  if (!d) return '';
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
export function DateTimeField({
  value,
  onChange,
  disablePast = true,
  dateOnly = false,
}: {
  value?: string;
  onChange: (iso: string) => void;
  disablePast?: boolean;
  dateOnly?: boolean;
}) {
  const {t} = useI18n();
  const WEEKDAYS = [
    t('cal.wd.sun'),
    t('cal.wd.mon'),
    t('cal.wd.tue'),
    t('cal.wd.wed'),
    t('cal.wd.thu'),
    t('cal.wd.fri'),
    t('cal.wd.sat'),
  ];
  const initDate = (): Date => {
    if (dateOnly && value && /^\d{4}-\d{2}-\d{2}$/.test(value)) {
      const [y, m, d] = value.split('-').map(Number);
      return new Date(y, m - 1, d);
    }
    return parse(value) || new Date();
  };
  const [open, setOpen] = useState(false);
  const [view, setView] = useState(() => {
    const b = initDate();
    return {y: b.getFullYear(), m: b.getMonth()};
  });
  const [sel, setSel] = useState<Date | null>(() => initDate());
  const [hour, setHour] = useState(() => (parse(value) || new Date()).getHours());
  const [minute, setMinute] = useState(() => roundTo5((parse(value) || new Date()).getMinutes()));
  function roundTo5(m: number) {
    return Math.min(55, Math.round(m / 5) * 5);
  }
  const todayStart = useMemo(() => {
    const n = new Date();
    return new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime();
  }, []);
  const isPastDay = (d: number) =>
    disablePast && new Date(view.y, view.m, d).getTime() < todayStart;
  const atMinMonth = () => {
    const n = new Date();
    return disablePast && view.y === n.getFullYear() && view.m === n.getMonth();
  };
  const openPicker = () => {
    const b = initDate();
    setSel(b);
    setHour(b.getHours());
    setMinute(roundTo5(b.getMinutes()));
    setView({y: b.getFullYear(), m: b.getMonth()});
    setOpen(true);
  };
  const cells = useMemo(() => {
    const first = new Date(view.y, view.m, 1).getDay();
    const count = new Date(view.y, view.m + 1, 0).getDate();
    const out: (number | null)[] = [];
    for (let i = 0; i < first; i++) out.push(null);
    for (let d = 1; d <= count; d++) out.push(d);
    return out;
  }, [view]);
  const isSelDay = (d: number | null) =>
    !!d && sel && sel.getFullYear() === view.y && sel.getMonth() === view.m && sel.getDate() === d;
  const confirm = () => {
    const day = sel || new Date();
    const d = new Date(
      sel ? sel.getFullYear() : view.y,
      sel ? sel.getMonth() : view.m,
      day.getDate(),
    );
    if (!sel) {
      d.setFullYear(view.y, view.m, new Date().getDate());
    }
    if (dateOnly) {
      onChange(`${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`);
      setOpen(false);
      return;
    }
    d.setHours(hour, minute, 0, 0);
    onChange(d.toISOString());
    setOpen(false);
  };
  const clear = () => {
    onChange('');
    setOpen(false);
  };
  return (
    <>
      <Pressable style={styles.field} onPress={openPicker}>
        <Text style={[styles.fieldText, !value && {color: colors.muted}]}>
          {value
            ? dateOnly
              ? value
              : fmtDisplay(value)
            : dateOnly
              ? t('cal.pickDate')
              : t('cal.pickDateTime')}
        </Text>
        <Text style={styles.fieldIcon}>📅</Text>
      </Pressable>
      <Modal visible={open} transparent animationType="fade" onRequestClose={() => setOpen(false)}>
        <Pressable style={styles.backdrop} onPress={() => setOpen(false)}>
          <Pressable style={styles.panel} onPress={(e) => (e as any).stopPropagation?.()}>
            <ScrollView style={styles.panelScroll} showsVerticalScrollIndicator={false}>
              <View style={styles.monthHead}>
                <Pressable
                  hitSlop={10}
                  disabled={atMinMonth()}
                  onPress={() =>
                    setView((v) => ({y: v.m === 0 ? v.y - 1 : v.y, m: v.m === 0 ? 11 : v.m - 1}))
                  }
                >
                  <Text style={[styles.nav, atMinMonth() && styles.navDisabled]}>‹</Text>
                </Pressable>
                <Text style={styles.monthLabel}>
                  {t('cal.yearMonth', {year: view.y, month: view.m + 1})}
                </Text>
                <Pressable
                  hitSlop={10}
                  onPress={() =>
                    setView((v) => ({y: v.m === 11 ? v.y + 1 : v.y, m: v.m === 11 ? 0 : v.m + 1}))
                  }
                >
                  <Text style={styles.nav}>›</Text>
                </Pressable>
              </View>
              <View style={styles.weekRow}>
                {WEEKDAYS.map((w, wi) => (
                  <Text key={wi} style={styles.weekday}>
                    {w}
                  </Text>
                ))}
              </View>
              <View style={styles.grid}>
                {cells.map((d, i) => {
                  const past = !!d && isPastDay(d);
                  return (
                    <Pressable
                      key={i}
                      style={styles.dayCell}
                      disabled={!d || past}
                      onPress={() => d && !past && setSel(new Date(view.y, view.m, d))}
                    >
                      {d ? (
                        <View style={[styles.dayInner, isSelDay(d) && styles.dayOn]}>
                          <Text
                            style={[
                              styles.dayText,
                              isSelDay(d) && styles.dayTextOn,
                              past && styles.dayTextPast,
                            ]}
                          >
                            {d}
                          </Text>
                        </View>
                      ) : null}
                    </Pressable>
                  );
                })}
              </View>

              {!dateOnly ? (
                <>
                  <Text style={styles.timeLabel}>{t('cal.hour')}</Text>
                  <View style={styles.timeWrap}>
                    {Array.from({length: 24}, (_, h) => h).map((h) => (
                      <Pressable
                        key={h}
                        style={[styles.timeChip, hour === h && styles.timeChipOn]}
                        onPress={() => setHour(h)}
                      >
                        <Text style={[styles.timeChipText, hour === h && styles.timeChipTextOn]}>
                          {pad(h)}
                        </Text>
                      </Pressable>
                    ))}
                  </View>
                  <Text style={styles.timeLabel}>{t('cal.minute')}</Text>
                  <View style={styles.timeWrap}>
                    {Array.from({length: 12}, (_, i) => i * 5).map((mm) => (
                      <Pressable
                        key={mm}
                        style={[styles.timeChip, minute === mm && styles.timeChipOn]}
                        onPress={() => setMinute(mm)}
                      >
                        <Text style={[styles.timeChipText, minute === mm && styles.timeChipTextOn]}>
                          {pad(mm)}
                        </Text>
                      </Pressable>
                    ))}
                  </View>
                </>
              ) : null}
            </ScrollView>

            <View style={styles.actions}>
              <Pressable style={styles.clearBtn} onPress={clear}>
                <Text style={styles.clearText}>{t('cal.clear')}</Text>
              </Pressable>
              <Text style={styles.preview}>
                {sel ? `${sel.getMonth() + 1}/${sel.getDate()}` : ''}
                {!dateOnly ? ` ${pad(hour)}:${pad(minute)}` : ''}
              </Text>
              <Pressable style={styles.okBtn} onPress={confirm}>
                <Text style={styles.okText}>{t('common.confirm')}</Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>
    </>
  );
}
const styles = StyleSheet.create({
  field: {
    flexDirection: 'row',
    alignItems: 'center',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 10,
    backgroundColor: colors.surface,
  },
  fieldText: {flex: 1, fontSize: 14, color: colors.text},
  fieldIcon: {fontSize: 14, opacity: 0.7},
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  panel: {
    width: 320,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 16,
    gap: 8,
  },
  panelScroll: {maxHeight: 460},
  monthHead: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 4,
  },
  nav: {
    fontSize: 22,
    color: colors.brand,
    fontWeight: typography.weight.bold,
    paddingHorizontal: 8,
  },
  navDisabled: {color: colors.border},
  dayTextPast: {color: colors.border},
  monthLabel: {fontSize: 15, fontWeight: typography.weight.bold, color: colors.text},
  weekRow: {flexDirection: 'row'},
  weekday: {flex: 1, textAlign: 'center', fontSize: 11, color: colors.muted, paddingVertical: 4},
  grid: {flexDirection: 'row', flexWrap: 'wrap'},
  dayCell: {
    width: `${100 / 7}%`,
    aspectRatio: 1,
    alignItems: 'center',
    justifyContent: 'center',
    padding: 2,
  },
  dayInner: {
    width: 30,
    height: 30,
    borderRadius: 15,
    alignItems: 'center',
    justifyContent: 'center',
  },
  dayOn: {backgroundColor: colors.brand},
  dayText: {fontSize: 13, color: colors.text},
  dayTextOn: {color: '#fff', fontWeight: typography.weight.bold},
  timeLabel: {
    fontSize: 12,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    marginTop: 2,
  },
  timeWrap: {flexDirection: 'row', flexWrap: 'wrap', gap: 6, paddingVertical: 2},
  timeChip: {
    minWidth: 34,
    paddingHorizontal: 8,
    paddingVertical: 6,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
    alignItems: 'center',
  },
  timeChipOn: {backgroundColor: colors.brand},
  timeChipText: {fontSize: 13, color: colors.text},
  timeChipTextOn: {color: '#fff', fontWeight: typography.weight.bold},
  actions: {flexDirection: 'row', alignItems: 'center', marginTop: 8, gap: 10},
  clearBtn: {
    paddingHorizontal: 12,
    paddingVertical: 8,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  clearText: {fontSize: 13, color: colors.text2},
  preview: {
    flex: 1,
    textAlign: 'center',
    fontSize: 13,
    color: colors.text,
    fontWeight: typography.weight.medium,
  },
  okBtn: {
    paddingHorizontal: 18,
    paddingVertical: 8,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
  },
  okText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
});
