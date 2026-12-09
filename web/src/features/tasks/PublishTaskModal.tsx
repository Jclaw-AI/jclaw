import React, {useEffect, useState} from 'react';
import {Modal, Pressable, ScrollView, StyleSheet, Text, TextInput, View} from 'react-native';
import {useMutation, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {createTaskFromCallSummary, publishTask} from '../../shared/api/endpoints';
import {SummaryTaskCreateInput} from '../../shared/api/types';
import {DateTimeField} from '../../components/DateTimeField';
import {AutoGrowInput} from '../../components/AutoGrowInput';
import {useVoiceInput} from '../../data/voiceInput';
import {useAttachments} from '../../data/attachments';
import {Icon} from '../../components/Icon';
import {PersonSaturation} from '../../components/PersonSaturation';
import {useI18n} from '../../i18n';
type Candidate = {
  id: string;
  name: string;
  disabled?: boolean;
  tag?: string;
};
export type TaskCreateContext = {
  mode: 'normal' | 'call-summary';
  summaryItemId?: string;
  destination?: SummaryTaskCreateInput['destination'];
  initialTitle?: string;
  initialDetails?: string;
  initialAssignee?: string;
  initialPlanDate?: string;
};
const PRIORITIES = [
  {key: 'low', labelKey: 'task.priorityLow', color: colors.muted},
  {key: 'normal', labelKey: 'task.priorityNormal', color: colors.blue},
  {key: 'high', labelKey: 'task.priorityHigh', color: colors.orange},
  {key: 'urgent', labelKey: 'task.priorityUrgent', color: colors.red},
];
function newIdempotencyKey(): string {
  const bytes = new Uint8Array(16);
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes);
  else for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
function normalizeCreatedTask(
  raw: any,
  fallback: {
    title: string;
    details: string;
    assignees: string[];
  },
) {
  if (!raw?.id) return undefined;
  const metadata = raw.metadata && typeof raw.metadata === 'object' ? raw.metadata : {};
  return {
    ...metadata,
    ...raw,
    message: raw.message || raw.title || fallback.title,
    details: raw.details || raw.description || fallback.details || undefined,
    assignees: Array.isArray(raw.assignees)
      ? raw.assignees
      : raw.assignee
        ? [raw.assignee]
        : fallback.assignees,
    created_by: raw.created_by || raw.creator,
  };
}
function upsertTaskList(previous: any, task: any) {
  if (!previous?.tasks || !task?.id) return previous;
  const existed = previous.tasks.some((candidate: any) => candidate?.id === task.id);
  return {
    ...previous,
    total: Number(previous.total || previous.tasks.length) + (existed ? 0 : 1),
    count: Number(previous.count || previous.tasks.length) + (existed ? 0 : 1),
    tasks: [task, ...previous.tasks.filter((candidate: any) => candidate?.id !== task.id)],
  };
}
function linkSummaryTask(
  previous: any,
  itemId: string,
  task: any,
  destination: SummaryTaskCreateInput['destination'],
  planDate: string,
) {
  if (!previous?.posts || !itemId || !task?.id) return previous;
  let changed = false;
  const posts = previous.posts.map((post: any) => {
    const summary = post?.jclaw_call_summary;
    if (!Array.isArray(summary?.sections)) return post;
    const sections = summary.sections.map((section: any) => ({
      ...section,
      items: Array.isArray(section?.items)
        ? section.items.map((item: any) => {
            if (String(item?.id || '') !== itemId) return item;
            changed = true;
            return {
              ...item,
              task: {
                id: task.id,
                destination,
                assignee: (task.assignees || [])[0] || '',
                plan_date: planDate || '',
                status: task.status || 'open',
              },
            };
          })
        : [],
    }));
    return changed ? {...post, jclaw_call_summary: {...summary, sections}} : post;
  });
  return changed ? {...previous, posts} : previous;
}
export function PublishTaskModal({
  visible,
  onClose,
  candidates,
  currentUsername,
  context,
}: {
  visible: boolean;
  onClose: () => void;
  candidates: Candidate[];
  currentUsername?: string;
  context?: TaskCreateContext;
}) {
  const {t} = useI18n();
  const qc = useQueryClient();
  const [title, setTitle] = useState('');
  const [details, setDetails] = useState('');
  const [assignees, setAssignees] = useState<string[]>([]);
  const [planDate, setPlanDate] = useState('');
  const [due, setDue] = useState('');
  const [estimateHours, setEstimateHours] = useState('');
  const [priority, setPriority] = useState('normal');
  const [recurrence, setRecurrence] = useState<'none' | 'daily' | 'weekdays'>('none');
  const [idempotencyKey, setIdempotencyKey] = useState('');
  const [okFlash, setOkFlash] = useState(false);
  const voice = useVoiceInput((text) => setDetails((d) => (d ? d + ' ' : '') + text));
  const att = useAttachments('task');
  const summaryMode = context?.mode === 'call-summary';
  const destination = context?.destination || 'assigned';
  useEffect(() => {
    if (!visible) return;
    setTitle(context?.initialTitle || '');
    setDetails(context?.initialDetails || '');
    setAssignees(
      context?.mode === 'call-summary' && context.destination === 'self' && currentUsername
        ? [currentUsername]
        : context?.initialAssignee
          ? [context.initialAssignee]
          : [],
    );
    setPlanDate(context?.initialPlanDate || '');
    setDue('');
    setEstimateHours('');
    setPriority('normal');
    setRecurrence('none');
    setIdempotencyKey(context?.mode === 'call-summary' ? newIdempotencyKey() : '');
    att.clear();
  }, [
    visible,
    context?.mode,
    context?.summaryItemId,
    context?.destination,
    context?.initialTitle,
    context?.initialDetails,
    context?.initialAssignee,
    context?.initialPlanDate,
    currentUsername,
  ]);
  const mutation = useMutation({
    mutationFn: () => {
      const estimate = estimateHours.trim() === '' ? undefined : Number(estimateHours);
      if (summaryMode) {
        if (!context?.summaryItemId || !idempotencyKey)
          throw new Error(t('task.summaryContextMissing'));
        return createTaskFromCallSummary({
          summary_item_id: context.summaryItemId,
          destination,
          assignee: destination === 'assigned' ? assignees[0] : undefined,
          plan_date: planDate || undefined,
          due_at: due || undefined,
          estimate_hours: estimate,
          priority,
          title: title.trim(),
          details: details.trim() || undefined,
          idempotency_key: idempotencyKey,
        });
      }
      return publishTask({
        message: title.trim(),
        details: details.trim() || undefined,
        assignees,
        plan_date: planDate || undefined,
        due_at: due || undefined,
        estimate_hours: estimate,
        attachments: att.items.length ? att.items : undefined,
        priority,
        repeat_rule: recurrence === 'none' ? undefined : recurrence,
        note: 'created via web',
      });
    },
    onSuccess: (r: any) => {
      if (r?.error) return;
      const created = normalizeCreatedTask(r?.task, {
        title: title.trim(),
        details: details.trim(),
        assignees,
      });
      if (created) {
        qc.setQueryData(['tasks'], (previous) => upsertTaskList(previous, created));
        if (summaryMode && destination === 'pool') {
          qc.setQueryData(['task-pool'], (previous) => upsertTaskList(previous, created));
        }
        if (summaryMode && context?.summaryItemId) {
          qc.setQueriesData({queryKey: ['chat-msgs']}, (previous) =>
            linkSummaryTask(previous, context.summaryItemId!, created, destination, planDate),
          );
        }
      }
      qc.invalidateQueries({queryKey: ['tasks']});
      qc.invalidateQueries({queryKey: ['task-pool']});
      qc.invalidateQueries({queryKey: ['chat-msgs']});
      setOkFlash(true);
      reset();
      setTimeout(() => {
        setOkFlash(false);
        onClose();
      }, 900);
    },
  });
  function reset() {
    setTitle('');
    setDetails('');
    setAssignees([]);
    setPlanDate('');
    setDue('');
    setEstimateHours('');
    setPriority('normal');
    setRecurrence('none');
    att.clear();
  }
  function toggle(id: string) {
    setAssignees((a) => {
      if (summaryMode) return a.includes(id) ? [] : [id];
      return a.includes(id) ? a.filter((x) => x !== id) : [...a, id];
    });
  }
  function close() {
    mutation.reset();
    reset();
    onClose();
  }
  const estimateValid =
    estimateHours.trim() === '' ||
    (Number.isFinite(Number(estimateHours)) && Number(estimateHours) >= 0);
  const canSubmit =
    title.trim().length > 0 &&
    estimateValid &&
    (!summaryMode || destination !== 'assigned' || assignees.length === 1);
  return (
    <Modal visible={visible} transparent animationType="fade" onRequestClose={close}>
      <View style={styles.backdrop}>
        <View style={styles.sheet}>
          <View style={styles.head}>
            <Text style={styles.title}>
              {t(summaryMode ? 'task.summaryCreateTitle' : 'task.publishTitle')}
            </Text>
            <Pressable style={styles.close} onPress={close} accessibilityLabel={t('common.close')}>
              <Icon name="close" size={18} color={colors.muted} />
            </Pressable>
          </View>

          <ScrollView contentContainerStyle={styles.body}>
            <Field label={t('task.fieldTitle')}>
              <TextInput
                style={styles.input}
                placeholder={t('task.publishTitlePlaceholder')}
                placeholderTextColor={colors.muted}
                value={title}
                onChangeText={setTitle}
              />
            </Field>

            <Field label={t('task.fieldDescription')}>
              <View style={styles.textareaWrap}>
                <AutoGrowInput
                  style={[styles.input, styles.textarea]}
                  minHeight={72}
                  placeholder={t('task.descriptionPlaceholder')}
                  placeholderTextColor={colors.muted}
                  value={details}
                  onChangeText={setDetails}
                />
                <Pressable
                  style={[styles.micBtn, voice.recording && styles.micBtnOn]}
                  onPress={voice.toggle}
                >
                  <Icon name="mic" size={18} color={voice.recording ? '#fff' : colors.text2} />
                </Pressable>
              </View>
              {voice.recording ? (
                <Text style={styles.voiceHint}>{t('task.voiceRecording')}</Text>
              ) : null}
              {voice.busy ? (
                <Text style={styles.voiceHint}>{t('task.voiceTranscribing')}</Text>
              ) : null}
              {voice.err ? (
                <Text style={[styles.voiceHint, {color: colors.red}]}>{voice.err}</Text>
              ) : null}
            </Field>

            {summaryMode && destination !== 'assigned' ? (
              <Field label={t('task.destination')}>
                <View style={styles.destination}>
                  <Icon
                    name={destination === 'self' ? 'user' : 'table'}
                    size={16}
                    color={colors.brand}
                  />
                  <Text style={styles.destinationText}>
                    {t(destination === 'self' ? 'chat.summarySelf' : 'chat.summaryPool')}
                  </Text>
                </View>
              </Field>
            ) : (
              <Field label={t('task.fieldAssign')}>
                <View style={styles.chips}>
                  {candidates.map((p) => {
                    const on = assignees.includes(p.id);
                    if (p.disabled) {
                      return (
                        <View key={p.id} style={[styles.chip, styles.chipDisabled]}>
                          <Text style={styles.chipDisabledText}>
                            {p.name}
                            {p.tag ? ` · ${p.tag}` : ''}
                          </Text>
                        </View>
                      );
                    }
                    return (
                      <Pressable
                        key={p.id}
                        onPress={() => toggle(p.id)}
                        style={[styles.chip, on && styles.chipOn]}
                      >
                        <Text style={[styles.chipText, on && styles.chipTextOn]}>{p.name}</Text>
                      </Pressable>
                    );
                  })}
                </View>

                {assignees.map((u) => {
                  const c = candidates.find((x) => x.id === u);
                  return (
                    <View key={u} style={styles.satRow}>
                      <Text style={styles.satName}>{c?.name || u}</Text>
                      <PersonSaturation user={u} />
                    </View>
                  );
                })}
              </Field>
            )}

            <View style={styles.row}>
              <Field label={t('task.planDate')} flex>
                <DateTimeField value={planDate} onChange={setPlanDate} dateOnly />
              </Field>
              <Field label={t('task.due')} flex>
                <DateTimeField value={due} onChange={setDue} />
              </Field>
            </View>

            <View style={styles.row}>
              <Field label={t('task.estimateHours')} flex>
                <TextInput
                  style={styles.input}
                  value={estimateHours}
                  onChangeText={setEstimateHours}
                  keyboardType="decimal-pad"
                  placeholder={t('task.estimatePlaceholder')}
                  placeholderTextColor={colors.muted}
                />
              </Field>
              <Field label={t('task.fieldPriority')} flex>
                <View style={styles.prio}>
                  {PRIORITIES.map((p) => {
                    const on = p.key === priority;
                    return (
                      <Pressable
                        key={p.key}
                        onPress={() => setPriority(p.key)}
                        style={[styles.prioItem, on && {backgroundColor: p.color}]}
                      >
                        <Text style={[styles.prioText, on && {color: '#fff'}]}>
                          {t(p.labelKey)}
                        </Text>
                      </Pressable>
                    );
                  })}
                </View>
              </Field>
            </View>

            {!summaryMode ? (
              <Field label={t('task.fieldRecurrence')}>
                <View style={styles.prio}>
                  {(
                    [
                      {key: 'none', labelKey: 'task.recurrenceNone'},
                      {key: 'daily', labelKey: 'task.recurrenceDaily'},
                      {key: 'weekdays', labelKey: 'task.recurrenceWeekdays'},
                    ] as const
                  ).map((o) => {
                    const on = o.key === recurrence;
                    return (
                      <Pressable
                        key={o.key}
                        onPress={() => setRecurrence(o.key)}
                        style={[styles.prioItem, on && {backgroundColor: colors.brand}]}
                      >
                        <Text style={[styles.prioText, on && {color: '#fff'}]}>
                          {t(o.labelKey)}
                        </Text>
                      </Pressable>
                    );
                  })}
                </View>
              </Field>
            ) : null}

            {!estimateValid ? <Text style={styles.err}>{t('task.estimateInvalid')}</Text> : null}

            {mutation.isError ? (
              <Text style={styles.err}>
                {t('task.publishFailed', {
                  msg: (mutation.error as Error)?.message ?? t('task.pleaseRetry'),
                })}
              </Text>
            ) : null}
            {okFlash ? <Text style={styles.ok}>{t('task.publishedFlash')}</Text> : null}
          </ScrollView>

          <View style={styles.foot}>
            {!summaryMode ? (
              <Pressable style={styles.attBtn} onPress={att.add} disabled={att.busy}>
                <Text style={styles.attText}>
                  {att.busy
                    ? t('task.uploading')
                    : `📎 ${t('task.attachment')}${att.items.length ? ` (${att.items.length})` : ''}`}
                </Text>
              </Pressable>
            ) : null}
            <View style={{flex: 1}} />
            <Pressable style={styles.ghost} onPress={close}>
              <Text style={styles.ghostText}>{t('common.cancel')}</Text>
            </Pressable>
            <Pressable
              style={[styles.primary, (!canSubmit || att.busy) && styles.disabled]}
              disabled={!canSubmit || mutation.isPending || att.busy}
              onPress={() => mutation.mutate()}
            >
              <Text style={styles.primaryText}>
                {mutation.isPending
                  ? t('task.publishing')
                  : t(summaryMode ? 'task.summaryCreate' : 'task.publish')}
              </Text>
            </Pressable>
          </View>
        </View>
      </View>
    </Modal>
  );
}
function Field({
  label,
  children,
  flex,
}: {
  label: string;
  children: React.ReactNode;
  flex?: boolean;
}) {
  return (
    <View style={[styles.field, flex && {flex: 1}]}>
      <Text style={styles.label}>{label}</Text>
      {children}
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
    width: 540,
    maxWidth: '100%',
    maxHeight: '90%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    overflow: 'hidden',
  },
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 18,
    paddingVertical: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  title: {fontSize: 16, fontWeight: typography.weight.bold, color: colors.text},
  close: {width: 30, height: 30, alignItems: 'center', justifyContent: 'center'},
  body: {padding: 18, gap: 14},
  field: {gap: 6},
  label: {
    fontSize: 12,
    color: colors.text2,
    fontWeight: typography.weight.medium,
  },
  input: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 9,
    fontSize: 14,
    color: colors.text,
    backgroundColor: colors.surface,
  },
  textareaWrap: {position: 'relative'},
  textarea: {minHeight: 72, textAlignVertical: 'top', paddingRight: 40},
  micBtn: {
    position: 'absolute',
    right: 6,
    top: 6,
    width: 30,
    height: 30,
    borderRadius: 15,
    alignItems: 'center',
    justifyContent: 'center',
  },
  micBtnOn: {backgroundColor: colors.red},
  voiceHint: {fontSize: 12.5, color: colors.text2, marginTop: 4},
  chips: {flexDirection: 'row', flexWrap: 'wrap', gap: 6},
  satRow: {flexDirection: 'row', alignItems: 'center', gap: 8, marginTop: 8},
  satName: {fontSize: 12, color: colors.text2, minWidth: 56},
  chip: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.pill,
    paddingHorizontal: 12,
    paddingVertical: 6,
  },
  chipOn: {backgroundColor: colors.brand, borderColor: colors.brand},
  chipText: {fontSize: 12.5, color: colors.text2},
  chipTextOn: {color: '#fff'},
  destination: {
    height: 40,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    backgroundColor: colors.brandSoft,
  },
  destinationText: {fontSize: 13.5, color: colors.brand, fontWeight: typography.weight.medium},
  row: {flexDirection: 'row', gap: 12},
  prio: {flexDirection: 'row', gap: 4},
  prioItem: {
    flex: 1,
    alignItems: 'center',
    paddingVertical: 8,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  prioText: {fontSize: 12.5, color: colors.text2},
  err: {color: colors.red, fontSize: 12.5},
  ok: {color: colors.green, fontSize: 13, fontWeight: typography.weight.medium},
  foot: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    padding: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  attBtn: {
    paddingVertical: 9,
    paddingHorizontal: 14,
    borderRadius: radii.control,
    backgroundColor: colors.surface2,
  },
  attText: {fontSize: 13, color: colors.text2},
  ghost: {paddingVertical: 9, paddingHorizontal: 16, borderRadius: radii.control},
  ghostText: {fontSize: 13, color: colors.text2},
  primary: {
    paddingVertical: 9,
    paddingHorizontal: 22,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
  },
  primaryText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
  disabled: {opacity: 0.4},
  chipDisabled: {opacity: 0.5, borderStyle: 'dashed'},
  chipDisabledText: {fontSize: 12.5, color: colors.muted, textDecorationLine: 'line-through'},
});
