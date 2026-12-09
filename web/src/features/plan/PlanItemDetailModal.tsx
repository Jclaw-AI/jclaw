import {useState} from 'react';
import {WorkbenchGoalOnlyNote} from './WorkbenchGoalField';
import {WorkbenchLoopSection} from './WorkbenchLoopSection';
import {Modal, Pressable, ScrollView, StyleSheet, Text, TextInput, View} from 'react-native';
import {useMutation, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {DynamicText} from '../../shared/i18n/dynamicText';
import {
  approvePlanItem,
  deletePlanItem,
  retractPlanItem,
  returnPlanItem,
} from '../../shared/api/endpoints';
import {
  DELIVERABLE_LABEL,
  PLAN_STATUS_LABEL,
  PlanItem,
  PlanStatus,
  QUADRANTS,
} from '../../data/plan';
const round1 = (n: number) => Math.round((n || 0) * 10) / 10;
const STBADGE: Record<
  string,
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
export function PlanItemDetailModal({
  item,
  mode,
  demo,
  onClose,
}: {
  item: PlanItem | null;
  mode: 'owner' | 'manager';
  demo?: boolean;
  onClose: () => void;
}) {
  const {t, locale} = useI18n();
  const qc = useQueryClient();
  const [returning, setReturning] = useState(false);
  const [reason, setReason] = useState('');
  const inval = () => {
    ['plan-week', 'plan-review', 'plan-month', 'tasks'].forEach((k) =>
      qc.invalidateQueries({queryKey: [k]}),
    );
  };
  const done = () => {
    inval();
    setReturning(false);
    setReason('');
    onClose();
  };
  const approve = useMutation({mutationFn: () => approvePlanItem(item!.id), onSuccess: done});
  const ret = useMutation({
    mutationFn: () => returnPlanItem(item!.id, reason.trim()),
    onSuccess: done,
  });
  const retract = useMutation({mutationFn: () => retractPlanItem(item!.id), onSuccess: done});
  const del = useMutation({mutationFn: () => deletePlanItem(item!.id), onSuccess: done});
  const busy = approve.isPending || ret.isPending || retract.isPending || del.isPending;
  if (!item) return null;
  const q =
    item.quadrant && (QUADRANTS as any)[item.quadrant] ? (QUADRANTS as any)[item.quadrant] : null;
  const st = STBADGE[item.plan_status || 'draft'] || STBADGE.draft;
  const canRetract = mode === 'owner' && item.plan_status === 'plan_pending';
  return (
    <Modal visible transparent animationType="fade" onRequestClose={onClose}>
      <Pressable style={styles.overlay} onPress={onClose}>
        <Pressable style={styles.sheet} onPress={() => {}}>
          <View style={styles.head}>
            <Text style={styles.title}>{t('plan.detailTitle')}</Text>
            <Pressable hitSlop={8} onPress={onClose}>
              <Text style={styles.close}>✕</Text>
            </Pressable>
          </View>
          <ScrollView style={{maxHeight: 420}} contentContainerStyle={{padding: 16, gap: 10}}>
            <View style={styles.titleRow}>
              {q ? <View style={[styles.dot, {backgroundColor: q.color}]} /> : null}
              <DynamicText value={item.title} locale={locale} style={styles.itemTitle} />
              <View style={[styles.badge, {backgroundColor: st.bg}]}>
                <Text style={[styles.badgeTxt, {color: st.fg}]}>
                  {PLAN_STATUS_LABEL[(item.plan_status || 'draft') as PlanStatus]}
                </Text>
              </View>
            </View>
            <View style={styles.metaRow}>
              {q ? <Text style={styles.meta}>{q.label}</Text> : null}
              {item.estimate_hours != null ? (
                <Text style={styles.meta}>{round1(item.estimate_hours)}H</Text>
              ) : null}
              {item.plan_date ? <Text style={styles.meta}>{item.plan_date}</Text> : null}
            </View>
            {item.deliverable_expected ? (
              <Text style={styles.deliv}>
                {item.deliverable_type ? DELIVERABLE_LABEL[item.deliverable_type] + ' · ' : ''}
                <DynamicText value={item.deliverable_expected} locale={locale} />
              </Text>
            ) : null}
            {item.description ? (
              <DynamicText value={item.description} locale={locale} style={styles.desc} />
            ) : null}

            {!item.workbench_task ? <WorkbenchGoalOnlyNote goal={item.workbench_goal} /> : null}

            <WorkbenchLoopSection
              itemId={item.id}
              seriesId={item.series_id}
              targetUser={mode === 'manager' ? item.owner : undefined}
              task={item.workbench_task}
              goal={item.workbench_goal}
              refs={item.workbench_refs}
              demo={demo}
              plan={{
                title: item.title,
                description: item.description,
                deliverable: item.deliverable_expected,
              }}
            />
            {returning ? (
              <View style={{gap: 8, marginTop: 4}}>
                <TextInput
                  style={styles.input}
                  placeholder={t('plan.returnReason')}
                  placeholderTextColor={colors.muted}
                  value={reason}
                  onChangeText={setReason}
                  multiline
                />
                <View style={styles.rowEnd}>
                  <Pressable style={styles.btnGhost} onPress={() => setReturning(false)}>
                    <Text style={styles.btnGhostTxt}>{t('common.cancel')}</Text>
                  </Pressable>
                  <Pressable
                    style={[styles.btn, styles.btnReturn]}
                    disabled={!reason.trim() || ret.isPending}
                    onPress={() => ret.mutate()}
                  >
                    <Text style={styles.btnTxt}>{t('plan.return')}</Text>
                  </Pressable>
                </View>
              </View>
            ) : null}
          </ScrollView>
          {!demo && !returning ? (
            <View style={styles.actions}>
              {mode === 'manager' ? (
                <>
                  <Pressable
                    style={[styles.btn, styles.btnOutlineDanger]}
                    disabled={busy}
                    onPress={() => setReturning(true)}
                  >
                    <Text style={[styles.btnTxt, {color: '#b91c1c'}]}>{t('plan.return')}</Text>
                  </Pressable>
                  <Pressable
                    style={[styles.btn, styles.btnApprove]}
                    disabled={busy}
                    onPress={() => approve.mutate()}
                  >
                    <Text style={styles.btnTxt}>{t('plan.approve')}</Text>
                  </Pressable>
                </>
              ) : (
                <>
                  <Pressable
                    style={[styles.btn, styles.btnOutlineDanger]}
                    disabled={busy}
                    onPress={() => del.mutate()}
                  >
                    <Text style={[styles.btnTxt, {color: '#b91c1c'}]}>{t('plan.deleteItem')}</Text>
                  </Pressable>
                  {canRetract ? (
                    <Pressable
                      style={[styles.btn, styles.btnApprove]}
                      disabled={busy}
                      onPress={() => retract.mutate()}
                    >
                      <Text style={styles.btnTxt}>{t('plan.retract')}</Text>
                    </Pressable>
                  ) : null}
                </>
              )}
            </View>
          ) : null}
        </Pressable>
      </Pressable>
    </Modal>
  );
}
const styles = StyleSheet.create({
  overlay: {
    flex: 1,
    backgroundColor: 'rgba(15,23,42,0.45)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 20,
  },
  sheet: {
    width: 460,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: 16,
    overflow: 'hidden',
  },
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 16,
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  title: {fontSize: 15, fontWeight: typography.weight.bold, color: colors.text},
  close: {fontSize: 16, color: colors.muted},
  titleRow: {flexDirection: 'row', alignItems: 'center', gap: 8},
  dot: {width: 9, height: 9, borderRadius: 5},
  itemTitle: {
    flex: 1,
    fontSize: typography.bodyLg.fontSize,
    fontWeight: typography.weight.bold,
    color: colors.text,
  },
  badge: {paddingHorizontal: 8, paddingVertical: 2, borderRadius: radii.badge},
  badgeTxt: {fontSize: typography.caption.fontSize, fontWeight: typography.weight.medium},
  metaRow: {flexDirection: 'row', flexWrap: 'wrap', gap: 12},
  meta: {fontSize: typography.small.fontSize, color: colors.text2},
  deliv: {fontSize: typography.small.fontSize, color: colors.text2},
  desc: {fontSize: typography.small.fontSize, color: colors.muted, lineHeight: 20},
  input: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    padding: 10,
    fontSize: typography.small.fontSize,
    color: colors.text,
    minHeight: 60,
    textAlignVertical: 'top',
  },
  rowEnd: {flexDirection: 'row', gap: 8, justifyContent: 'flex-end'},
  actions: {
    flexDirection: 'row',
    gap: 10,
    justifyContent: 'flex-end',
    paddingHorizontal: 16,
    paddingVertical: 12,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  btn: {
    paddingHorizontal: 18,
    paddingVertical: 8,
    borderRadius: radii.control,
    alignItems: 'center',
  },
  btnApprove: {backgroundColor: colors.brand},
  btnReturn: {backgroundColor: '#dc2626'},
  btnOutlineDanger: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: '#fca5a5',
    backgroundColor: colors.surface,
  },
  btnTxt: {fontSize: typography.small.fontSize, fontWeight: typography.weight.bold, color: '#fff'},
  btnGhost: {
    paddingHorizontal: 14,
    paddingVertical: 8,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  btnGhostTxt: {fontSize: typography.small.fontSize, color: colors.text2},
});
