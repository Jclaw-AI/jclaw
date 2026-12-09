import React, {useEffect, useState} from 'react';
import {Modal, Pressable, ScrollView, StyleSheet, Text, View} from 'react-native';
import {useMutation} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {DateTimeField} from '../../components/DateTimeField';
import {VoiceInput} from '../../components/VoiceInput';
import {Icon} from '../../components/Icon';
import {AttachmentList} from '../../components/AttachmentList';
import {PlanComments} from './PlanComments';
import {WorkbenchLoopSection} from './WorkbenchLoopSection';
import {WorkSelectionSummary, WorkbenchWorkPicker} from './WorkbenchWorkPicker';
import {
  WorkSelection,
  titleForWork,
  initialSelection,
  planWorkPayload,
  selfAutoApprovedEditable,
  skipsApproval,
  unlinkNeedsReapproval,
  workLinkLocked,
} from '../../data/workbenchDirectory';
import {useAttachments} from '../../data/attachments';
import {
  createPlanItem,
  createReminder,
  deletePlanItem,
  insertPlanItem,
  patchPlanItem,
  suggestPlan,
  suggestPlanField,
} from '../../shared/api/endpoints';
import {
  DAILY_HOURS,
  DeliverableType,
  deriveQuadrant,
  PlanDay,
  PlanItem,
  PlanKind,
  PlanValue,
  QUADRANTS,
  Recurrence,
  weekdayLabel,
} from '../../data/plan';
const round1 = (n: number) => Math.round((n || 0) * 10) / 10;
const HOURS_OPTS = Array.from({length: 16}, (_, i) => (i + 1) * 0.5);
const QUAD_REVERSE: Record<
  string,
  {
    kind: PlanKind;
    value: PlanValue;
  }
> = {
  core: {kind: 'routine', value: 'high'},
  chore: {kind: 'routine', value: 'normal'},
  growth: {kind: 'initiative', value: 'high'},
  explore: {kind: 'initiative', value: 'normal'},
};
const DELIVERABLE_TYPES: DeliverableType[] = ['note', 'link', 'file', 'data'];
const suggestionText = (value: unknown) => (typeof value === 'string' ? value.trim() : '');
const suggestionHours = (value: unknown) => {
  if (typeof value === 'number' && Number.isFinite(value)) return value;
  const text = suggestionText(value);
  const matched = text.match(/[0-9]+(?:\.[0-9]+)?/);
  return matched ? Number(matched[0]) : 0;
};
const suggestionDeliverableType = (value: unknown): DeliverableType | '' => {
  const text = suggestionText(value).toLowerCase();
  return DELIVERABLE_TYPES.includes(text as DeliverableType) ? (text as DeliverableType) : '';
};
const todayJstStr = () => {
  try {
    return new Intl.DateTimeFormat('en-CA', {timeZone: 'Asia/Tokyo'}).format(new Date());
  } catch {
    return '';
  }
};
export function NewPlanModal({
  visible,
  weekOf,
  days,
  demo,
  editItem,
  defaultPlanDate,
  defaultHours,
  targetUser,
  weekItems,
  presetWork,
  onClose,
  onCreated,
}: {
  visible: boolean;
  weekOf: string;
  days?: PlanDay[];
  demo?: boolean;
  editItem?: PlanItem | null;
  defaultPlanDate?: string;
  defaultHours?: string;
  targetUser?: string;
  weekItems?: PlanItem[];
  presetWork?: WorkSelection;
  onClose: () => void;
  onCreated?: () => void;
}) {
  const {t, locale} = useI18n();
  const isEdit = !!editItem;
  const managerMode = !!targetUser;
  const allowQuick = false;
  const readOnly =
    !managerMode &&
    isEdit &&
    editItem!.plan_status !== 'draft' &&
    editItem!.plan_status !== 'returned' &&
    !selfAutoApprovedEditable(editItem);
  const canDelete =
    isEdit &&
    !demo &&
    (managerMode ||
      ['draft', 'plan_pending', 'returned'].includes(editItem!.plan_status || 'draft') ||
      selfAutoApprovedEditable(editItem));
  const [mode, setMode] = useState<'quick' | 'formal'>('formal');
  const [qTitle, setQTitle] = useState('');
  const [qWhen, setQWhen] = useState('');
  const [title, setTitle] = useState('');
  const [desc, setDesc] = useState('');
  const [kind, setKind] = useState<PlanKind>('routine');
  const [value, setValue] = useState<PlanValue>('normal');
  const [hours, setHours] = useState('2');
  const [recurrence, setRecurrence] = useState<Recurrence>('none');
  const [deliv, setDeliv] = useState('');
  const [delivType, setDelivType] = useState<DeliverableType>('note');
  const [planDate, setPlanDate] = useState('');
  const [err, setErr] = useState('');
  const [work, setWork] = useState<WorkSelection>(null);
  const [taskChanged, setTaskChanged] = useState(false);
  const [continuesWorkOf, setContinuesWorkOf] = useState('');
  const att = useAttachments('task');
  const [aiBusy, setAiBusy] = useState(false);
  const [extraItems, setExtraItems] = useState<
    {
      title: string;
      hours: string;
      deliv: string;
    }[]
  >([]);
  const [batch, setBatch] = useState(false);
  const [batchStep, setBatchStep] = useState<1 | 2>(1);
  const [batchText, setBatchText] = useState('');
  const existingAtt = editItem?.attachments || [];
  const aiSuggestDeliv = async () => {
    if (!title.trim() || aiBusy) return;
    setAiBusy(true);
    setErr('');
    try {
      const r = await suggestPlanField('deliverable', {
        title: title.trim(),
        description: desc.trim(),
        plan_kind: kind,
      });
      if (r?.suggestion) setDeliv(r.suggestion);
      else setErr(t('plan.errAiFill'));
    } catch (e: any) {
      setErr(e?.message || t('plan.errAiFill'));
    } finally {
      setAiBusy(false);
    }
  };
  const aiFillAll = async () => {
    if (!title.trim() || aiBusy) return;
    setAiBusy(true);
    setErr('');
    try {
      const r = await suggestPlan({
        title: title.trim(),
        description: desc.trim() || undefined,
        plan_kind: kind,
        fields: ['deliverable', 'hours', 'quadrant', 'description'],
      });
      const s = r?.suggestion;
      let applied = false;
      if (s) {
        const deliverable = suggestionText(s.deliverable);
        const type = suggestionDeliverableType(s.deliverable_type);
        const h = suggestionHours(s.hours);
        const description = suggestionText(s.description);
        const quadrant = suggestionText(s.quadrant).toLowerCase();
        if (deliverable) {
          setDeliv(deliverable);
          applied = true;
        }
        if (type) {
          setDelivType(type);
          applied = true;
        }
        if (h > 0) {
          setHours(String(h));
          applied = true;
        }
        if (description && !desc.trim()) {
          setDesc(description);
          applied = true;
        }
        if (quadrant && QUAD_REVERSE[quadrant]) {
          setKind(QUAD_REVERSE[quadrant].kind);
          setValue(QUAD_REVERSE[quadrant].value);
          applied = true;
        }
      }
      if (!applied) setErr(t('plan.errAiFill'));
    } catch (e: any) {
      setErr(e?.message || t('plan.errAiFill'));
    } finally {
      setAiBusy(false);
    }
  };
  useEffect(() => {
    if (!visible) return;
    setErr('');
    const preset = !editItem && presetWork ? presetWork : null;
    setWork(preset || initialSelection(editItem));
    setTaskChanged(!!preset);
    setContinuesWorkOf('');
    att.clear();
    setExtraItems([]);
    setBatch(false);
    setBatchStep(1);
    setBatchText('');
    if (editItem) {
      setMode('formal');
      setTitle(editItem.title || '');
      setDesc(editItem.description || '');
      setKind(editItem.plan_kind || 'routine');
      setValue(editItem.value_level || 'normal');
      setHours(
        String(
          editItem.estimate_hours && editItem.estimate_hours > 0 ? editItem.estimate_hours : 2,
        ),
      );
      setRecurrence(editItem.recurrence || 'none');
      setDeliv(editItem.deliverable_expected || '');
      setDelivType(editItem.deliverable_type || 'note');
      setPlanDate((editItem.plan_date || '').slice(0, 10));
    } else {
      setMode('formal');
      setQTitle(preset?.kind === 'task' ? preset.task.title : '');
      setQWhen('');
      setTitle(preset?.kind === 'task' ? preset.task.title : '');
      setDesc('');
      setKind('routine');
      setValue('normal');
      setHours(defaultHours || '2');
      setRecurrence('none');
      setDeliv('');
      setDelivType('note');
      setPlanDate(defaultPlanDate || '');
    }
  }, [visible, editItem, targetUser, presetWork]);
  const close = () => {
    att.clear();
    onClose();
  };
  const mut = useMutation({
    mutationFn: async () => {
      if (allowQuick && mode === 'quick') {
        if (!qTitle.trim()) throw new Error(t('plan.errTitle'));
        return createReminder({content: qTitle.trim(), when_iso: qWhen.trim() || undefined} as any);
      }
      const shared: Record<string, unknown> = {
        plan_kind: kind,
        value_level: value,
        deliverable_type: delivType,
        recurrence,
        plan_date: planDate || '',
        ...planWorkPayload(work, taskChanged),
      };
      const make = (b: Record<string, unknown>) =>
        managerMode
          ? insertPlanItem({...b, target_user: targetUser, week_of: weekOf})
          : createPlanItem({...b, week_of: weekOf});
      if (!isEdit && batch) {
        const rows = extraItems.filter((e) => e.title.trim());
        if (!rows.length) throw new Error(t('plan.errTitle'));
        const bodies = rows.map((e) => ({
          ...shared,
          title: e.title.trim(),
          estimate_hours: String(Number(e.hours) || 0),
          deliverable_expected: e.deliv.trim() || e.title.trim(),
        }));
        const results = await Promise.all(bodies.map(make));
        return results[0];
      }
      if (!title.trim()) throw new Error(t('plan.errTitle'));
      if (!isEdit && continuesWorkOf && work?.kind === 'goal')
        shared.continues_work_of = continuesWorkOf;
      const body: Record<string, unknown> = {
        ...shared,
        title: title.trim(),
        description: desc.trim(),
        estimate_hours: String(Number(hours) || 0),
        deliverable_expected: deliv.trim(),
      };
      const allAtt = [...existingAtt, ...att.items];
      if (allAtt.length) body.attachments = allAtt;
      if (isEdit) return patchPlanItem(editItem!.id, body);
      return make(body);
    },
    onSuccess: (r: any) => {
      if (r && r.error) {
        setErr(String(r.error));
        return;
      }
      onCreated?.();
      close();
    },
    onError: (e: any) => setErr(e?.message || t('plan.errSubmit')),
  });
  const delMut = useMutation({
    mutationFn: () => deletePlanItem(editItem!.id),
    onSuccess: () => {
      onCreated?.();
      close();
    },
    onError: (e: any) => setErr(e?.message || t('plan.errSubmit')),
  });
  const quad = QUADRANTS[deriveQuadrant(kind, value)];
  const todayJst = todayJstStr();
  const dayUsed = planDate
    ? (weekItems || [])
        .filter((it) => it.id !== editItem?.id && (it.plan_date || '').slice(0, 10) === planDate)
        .reduce((s, it) => s + (it.estimate_hours || 0), 0)
    : 0;
  const dayRemain = Math.max(0, DAILY_HOURS - dayUsed);
  const curH = Number(hours) || 0;
  const overBy = curH - dayRemain;
  const dayLabel = planDate ? weekdayLabel(planDate, locale) || planDate.slice(5) : '';
  const mdShort = (s: string) => {
    const p = (s || '').split('-');
    return p.length >= 3 ? `${Number(p[1])}/${Number(p[2])}` : s;
  };
  const weekRangeLabel =
    days && days.length
      ? `${mdShort(days[0].date)} – ${mdShort(days[days.length - 1].date)}`
      : weekOf;
  const headTitle =
    managerMode && !isEdit
      ? t('plan.insert')
      : !isEdit
        ? t('plan.new')
        : readOnly
          ? t('plan.detailTitle')
          : t('plan.editTitle');
  const seg = <T extends string>(opts: [T, string][], cur: T, set: (v: T) => void) => (
    <View style={styles.segRow}>
      {opts.map(([k, label]) => {
        const on = k === cur;
        return (
          <Pressable key={k} style={[styles.seg, on && styles.segOn]} onPress={() => set(k)}>
            <Text style={[styles.segText, on && styles.segTextOn]}>{label}</Text>
          </Pressable>
        );
      })}
    </View>
  );
  return (
    <Modal visible={visible} transparent animationType="fade" onRequestClose={close}>
      <Pressable style={styles.backdrop} onPress={close}>
        <Pressable style={styles.sheet} onPress={(e) => (e as any).stopPropagation?.()}>
          <View style={styles.head}>
            <View
              style={{
                flexDirection: 'row',
                alignItems: 'center',
                gap: 8,
                flexShrink: 1,
                minWidth: 0,
              }}
            >
              <Text style={styles.title}>{headTitle}</Text>
              {!isEdit && weekRangeLabel ? (
                <View style={styles.weekChip}>
                  <Text style={styles.weekChipTxt}>{weekRangeLabel}</Text>
                </View>
              ) : null}
            </View>
            <Pressable onPress={close} hitSlop={8}>
              <Text style={styles.close}>✕</Text>
            </Pressable>
          </View>

          {allowQuick ? (
            <View style={styles.modeRow}>
              <Pressable
                style={[styles.mode, mode === 'quick' && styles.modeOn]}
                onPress={() => setMode('quick')}
              >
                <Text style={[styles.modeText, mode === 'quick' && styles.modeTextOn]}>
                  {t('plan.modeQuick')}
                </Text>
              </Pressable>
              <Pressable
                style={[styles.mode, mode === 'formal' && styles.modeOn]}
                onPress={() => setMode('formal')}
              >
                <Text style={[styles.modeText, mode === 'formal' && styles.modeTextOn]}>
                  {t('plan.modeFormal')}
                </Text>
              </Pressable>
            </View>
          ) : null}

          <ScrollView style={{maxHeight: 460}} contentContainerStyle={{gap: 10, padding: 16}}>
            {readOnly ? (
              editItem?.workbench_task || editItem?.workbench_goal ? (
                <WorkSelectionSummary
                  sel={initialSelection(editItem)}
                  goals={[]}
                  savedGoal={editItem?.workbench_goal}
                />
              ) : null
            ) : visible && !demo ? (
              <>
                <WorkbenchWorkPicker
                  key={editItem?.id || 'new'}
                  targetUser={targetUser || editItem?.owner}
                  value={work}
                  savedGoal={editItem?.workbench_goal}
                  recentFrom={(weekItems || []).filter((it) => it.id !== editItem?.id)}
                  locked={workLinkLocked({
                    saved: initialSelection(editItem),
                    source: editItem?.source,
                    managerMode,
                    historyLocked: editItem?.workbench_link_locked,
                  })}
                  lockedReason={
                    editItem?.workbench_link_locked
                      ? editItem.workbench_link_locked_reason || t('plan.wbTaskHistoryLocked')
                      : undefined
                  }
                  onChange={(sel, opts) => {
                    setTitle((current) => titleForWork(current, work, sel));
                    setQTitle((current) => titleForWork(current, work, sel));
                    setWork(sel);
                    setTaskChanged(true);
                    setContinuesWorkOf(opts?.continuesWorkOf || '');
                  }}
                />

                {unlinkNeedsReapproval(editItem, work) ? (
                  <Text style={{fontSize: 12, color: colors.orange}}>
                    {t('plan.wwUnlinkReapprove')}
                  </Text>
                ) : skipsApproval(work, managerMode) &&
                  (!isEdit ||
                    ['draft', 'returned'].includes(editItem?.plan_status || '') ||
                    selfAutoApprovedEditable(editItem)) ? (
                  <Text style={{fontSize: 12, color: colors.text2}}>{t('plan.wwNoApproval')}</Text>
                ) : null}

                {!isEdit && !batch && continuesWorkOf && work?.kind === 'goal' ? (
                  <View
                    style={{flexDirection: 'row', gap: 10, alignItems: 'center', flexWrap: 'wrap'}}
                  >
                    <Text style={{fontSize: 12, color: colors.text2, flexShrink: 1}}>
                      {t('plan.wwContinues', {
                        title:
                          (weekItems || []).find((it) => it.id === continuesWorkOf)?.title ||
                          work.goal.title,
                      })}
                    </Text>
                    <Pressable
                      accessibilityRole="button"
                      hitSlop={6}
                      onPress={() => setContinuesWorkOf('')}
                    >
                      <Text style={{fontSize: 12, fontWeight: '600', color: colors.brand}}>
                        {t('plan.wwContinuesNew')}
                      </Text>
                    </Pressable>
                  </View>
                ) : null}

                {!isEdit && batch && work ? (
                  <Text style={{fontSize: 12, color: colors.brand}}>
                    {work.kind === 'task'
                      ? t('plan.wbBatchSameTask', {title: work.task.title || work.task.id})
                      : t('plan.wwBatchSameGoal', {title: work.goal.title})}
                  </Text>
                ) : null}
              </>
            ) : null}
            {readOnly ? (
              <>
                <View style={styles.viewBanner}>
                  <Text style={styles.viewBannerText}>{t('plan.viewOnly')}</Text>
                </View>
                <DetailRow k={t('plan.fieldTitle')} v={editItem!.title} />
                {editItem!.description ? (
                  <DetailRow k={t('plan.fieldDesc').split('（')[0]} v={editItem!.description} />
                ) : null}
                <DetailRow
                  k={t('plan.kind')}
                  v={t('plan.kind.' + (editItem!.plan_kind || 'routine'))}
                />
                <DetailRow
                  k={t('plan.priority')}
                  v={t('plan.value.' + (editItem!.value_level || 'normal'))}
                />
                <DetailRow k={t('plan.estimateHours')} v={`${editItem!.estimate_hours || 0}H`} />
                <DetailRow
                  k={t('plan.assignTo').split('（')[0]}
                  v={(editItem!.plan_date || '').slice(5) || t('plan.unspecified')}
                />
                <DetailRow
                  k={t('plan.deliverable').split('（')[0]}
                  v={`${t('plan.deliv.' + (editItem!.deliverable_type || 'note'))} · ${editItem!.deliverable_expected || '—'}`}
                />
              </>
            ) : allowQuick && mode === 'quick' ? (
              <>
                <VoiceInput
                  value={qTitle}
                  onChange={setQTitle}
                  placeholder={t('plan.reminderContent')}
                />
                <View style={{gap: 6}}>
                  <Text style={styles.label}>{t('plan.reminderTime')}</Text>
                  <DateTimeField value={qWhen} onChange={setQWhen} />
                </View>
              </>
            ) : (
              <>
                {!isEdit ? (
                  <View style={styles.mode2Row}>
                    <Pressable
                      style={[styles.mode2, !batch && styles.mode2On]}
                      onPress={() => setBatch(false)}
                    >
                      <Text style={[styles.mode2Txt, !batch && styles.mode2TxtOn]}>
                        {t('plan.single')}
                      </Text>
                    </Pressable>
                    <Pressable
                      style={[styles.mode2, batch && styles.mode2On]}
                      onPress={() => {
                        setBatch(true);
                        setBatchStep(1);
                      }}
                    >
                      <Text style={[styles.mode2Txt, batch && styles.mode2TxtOn]}>
                        {t('plan.batch')}
                      </Text>
                    </Pressable>
                  </View>
                ) : null}
                {batch ? (
                  <>
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.kind')}</Text>
                      {seg<PlanKind>(
                        [
                          ['routine', t('plan.kind.routine')],
                          ['initiative', t('plan.kind.initiative')],
                        ],
                        kind,
                        setKind,
                      )}
                    </View>
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.priority')}</Text>
                      {seg<PlanValue>(
                        [
                          ['normal', t('plan.value.normal')],
                          ['high', t('plan.value.high')],
                        ],
                        value,
                        setValue,
                      )}
                    </View>
                    {days && days.length ? (
                      <View style={{gap: 6}}>
                        <Text style={styles.label}>{t('plan.assignTo')}</Text>
                        <View style={styles.segRow}>
                          {days.map((d) => {
                            const wd =
                              weekdayLabel(d.date, locale) || d.date.slice(5).replace('-', '/');
                            if (d.is_holiday || d.date < todayJst)
                              return (
                                <View
                                  key={d.date}
                                  style={[styles.seg, {borderStyle: 'dashed', opacity: 0.4}]}
                                >
                                  <Text style={styles.segText}>
                                    {wd}
                                    {d.is_holiday ? '·' + t('plan.holidayShort') : ''}
                                  </Text>
                                </View>
                              );
                            const on = planDate === d.date;
                            return (
                              <Pressable
                                key={d.date}
                                style={[styles.seg, on && styles.segOn]}
                                onPress={() => setPlanDate(on ? '' : d.date)}
                              >
                                <Text style={[styles.segText, on && styles.segTextOn]}>{wd}</Text>
                              </Pressable>
                            );
                          })}
                          <Pressable
                            style={[styles.seg, planDate === '' && styles.segOn]}
                            onPress={() => setPlanDate('')}
                          >
                            <Text style={[styles.segText, planDate === '' && styles.segTextOn]}>
                              {t('plan.unspecified')}
                            </Text>
                          </Pressable>
                        </View>
                      </View>
                    ) : null}
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.defaultHours')}</Text>
                      <ScrollView
                        horizontal
                        showsHorizontalScrollIndicator={false}
                        contentContainerStyle={styles.hoursRow}
                      >
                        {HOURS_OPTS.map((h) => (
                          <Pressable
                            key={h}
                            style={[styles.hPill, Number(hours) === h && styles.segOn]}
                            onPress={() => setHours(String(h))}
                          >
                            <Text style={[styles.segText, Number(hours) === h && styles.segTextOn]}>
                              {h}H
                            </Text>
                          </Pressable>
                        ))}
                      </ScrollView>
                    </View>
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.deliverableType')}</Text>
                      {seg<DeliverableType>(
                        (['note', 'link', 'file', 'data'] as DeliverableType[]).map(
                          (k) => [k, t('plan.deliv.' + k)] as [DeliverableType, string],
                        ),
                        delivType,
                        setDelivType,
                      )}
                    </View>
                    {batchStep === 1 ? (
                      <View style={{gap: 6}}>
                        <Text style={styles.label}>{t('plan.batchTitles')}</Text>
                        <VoiceInput
                          value={batchText}
                          onChange={setBatchText}
                          placeholder={t('plan.batchPlaceholder')}
                          multiline
                          minHeight={140}
                        />
                      </View>
                    ) : (
                      <>
                        {extraItems.map((it, i) => (
                          <View key={i} style={styles.extraCard}>
                            <View style={styles.extraHead}>
                              <Text style={styles.extraIdx}>{t('plan.itemIndex', {n: i + 1})}</Text>
                              <View style={{flex: 1}} />
                              <Pressable
                                hitSlop={6}
                                onPress={() => setExtraItems(extraItems.filter((_, j) => j !== i))}
                              >
                                <Text style={styles.extraDel}>{t('plan.deleteItem')}</Text>
                              </Pressable>
                            </View>
                            <VoiceInput
                              value={it.title}
                              onChange={(v) =>
                                setExtraItems(
                                  extraItems.map((e, j) => (j === i ? {...e, title: v} : e)),
                                )
                              }
                              placeholder={t('plan.fieldTitle')}
                            />
                            <ScrollView
                              horizontal
                              showsHorizontalScrollIndicator={false}
                              contentContainerStyle={styles.hoursRow}
                            >
                              {HOURS_OPTS.map((h) => (
                                <Pressable
                                  key={h}
                                  style={[styles.hPill, Number(it.hours) === h && styles.segOn]}
                                  onPress={() =>
                                    setExtraItems(
                                      extraItems.map((e, j) =>
                                        j === i ? {...e, hours: String(h)} : e,
                                      ),
                                    )
                                  }
                                >
                                  <Text
                                    style={[
                                      styles.segText,
                                      Number(it.hours) === h && styles.segTextOn,
                                    ]}
                                  >
                                    {h}H
                                  </Text>
                                </Pressable>
                              ))}
                            </ScrollView>
                            <VoiceInput
                              value={it.deliv}
                              onChange={(v) =>
                                setExtraItems(
                                  extraItems.map((e, j) => (j === i ? {...e, deliv: v} : e)),
                                )
                              }
                              placeholder={t('plan.deliverablePh')}
                            />
                          </View>
                        ))}
                        <Pressable style={styles.attAdd} onPress={() => setBatchStep(1)}>
                          <Text style={styles.attAddTxt}>‹ {t('plan.prevStep')}</Text>
                        </Pressable>
                      </>
                    )}
                  </>
                ) : (
                  <>
                    <VoiceInput
                      value={title}
                      onChange={setTitle}
                      placeholder={t('plan.fieldTitle')}
                    />
                    <Pressable
                      style={[styles.aiFillBtn, (!title.trim() || aiBusy) && {opacity: 0.5}]}
                      disabled={!title.trim() || aiBusy}
                      onPress={aiFillAll}
                    >
                      <Icon name="sparkles" size={14} color={colors.brand} />
                      <Text style={styles.aiFillTxt}>
                        {aiBusy ? t('plan.aiThinking') : t('plan.aiFillAll')}
                      </Text>
                    </Pressable>
                    <VoiceInput
                      value={desc}
                      onChange={setDesc}
                      placeholder={t('plan.fieldDesc')}
                      multiline
                    />
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.kind')}</Text>
                      {seg<PlanKind>(
                        [
                          ['routine', t('plan.kind.routine')],
                          ['initiative', t('plan.kind.initiative')],
                        ],
                        kind,
                        setKind,
                      )}
                    </View>
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.priority')}</Text>
                      {seg<PlanValue>(
                        [
                          ['normal', t('plan.value.normal')],
                          ['high', t('plan.value.high')],
                        ],
                        value,
                        setValue,
                      )}
                    </View>
                    <View style={{gap: 6}}>
                      <View style={styles.hoursLabelRow}>
                        <Text style={styles.label}>{t('plan.estimateHours')}</Text>
                        {planDate ? (
                          <Text style={[styles.hoursRemain, overBy > 0 && styles.capHintOver]}>
                            {t('plan.dayLeft', {h: round1(dayRemain)})}
                          </Text>
                        ) : null}
                      </View>
                      <ScrollView
                        horizontal
                        showsHorizontalScrollIndicator={false}
                        contentContainerStyle={styles.hoursRow}
                      >
                        {HOURS_OPTS.map((h) => {
                          const on = Number(hours) === h;
                          return (
                            <Pressable
                              key={h}
                              style={[styles.hPill, on && styles.segOn]}
                              onPress={() => setHours(String(h))}
                            >
                              <Text style={[styles.segText, on && styles.segTextOn]}>{h}H</Text>
                            </Pressable>
                          );
                        })}
                      </ScrollView>
                      {planDate && overBy > 0 ? (
                        <Text style={styles.capHintOver}>
                          {t('plan.capWillOver', {h: round1(curH), over: round1(overBy)})}
                        </Text>
                      ) : null}
                    </View>
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.recurrence')}</Text>
                      {seg<Recurrence>(
                        [
                          ['none', t('plan.rec.none')],
                          ['weekdays', t('plan.rec.weekdays')],
                          ['daily', t('plan.rec.daily')],
                        ],
                        recurrence,
                        setRecurrence,
                      )}
                    </View>
                    {days && days.length ? (
                      <View style={{gap: 6}}>
                        <Text style={styles.label}>{t('plan.assignTo')}</Text>
                        <View style={styles.segRow}>
                          {days.map((d) => {
                            const wd =
                              weekdayLabel(d.date, locale) || d.date.slice(5).replace('-', '/');
                            if (d.is_holiday || d.date < todayJst)
                              return (
                                <View
                                  key={d.date}
                                  style={[styles.seg, {borderStyle: 'dashed', opacity: 0.4}]}
                                >
                                  <Text style={styles.segText}>
                                    {wd}
                                    {d.is_holiday ? '·' + t('plan.holidayShort') : ''}
                                  </Text>
                                </View>
                              );
                            const on = planDate === d.date;
                            return (
                              <Pressable
                                key={d.date}
                                style={[styles.seg, on && styles.segOn]}
                                onPress={() => setPlanDate(on ? '' : d.date)}
                              >
                                <Text style={[styles.segText, on && styles.segTextOn]}>{wd}</Text>
                              </Pressable>
                            );
                          })}
                          <Pressable
                            style={[styles.seg, planDate === '' && styles.segOn]}
                            onPress={() => setPlanDate('')}
                          >
                            <Text style={[styles.segText, planDate === '' && styles.segTextOn]}>
                              {t('plan.unspecified')}
                            </Text>
                          </Pressable>
                        </View>
                        {planDate ? (
                          <Text style={[styles.capHint, overBy > 0 && styles.capHintOver]}>
                            {t('plan.capRemain', {day: dayLabel, remain: round1(dayRemain)})}{' '}
                            {overBy > 0
                              ? t('plan.capWillOver', {h: round1(curH), over: round1(overBy)})
                              : t('plan.capAfter', {left: round1(Math.max(0, dayRemain - curH))})}
                          </Text>
                        ) : null}
                      </View>
                    ) : null}
                    <View style={{gap: 6}}>
                      <View style={styles.delivLabelRow}>
                        <Text style={styles.label}>{t('plan.deliverable')}</Text>
                        <Pressable
                          style={[styles.aiBtn, (!title.trim() || aiBusy) && {opacity: 0.5}]}
                          disabled={!title.trim() || aiBusy}
                          onPress={aiSuggestDeliv}
                        >
                          <Icon name="sparkles" size={12} color={colors.brand} />
                          <Text style={styles.aiTxt}>
                            {aiBusy ? t('plan.aiThinking') : t('plan.aiSuggest')}
                          </Text>
                        </Pressable>
                      </View>
                      {seg<DeliverableType>(
                        (['note', 'link', 'file', 'data'] as DeliverableType[]).map(
                          (k) => [k, t('plan.deliv.' + k)] as [DeliverableType, string],
                        ),
                        delivType,
                        setDelivType,
                      )}
                      <VoiceInput
                        value={deliv}
                        onChange={setDeliv}
                        placeholder={t('plan.deliverablePh')}
                      />
                    </View>
                    <View style={{gap: 6}}>
                      <Text style={styles.label}>{t('plan.attachments')}</Text>
                      {existingAtt.length ? <AttachmentList items={existingAtt} size={52} /> : null}
                      {att.displayItems.length ? (
                        <AttachmentList
                          items={att.displayItems}
                          size={52}
                          onRemove={(a) => att.remove(a.file_id || a.id || '')}
                        />
                      ) : null}
                      <Pressable style={styles.attAdd} onPress={att.add} disabled={att.busy}>
                        <Icon name="paperclip" size={14} color={colors.text2} />
                        <Text style={styles.attAddTxt}>
                          {att.busy ? t('common.uploading') : t('plan.addAttachment')}
                        </Text>
                      </Pressable>
                      {att.err ? <Text style={styles.err}>{att.err}</Text> : null}
                    </View>
                    <View style={styles.quadRow}>
                      <Text style={styles.label}>{t('plan.categorize')}</Text>
                      <View style={styles.quadChip}>
                        <View style={[styles.dot, {backgroundColor: quad.color}]} />
                        <Text style={styles.quadText}>
                          {t('plan.auto')} {t('plan.quad.' + deriveQuadrant(kind, value))}
                        </Text>
                      </View>
                    </View>
                  </>
                )}
              </>
            )}
            {err ? <Text style={styles.err}>{err}</Text> : null}

            {isEdit && editItem && !demo ? (
              <WorkbenchLoopSection
                itemId={editItem.id}
                seriesId={editItem.series_id}
                targetUser={managerMode ? editItem.owner : undefined}
                task={editItem.workbench_task}
                goal={editItem.workbench_goal}
                refs={editItem.workbench_refs}
                demo={demo}
                hideTaskSummary
                plan={{
                  title: editItem.title,
                  description: editItem.description,
                  deliverable: editItem.deliverable_expected,
                }}
              />
            ) : null}
            {isEdit && editItem ? <PlanComments taskId={editItem.id} demo={demo} /> : null}
          </ScrollView>

          <View style={styles.foot}>
            {canDelete ? (
              <Pressable
                style={styles.del}
                disabled={delMut.isPending}
                onPress={() => delMut.mutate()}
              >
                <Text style={styles.delText}>{t('plan.deleteItem')}</Text>
              </Pressable>
            ) : null}
            <View style={{flex: 1}} />
            <Pressable style={styles.ghost} onPress={close}>
              <Text style={styles.ghostText}>
                {readOnly ? t('common.close') : t('common.cancel')}
              </Text>
            </Pressable>
            {!readOnly ? (
              <Pressable
                style={[styles.primary, (mut.isPending || att.busy || demo) && {opacity: 0.6}]}
                disabled={mut.isPending || att.busy || demo}
                onPress={() => {
                  setErr('');
                  if (batch && batchStep === 1) {
                    const lines = batchText
                      .split('\n')
                      .map((s) => s.trim())
                      .filter(Boolean);
                    if (!lines.length) {
                      setErr(t('plan.errTitle'));
                      return;
                    }
                    setExtraItems(lines.map((tt) => ({title: tt, hours: hours || '2', deliv: ''})));
                    setBatchStep(2);
                    return;
                  }
                  mut.mutate();
                }}
              >
                <Text style={styles.primaryText}>
                  {mut.isPending
                    ? t('common.loading')
                    : batch && batchStep === 1
                      ? t('plan.next')
                      : batch
                        ? t('plan.confirmCreate', {
                            n: extraItems.filter((e) => e.title.trim()).length,
                          })
                        : isEdit
                          ? t('plan.save')
                          : managerMode
                            ? t('plan.insert')
                            : mode === 'quick'
                              ? t('plan.createReminder')
                              : t('plan.addToWeek')}
                </Text>
              </Pressable>
            ) : null}
          </View>
        </Pressable>
      </Pressable>
    </Modal>
  );
}
function DetailRow({k, v}: {k: string; v: string}) {
  return (
    <View style={styles.dRow}>
      <Text style={styles.dK}>{k}</Text>
      <Text selectable style={styles.dV}>
        {v}
      </Text>
    </View>
  );
}
const styles = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  sheet: {
    width: 480,
    maxWidth: '100%',
    maxHeight: '88%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    overflow: 'hidden',
  },
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 16,
    paddingVertical: 13,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  title: {fontSize: 15, fontWeight: typography.weight.bold, color: colors.text},
  weekChip: {
    backgroundColor: 'rgba(37,99,235,.10)',
    borderRadius: 999,
    paddingHorizontal: 9,
    paddingVertical: 2,
  },
  weekChipTxt: {fontSize: 12, color: colors.brand, fontWeight: typography.weight.medium},
  close: {fontSize: 17, color: colors.muted},
  modeRow: {flexDirection: 'row', gap: 8, padding: 16, paddingBottom: 0},
  mode: {
    flex: 1,
    paddingVertical: 8,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
    alignItems: 'center',
  },
  modeOn: {backgroundColor: colors.brand},
  modeText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  modeTextOn: {color: '#fff'},
  mode2Row: {
    flexDirection: 'row',
    gap: 6,
    alignSelf: 'flex-start',
    backgroundColor: colors.surface2,
    borderRadius: 999,
    padding: 3,
  },
  mode2: {paddingHorizontal: 16, paddingVertical: 5, borderRadius: 999},
  mode2On: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  mode2Txt: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  mode2TxtOn: {color: colors.brand},
  label: {fontSize: 12, color: colors.text2},
  input: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 14,
    color: colors.text,
    backgroundColor: colors.surface,
  },
  segRow: {flexDirection: 'row', gap: 6, flexWrap: 'wrap'},
  seg: {
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: 999,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  segOn: {backgroundColor: 'rgba(37,99,235,.10)', borderColor: colors.brand},
  segText: {fontSize: 13, color: colors.text2},
  segTextOn: {color: colors.brand, fontWeight: typography.weight.medium},
  quadRow: {flexDirection: 'row', alignItems: 'center', gap: 10},
  quadChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    backgroundColor: colors.surface2,
    borderRadius: 999,
    paddingHorizontal: 10,
    paddingVertical: 5,
  },
  dot: {width: 8, height: 8, borderRadius: 4},
  quadText: {fontSize: 12, color: colors.text2},
  capHint: {fontSize: 11.5, color: colors.muted, marginTop: 2},
  capHintOver: {
    fontSize: 11.5,
    color: '#b91c1c',
    fontWeight: typography.weight.medium,
    marginTop: 2,
  },
  hoursLabelRow: {flexDirection: 'row', alignItems: 'center', gap: 8},
  hoursRemain: {fontSize: 11.5, color: colors.muted},
  hoursRow: {flexDirection: 'row', gap: 6, paddingVertical: 2, paddingRight: 8},
  hPill: {
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: 999,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  delivLabelRow: {flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between'},
  aiBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
    backgroundColor: 'rgba(37,99,235,.08)',
    borderRadius: 999,
    paddingHorizontal: 9,
    paddingVertical: 3,
  },
  aiTxt: {fontSize: 11.5, color: colors.brand, fontWeight: typography.weight.medium},
  aiFillBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.brand,
    borderStyle: 'dashed',
    backgroundColor: 'rgba(37,99,235,.06)',
    borderRadius: radii.control,
    paddingVertical: 9,
  },
  aiFillTxt: {fontSize: 13, color: colors.brand, fontWeight: typography.weight.medium},
  attAdd: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    alignSelf: 'flex-start',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 7,
  },
  attAddTxt: {fontSize: 12.5, color: colors.text2},
  extraCard: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.card,
    padding: 10,
    gap: 8,
    backgroundColor: colors.surface2,
    marginTop: 2,
  },
  extraHead: {flexDirection: 'row', alignItems: 'center'},
  extraIdx: {fontSize: 12.5, fontWeight: typography.weight.medium, color: colors.text2},
  extraDel: {fontSize: 12, color: '#b91c1c'},
  addItemBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    alignSelf: 'flex-start',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.brand,
    borderStyle: 'dashed',
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 8,
  },
  addItemTxt: {fontSize: 13, color: colors.brand, fontWeight: typography.weight.medium},
  viewBanner: {
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 8,
  },
  viewBannerText: {fontSize: 12, color: colors.text2},
  dRow: {flexDirection: 'row', gap: 12, paddingVertical: 4},
  dK: {fontSize: 12.5, color: colors.muted, width: 64},
  dV: {flex: 1, fontSize: 13.5, color: colors.text},
  err: {fontSize: 12.5, color: '#b91c1c'},
  foot: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    padding: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  del: {
    paddingHorizontal: 14,
    paddingVertical: 9,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: 'rgba(239,68,68,.4)',
  },
  delText: {fontSize: 13, color: '#b91c1c'},
  ghost: {
    paddingHorizontal: 16,
    paddingVertical: 9,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  ghostText: {fontSize: 13, color: colors.text2},
  primary: {
    paddingHorizontal: 18,
    paddingVertical: 9,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
  },
  primaryText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
});
