import React, {useEffect, useMemo, useRef, useState} from 'react';
import {
  ActivityIndicator,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Avatar} from '../../components/Avatar';
import {Icon} from '../../components/Icon';
import {PersonSaturation} from '../../components/PersonSaturation';
import {ChatCallSummary, ChatCallSummaryItem, ChatCallSummarySection} from '../../data/chat';
import {currentWeekOf, fetchPlanPool, shiftDays, todayYmdJst, weekOfDate} from '../../data/plan';
import {
  createPlanItem,
  createTaskFromCallSummary,
  insertPlanItem,
} from '../../shared/api/endpoints';
import {INCOMPLETE_DELIVERABLE, SOURCE_PREFIX} from '../tasks/TaskPoolScreen';
import {MiniTaskEditor, MiniTaskTarget} from '../../components/MiniTaskEditor';
import {useAuth} from '../auth/AuthProvider';
import {useI18n} from '../../i18n';
import {friendlyError} from '../../data/friendlyError';
import {colors, radii, typography} from '../../theme/tokens';
import {JCLAW_LOGO} from '../../assets/jclawLogo';
const PLACEHOLDER_LINES = new Set(['未明确', '无', '-', '暂无']); // i18n-ignore
const SECTION_ORDER: ChatCallSummarySection['type'][] = [
  'topic',
  'decision',
  'done',
  'todo',
  'next_action',
];
const SECTION_KEYS: Record<ChatCallSummarySection['type'], string> = {
  topic: 'chat.summaryTopics',
  decision: 'chat.summaryDecisions',
  done: 'chat.summaryDoneSection',
  todo: 'chat.summaryTodos',
  next_action: 'chat.summaryNextActions',
};
const mdLabel = (ymd: string) => {
  const p = (ymd || '').split('-');
  return p.length >= 3 ? `${Number(p[1])}/${Number(p[2])}` : ymd;
};
function newIdempotencyKey(): string {
  const bytes = new Uint8Array(16);
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes);
  else for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (value) => value.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
type SummaryEntry = {
  item: ChatCallSummaryItem;
  key: string;
};
export function CallSummaryBubble({
  summary,
  canDispatch = false,
  dispatchCandidates = [],
  me = '',
  embedded = false,
  context = 'call',
}: {
  summary: ChatCallSummary;
  canDispatch?: boolean;
  dispatchCandidates?: {
    id: string;
    name: string;
  }[];
  me?: string;
  embedded?: boolean;
  context?: 'call' | 'meeting';
}) {
  const {t, locale} = useI18n();
  const {demo} = useAuth();
  const queryClient = useQueryClient();
  const [menuItem, setMenuItem] = useState<SummaryEntry | null>(null);
  const [menuBusy, setMenuBusy] = useState(false);
  const [menuError, setMenuError] = useState('');
  const [poolDeptOpen, setPoolDeptOpen] = useState(false);
  const poolQuery = useQuery({
    queryKey: ['plan-pool'],
    queryFn: fetchPlanPool,
    enabled: canDispatch && !demo,
    staleTime: 300000,
  });
  const departments = poolQuery.data?.departments || [];
  const viewerDept = poolQuery.data?.viewer_dept || '';
  const [dispatch, setDispatch] = useState<{
    entries: SummaryEntry[];
    mode: 'assigned' | 'self';
  } | null>(null);
  const [miniTask, setMiniTask] = useState<MiniTaskTarget | null>(null);
  const [dispatchTo, setDispatchTo] = useState('');
  const [dispatchDate, setDispatchDate] = useState(todayYmdJst());
  const [dispatchHours, setDispatchHours] = useState(2);
  const [dispatchBusy, setDispatchBusy] = useState(false);
  const [dispatchDone, setDispatchDone] = useState(0);
  const [dispatchError, setDispatchError] = useState('');
  const [checkedIds, setCheckedIds] = useState<Set<string>>(new Set());
  const [batchBusy, setBatchBusy] = useState(false);
  const [batchDone, setBatchDone] = useState(0);
  const [batchTotal, setBatchTotal] = useState(0);
  const [batchError, setBatchError] = useState('');
  const [toast, setToast] = useState('');
  const idemKeysRef = useRef<Record<string, string>>({});
  const timersRef = useRef<ReturnType<typeof setTimeout>[]>([]);
  useEffect(() => () => timersRef.current.forEach(clearTimeout), []);
  const sections = useMemo(() => {
    const byType = new Map(summary.sections.map((section) => [section.type, section.items]));
    return SECTION_ORDER.map((type) => ({
      type,
      entries: (byType.get(type) || []).map((item, idx): SummaryEntry => ({
        item,
        key: item.id || `${type}-${idx}`,
      })),
    }));
  }, [summary.sections]);
  const selectableEntries = useMemo(
    () =>
      sections.flatMap((section) =>
        section.type === 'done'
          ? []
          : section.entries.filter(
              ({item}) => !item.task?.id && !PLACEHOLDER_LINES.has((item.content || '').trim()),
            ),
      ),
    [sections],
  );
  const selectedEntries = useMemo(
    () => selectableEntries.filter((entry) => checkedIds.has(entry.key)),
    [selectableEntries, checkedIds],
  );
  const showToast = (msg: string) => {
    setToast(msg);
    timersRef.current.push(setTimeout(() => setToast(''), 2600));
  };
  const keyFor = (entryKey: string) => {
    if (!idemKeysRef.current[entryKey]) idemKeysRef.current[entryKey] = newIdempotencyKey();
    return idemKeysRef.current[entryKey];
  };
  const invalidateAfterMutation = () =>
    Promise.all([
      queryClient.invalidateQueries({queryKey: ['chat-msgs']}),
      queryClient.invalidateQueries({queryKey: ['plan-pool']}),
      queryClient.invalidateQueries({queryKey: ['task-pool']}),
      queryClient.invalidateQueries({queryKey: ['tasks']}),
      queryClient.invalidateQueries({queryKey: ['plan-week']}),
    ]);
  async function createOne(
    entry: SummaryEntry,
    extra: {
      destination: 'assigned' | 'self' | 'pool';
      assignee?: string;
      plan_date?: string;
      estimate_hours?: number;
      department?: string;
    },
  ) {
    const {item} = entry;
    const content = (item.content || '').trim();
    if (item.id) {
      const res: any = await createTaskFromCallSummary({
        summary_item_id: item.id,
        destination: extra.destination,
        assignee: extra.assignee,
        plan_date: extra.plan_date,
        estimate_hours: extra.estimate_hours,
        title: content,
        details: item.evidence?.trim() || undefined,
        idempotency_key: keyFor(entry.key),
        department: extra.department,
      });
      if (res && res.error) throw new Error(String(res.error));
      return;
    }
    const title = content.slice(0, 80);
    const sourceDesc = `${SOURCE_PREFIX}${t('chat.summarySource')}`;
    const planDate = extra.plan_date || todayYmdJst();
    const res: any =
      extra.destination === 'pool'
        ? await createPlanItem({
            title,
            description: sourceDesc,
            plan_kind: 'initiative',
            value_level: 'normal',
            estimate_hours: 0,
            deliverable_expected: INCOMPLETE_DELIVERABLE,
            deliverable_type: 'note',
            week_of: currentWeekOf(),
            recurrence: 'none',
            ...(extra.department ? {department: extra.department} : {}),
          })
        : await insertPlanItem({
            target_user: extra.destination === 'self' ? me : extra.assignee,
            week_of: weekOfDate(planDate),
            title,
            description: sourceDesc,
            plan_kind: 'routine',
            value_level: 'high',
            quadrant: 'core',
            estimate_hours: String(extra.estimate_hours ?? 2),
            plan_date: planDate,
            deliverable_type: 'note',
            deliverable_expected: title,
            recurrence: 'none',
          });
    if (res && res.error) throw new Error(String(res.error));
  }
  const errMsg = (error: any) => friendlyError(error, t, 'chat/callSummary');
  const uncheck = (entryKey: string) =>
    setCheckedIds((prev) => {
      const next = new Set(prev);
      next.delete(entryKey);
      return next;
    });
  async function addToPool(entry: SummaryEntry, department?: string) {
    if (menuBusy) return;
    if (demo) {
      setMenuItem(null);
      setPoolDeptOpen(false);
      showToast(t('pool.addedToPool'));
      return;
    }
    setMenuBusy(true);
    setMenuError('');
    try {
      await createOne(entry, {destination: 'pool', department});
      await invalidateAfterMutation();
      uncheck(entry.key);
      setMenuItem(null);
      setPoolDeptOpen(false);
      showToast(t('pool.addedToPool'));
    } catch (error: any) {
      setMenuError(errMsg(error));
    } finally {
      setMenuBusy(false);
    }
  }
  function openDispatch(entries: SummaryEntry[], mode: 'assigned' | 'self') {
    if (!entries.length) return;
    setMenuItem(null);
    let to = '';
    if (mode === 'assigned' && entries.length === 1) {
      const mentioned = (entries[0].item.mentionedOwner || '').trim().toLowerCase();
      const hit = mentioned
        ? dispatchCandidates.find(
            (candidate) =>
              candidate.id.toLowerCase() === mentioned ||
              candidate.name.trim().toLowerCase() === mentioned,
          )
        : undefined;
      to = hit?.id || '';
    }
    setDispatchTo(to);
    setDispatchDate(todayYmdJst());
    setDispatchHours(2);
    setDispatchError('');
    setDispatchDone(0);
    setDispatch({entries, mode});
  }
  async function doDispatch() {
    if (!dispatch || dispatchBusy) return;
    const {entries, mode} = dispatch;
    if (mode === 'assigned' && !dispatchTo) return;
    const name =
      dispatchCandidates.find((candidate) => candidate.id === dispatchTo)?.name || dispatchTo;
    const okToast =
      mode === 'assigned' ? t('chat.summaryAssignedTo', {name}) : t('chat.summaryCreated');
    if (demo) {
      setDispatch(null);
      setCheckedIds((prev) =>
        entries.some((entry) => prev.has(entry.key)) ? new Set<string>() : prev,
      );
      showToast(okToast);
      return;
    }
    setDispatchBusy(true);
    setDispatchError('');
    setDispatchDone(0);
    let created = 0;
    try {
      for (let i = 0; i < entries.length; i += 1) {
        try {
          await createOne(entries[i], {
            destination: mode,
            assignee: mode === 'assigned' ? dispatchTo : undefined,
            plan_date: dispatchDate,
            estimate_hours: dispatchHours,
          });
        } catch (error: any) {
          setDispatchError(t('chat.sumBatchFailed', {k: i + 1, msg: errMsg(error)}));
          return;
        }
        created += 1;
        setDispatchDone(created);
        uncheck(entries[i].key);
      }
      setDispatch(null);
      showToast(okToast);
    } finally {
      setDispatchBusy(false);
      if (created) await invalidateAfterMutation();
    }
  }
  async function batchPool() {
    if (batchBusy || !selectedEntries.length) return;
    const entries = selectedEntries;
    if (demo) {
      setCheckedIds(new Set());
      showToast(t('pool.addedToPool'));
      return;
    }
    setBatchBusy(true);
    setBatchError('');
    setBatchDone(0);
    setBatchTotal(entries.length);
    let created = 0;
    try {
      for (let i = 0; i < entries.length; i += 1) {
        try {
          await createOne(entries[i], {destination: 'pool'});
        } catch (error: any) {
          setBatchError(t('chat.sumBatchFailed', {k: i + 1, msg: errMsg(error)}));
          return;
        }
        created += 1;
        setBatchDone(created);
        uncheck(entries[i].key);
      }
      showToast(t('pool.addedToPool'));
    } finally {
      setBatchBusy(false);
      if (created) await invalidateAfterMutation();
    }
  }
  const toggleCheck = (entryKey: string) => {
    if (batchBusy) return;
    setBatchError('');
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (next.has(entryKey)) next.delete(entryKey);
      else next.add(entryKey);
      return next;
    });
  };
  const dispatchMulti = (dispatch?.entries.length || 0) > 1;
  const dispatchReady = dispatch?.mode !== 'assigned' || !!dispatchTo;
  return (
    <View style={[styles.row, embedded && styles.embeddedRow]}>
      {!embedded ? <Avatar name="JClaw" imageUrl={JCLAW_LOGO} size={32} /> : null}
      <View style={[styles.card, embedded && styles.embeddedCard]}>
        <View style={styles.head}>
          <View style={styles.headIcon}>
            <Icon name="sparkles" size={15} color={colors.brand} />
          </View>
          <Text style={styles.title}>
            {t(context === 'meeting' ? 'meeting.minutesTitle' : 'chat.summaryTitle')}
          </Text>
        </View>

        <View style={styles.overview}>
          <Text style={styles.sectionTitle}>
            {t(context === 'meeting' ? 'meeting.minutesOverview' : 'chat.summaryOverview')}
          </Text>
          <Text selectable style={styles.overviewText}>
            {summary.overview || t('chat.summaryEmpty')}
          </Text>
        </View>

        {sections.map((section) =>
          section.type === 'done' && !section.entries.length ? null : (
            <View key={section.type} style={styles.section}>
              <Text style={styles.sectionTitle}>{t(SECTION_KEYS[section.type])}</Text>
              {section.entries.length ? (
                section.entries.map((entry) => {
                  const {item} = entry;
                  const meta = taskMeta(item, locale, t);
                  const pressable = item.task?.id ? true : section.type !== 'done';
                  const actionable =
                    !item.task?.id &&
                    section.type !== 'done' &&
                    !PLACEHOLDER_LINES.has((item.content || '').trim());
                  const linked = !!item.task || section.type === 'done';
                  const checked = actionable && checkedIds.has(entry.key);
                  return (
                    <Pressable
                      key={entry.key}
                      disabled={!pressable}
                      style={({pressed}) => [
                        styles.item,
                        pressed && pressable && styles.itemPressed,
                      ]}
                      onPress={() => {
                        if (item.task?.id) {
                          setMiniTask({id: item.task.id, title: item.content});
                        } else {
                          setPoolDeptOpen(false);
                          setMenuItem(entry);
                        }
                      }}
                    >
                      {actionable ? (
                        <Pressable
                          accessibilityRole="checkbox"
                          accessibilityState={{checked}}
                          hitSlop={8}
                          onPress={() => toggleCheck(entry.key)}
                        >
                          <View style={[styles.bullet, checked && styles.bulletChecked]}>
                            {checked ? <Icon name="check" size={11} color="#fff" /> : null}
                          </View>
                        </Pressable>
                      ) : (
                        <View style={[styles.bullet, linked && styles.bulletLinked]}>
                          {linked ? <Icon name="check" size={11} color="#fff" /> : null}
                        </View>
                      )}
                      <View style={styles.itemBody}>
                        <Text selectable style={styles.itemText}>
                          {item.content}
                        </Text>
                        {meta ? <Text style={styles.itemMeta}>{meta}</Text> : null}
                      </View>
                      {actionable ? (
                        <Pressable
                          accessibilityLabel={t('chat.summaryPool')}
                          style={styles.plusBtn}
                          hitSlop={6}
                          onPress={() => {
                            setMenuError('');
                            setPoolDeptOpen(false);
                            setMenuItem(entry);
                          }}
                        >
                          <Icon name="plus" size={14} color={colors.blue} />
                        </Pressable>
                      ) : item.task?.id ? (
                        <Icon name="chevronRight" size={14} color={colors.muted} />
                      ) : null}
                    </Pressable>
                  );
                })
              ) : (
                <Text style={styles.empty}>{t('chat.summaryEmpty')}</Text>
              )}
            </View>
          ),
        )}

        {selectedEntries.length ? (
          <View style={styles.batchBar}>
            <Text style={styles.batchCount}>
              {batchBusy
                ? t('chat.sumBatchProgress', {done: batchDone, total: batchTotal})
                : t('chat.sumSelected', {n: selectedEntries.length})}
            </Text>
            <View style={{flex: 1}} />
            <Pressable
              style={[styles.batchBtn, batchBusy && styles.batchBtnOff]}
              disabled={batchBusy}
              onPress={batchPool}
            >
              {batchBusy ? (
                <ActivityIndicator size="small" color={colors.blue} />
              ) : (
                <Icon name="inbox" size={14} color={colors.blue} />
              )}
              <Text style={styles.batchBtnText}>{t('chat.sumBatchPool')}</Text>
            </Pressable>
            {canDispatch ? (
              <Pressable
                style={[styles.batchBtn, styles.batchBtnPrimary, batchBusy && styles.batchBtnOff]}
                disabled={batchBusy}
                onPress={() => openDispatch(selectedEntries, 'assigned')}
              >
                <Icon name="user" size={14} color="#fff" />
                <Text style={[styles.batchBtnText, styles.batchBtnTextPrimary]}>
                  {t('chat.sumBatchAssign')}
                </Text>
              </Pressable>
            ) : null}
          </View>
        ) : null}
        {batchError ? <Text style={styles.batchErr}>{batchError}</Text> : null}

        {toast ? (
          <View style={styles.toast}>
            <Text style={styles.toastText}>{toast}</Text>
          </View>
        ) : null}
      </View>

      <Modal
        visible={!!menuItem}
        transparent
        animationType="fade"
        onRequestClose={() => !menuBusy && setMenuItem(null)}
      >
        <Pressable style={styles.backdrop} onPress={() => !menuBusy && setMenuItem(null)}>
          <Pressable style={styles.sheet} onPress={(event) => (event as any).stopPropagation?.()}>
            <Text style={styles.sheetTitle} numberOfLines={2}>
              {menuItem?.item.content}
            </Text>
            <Pressable
              style={({pressed}) => [styles.action, pressed && styles.itemPressed]}
              disabled={menuBusy}
              onPress={() => {
                if (!menuItem) return;
                if (canDispatch && departments.length) setPoolDeptOpen((open) => !open);
                else addToPool(menuItem);
              }}
            >
              <Icon name="inbox" size={18} color={colors.text2} />
              <Text style={styles.actionText}>{t('chat.summaryPool')}</Text>
              {menuBusy ? (
                <ActivityIndicator size="small" color={colors.blue} />
              ) : (
                <Icon name="chevronRight" size={16} color={colors.muted} />
              )}
            </Pressable>
            {poolDeptOpen ? (
              <ScrollView
                horizontal
                showsHorizontalScrollIndicator={false}
                contentContainerStyle={styles.deptChips}
              >
                {departments.map((dept) => {
                  const isDefault = dept === viewerDept;
                  return (
                    <Pressable
                      key={dept}
                      style={[styles.deptChip, isDefault && styles.deptChipOn]}
                      disabled={menuBusy}
                      onPress={() => menuItem && addToPool(menuItem, dept)}
                    >
                      <Text style={[styles.deptChipText, isDefault && styles.deptChipTextOn]}>
                        {dept}
                      </Text>
                    </Pressable>
                  );
                })}
              </ScrollView>
            ) : null}
            {canDispatch ? (
              <Pressable
                style={({pressed}) => [styles.action, pressed && styles.itemPressed]}
                disabled={menuBusy}
                onPress={() => menuItem && openDispatch([menuItem], 'assigned')}
              >
                <Icon name="user" size={18} color={colors.text2} />
                <Text style={styles.actionText}>{t('pool.dispatchDirect')}</Text>
                <Icon name="chevronRight" size={16} color={colors.muted} />
              </Pressable>
            ) : null}
            <Pressable
              style={({pressed}) => [styles.action, pressed && styles.itemPressed]}
              disabled={menuBusy}
              onPress={() => menuItem && openDispatch([menuItem], 'self')}
            >
              <Icon name="check" size={18} color={colors.text2} />
              <Text style={styles.actionText}>{t('chat.summarySelf')}</Text>
              <Icon name="chevronRight" size={16} color={colors.muted} />
            </Pressable>
            {menuError ? <Text style={styles.sheetErr}>{menuError}</Text> : null}
            <Pressable style={styles.cancel} disabled={menuBusy} onPress={() => setMenuItem(null)}>
              <Text style={styles.cancelText}>{t('common.cancel')}</Text>
            </Pressable>
          </Pressable>
        </Pressable>
      </Modal>

      <Modal
        visible={!!dispatch}
        transparent
        animationType="fade"
        onRequestClose={() => !dispatchBusy && setDispatch(null)}
      >
        <Pressable style={styles.backdrop} onPress={() => !dispatchBusy && setDispatch(null)}>
          <Pressable
            style={styles.dispatchSheet}
            onPress={(event) => (event as any).stopPropagation?.()}
          >
            <Text style={styles.dispatchTitle}>
              {t(dispatch?.mode === 'self' ? 'chat.summarySelf' : 'pool.dispatchTo')}
            </Text>
            <Text style={styles.dispatchTask} numberOfLines={2}>
              {dispatchMulti
                ? t('chat.sumSelected', {n: dispatch?.entries.length || 0})
                : dispatch?.entries[0]?.item.content}
            </Text>

            <View style={styles.dateRow}>
              <Text style={styles.dateRowLabel}>{t('pool.dispatchDate')}</Text>
              <Pressable
                style={[styles.dateArrow, dispatchDate <= todayYmdJst() && {opacity: 0.48}]}
                disabled={dispatchDate <= todayYmdJst() || dispatchBusy}
                hitSlop={4}
                onPress={() => setDispatchDate(shiftDays(dispatchDate, -1))}
              >
                <Icon name="chevronLeft" size={15} color={colors.text2} />
              </Pressable>
              <Text style={styles.dateValue}>{mdLabel(dispatchDate)}</Text>
              <Pressable
                style={styles.dateArrow}
                hitSlop={4}
                disabled={dispatchBusy}
                onPress={() => setDispatchDate(shiftDays(dispatchDate, 1))}
              >
                <Icon name="chevronRight" size={15} color={colors.text2} />
              </Pressable>
            </View>
            {dispatch?.mode === 'assigned' ? (
              <ScrollView style={styles.candList}>
                {dispatchCandidates.map((candidate) => {
                  const on = dispatchTo === candidate.id;
                  return (
                    <Pressable
                      key={candidate.id}
                      style={[styles.candRow, on && styles.candRowOn]}
                      disabled={dispatchBusy}
                      onPress={() => setDispatchTo(candidate.id)}
                    >
                      <View style={[styles.candDot, on && styles.candDotOn]} />
                      <Text style={[styles.candName, on && styles.candNameOn]}>
                        {candidate.name}
                      </Text>
                      <PersonSaturation
                        user={candidate.id}
                        enabled={!demo}
                        compact
                        date={dispatchDate}
                      />
                    </Pressable>
                  );
                })}
              </ScrollView>
            ) : null}
            <Text style={styles.hoursLabel}>{t('pool.dispatchHours')}</Text>
            <ScrollView
              horizontal
              showsHorizontalScrollIndicator={false}
              contentContainerStyle={styles.hoursRow}
            >
              {Array.from({length: 16}, (_, i) => (i + 1) * 0.5).map((h) => {
                const on = dispatchHours === h;
                return (
                  <Pressable
                    key={h}
                    style={[styles.hPill, on && styles.hPillOn]}
                    disabled={dispatchBusy}
                    onPress={() => setDispatchHours(h)}
                  >
                    <Text style={[styles.hPillTxt, on && styles.hPillTxtOn]}>{h}H</Text>
                  </Pressable>
                );
              })}
            </ScrollView>
            {dispatchError ? <Text style={styles.sheetErr}>{dispatchError}</Text> : null}
            <View style={styles.sheetFoot}>
              <Pressable
                style={styles.sheetCancel}
                disabled={dispatchBusy}
                onPress={() => setDispatch(null)}
              >
                <Text style={styles.sheetCancelText}>{t('common.cancel')}</Text>
              </Pressable>
              <Pressable
                style={[styles.sheetSubmit, (!dispatchReady || dispatchBusy) && {opacity: 0.48}]}
                disabled={!dispatchReady || dispatchBusy}
                onPress={doDispatch}
              >
                {dispatchBusy ? <ActivityIndicator size="small" color="#fff" /> : null}
                <Text style={styles.sheetSubmitText}>
                  {dispatchBusy && dispatchMulti
                    ? t('chat.sumBatchProgress', {
                        done: dispatchDone,
                        total: dispatch?.entries.length || 0,
                      })
                    : t('pool.dispatchNow')}
                </Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>

      <MiniTaskEditor target={miniTask} onClose={() => setMiniTask(null)} />
    </View>
  );
}
function taskMeta(
  item: ChatCallSummaryItem,
  locale: string,
  t: (key: string, vars?: Record<string, string | number>) => string,
): string {
  if (!item.task) {
    return [
      item.mentionedOwner ? `@${item.mentionedOwner}` : '',
      formatPlanDate(item.mentionedDate, locale),
    ]
      .filter(Boolean)
      .join(' · ');
  }
  const task = item.task;
  const state =
    task.status === 'done'
      ? t('chat.summaryDone')
      : task.destination === 'pool'
        ? task.assignee
          ? t('chat.summaryClaimed', {name: `@${task.assignee}`})
          : t('chat.summaryInPool')
        : task.assignee
          ? t('chat.summaryAssignedTo', {name: `@${task.assignee}`})
          : t('chat.summaryCreated');
  return [state, formatPlanDate(task.planDate, locale)].filter(Boolean).join(' · ');
}
function formatPlanDate(value: string | undefined, locale: string): string {
  if (!value) return '';
  const date = new Date(`${value.slice(0, 10)}T00:00:00`);
  if (Number.isNaN(date.getTime())) return value;
  try {
    return date.toLocaleDateString(locale || undefined, {month: 'short', day: 'numeric'});
  } catch {
    return value;
  }
}
const styles = StyleSheet.create({
  row: {flexDirection: 'row', alignItems: 'flex-start', gap: 8},
  card: {
    width: 520,
    maxWidth: '82%',
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    overflow: 'hidden',
  },
  embeddedRow: {width: '100%'},
  embeddedCard: {width: '100%', maxWidth: '100%', borderWidth: 0, borderRadius: 0},
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 14,
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  headIcon: {
    width: 26,
    height: 26,
    borderRadius: 7,
    backgroundColor: colors.brandSoft,
    alignItems: 'center',
    justifyContent: 'center',
  },
  title: {fontSize: 14, fontWeight: typography.weight.bold, color: colors.text},
  overview: {paddingHorizontal: 14, paddingVertical: 12, gap: 5, backgroundColor: colors.surface2},
  overviewText: {fontSize: 13.5, lineHeight: 20, color: colors.text2},
  section: {
    paddingHorizontal: 14,
    paddingVertical: 10,
    gap: 5,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  sectionTitle: {fontSize: 11.5, fontWeight: typography.weight.bold, color: colors.text2},
  item: {minHeight: 40, flexDirection: 'row', alignItems: 'center', gap: 9, paddingVertical: 6},
  itemPressed: {opacity: 0.62},
  bullet: {
    width: 14,
    height: 14,
    borderRadius: 4,
    borderWidth: 1.5,
    borderColor: colors.muted,
    alignItems: 'center',
    justifyContent: 'center',
  },
  bulletLinked: {backgroundColor: colors.green, borderColor: colors.green},
  bulletChecked: {backgroundColor: colors.brand, borderColor: colors.brand},
  itemBody: {flex: 1, minWidth: 0, gap: 2},
  itemText: {fontSize: 13.5, lineHeight: 19, color: colors.text},
  itemMeta: {fontSize: 11.5, lineHeight: 16, color: colors.muted},
  plusBtn: {
    width: 22,
    height: 22,
    borderRadius: 11,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#eef4ff',
  },
  empty: {fontSize: 12.5, color: colors.muted, paddingVertical: 5},
  batchBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 14,
    paddingVertical: 10,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
    backgroundColor: colors.surface2,
  },
  batchCount: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  batchBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: 999,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.blue,
    backgroundColor: '#eef4ff',
  },
  batchBtnPrimary: {backgroundColor: colors.brand, borderColor: colors.brand},
  batchBtnOff: {opacity: 0.55},
  batchBtnText: {fontSize: 12.5, color: colors.blue, fontWeight: typography.weight.medium},
  batchBtnTextPrimary: {color: '#fff'},
  batchErr: {fontSize: 12.5, color: '#b91c1c', paddingHorizontal: 14, paddingBottom: 10},
  toast: {
    position: 'absolute',
    bottom: 10,
    alignSelf: 'center',
    backgroundColor: 'rgba(24,24,27,0.86)',
    borderRadius: 999,
    paddingHorizontal: 16,
    paddingVertical: 8,
  },
  toastText: {fontSize: 12.5, color: '#fff', fontWeight: typography.weight.medium},
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.35)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  sheet: {
    width: 360,
    maxWidth: '100%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    padding: 14,
    gap: 3,
  },
  sheetTitle: {
    fontSize: 14,
    lineHeight: 20,
    color: colors.text,
    fontWeight: typography.weight.medium,
    paddingHorizontal: 8,
    paddingVertical: 9,
  },
  action: {
    minHeight: 46,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 11,
    paddingHorizontal: 10,
    borderRadius: radii.control,
  },
  actionText: {flex: 1, fontSize: 14, color: colors.text},
  cancel: {
    marginTop: 4,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
    paddingTop: 12,
    paddingBottom: 6,
    alignItems: 'center',
  },
  cancelText: {fontSize: 13.5, color: colors.muted},
  dispatchSheet: {
    width: '100%',
    maxWidth: 480,
    backgroundColor: colors.surface,
    borderRadius: 14,
    padding: 18,
    gap: 10,
  },
  dispatchTitle: {fontSize: 15.5, fontWeight: typography.weight.bold, color: colors.text},
  dispatchTask: {fontSize: 13, color: colors.text2},
  dateRow: {flexDirection: 'row', alignItems: 'center', gap: 6},
  dateRowLabel: {fontSize: 13, color: colors.text2, marginRight: 4},
  dateArrow: {
    width: 28,
    height: 28,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  dateValue: {
    minWidth: 52,
    textAlign: 'center',
    fontSize: 13.5,
    color: colors.text,
    fontWeight: typography.weight.bold,
  },
  candList: {maxHeight: 260},
  candRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 9,
    paddingHorizontal: 10,
    borderRadius: 8,
  },
  candRowOn: {backgroundColor: colors.brandSoft},
  candDot: {width: 14, height: 14, borderRadius: 7, borderWidth: 2, borderColor: colors.border},
  candDotOn: {borderColor: colors.brand, backgroundColor: colors.brand},
  candName: {flex: 1, fontSize: 13.5, color: colors.text},
  candNameOn: {fontWeight: typography.weight.bold},
  hoursLabel: {fontSize: 13, color: colors.text2},
  hoursRow: {flexDirection: 'row', gap: 6, paddingVertical: 2, paddingRight: 8},
  hPill: {
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: 999,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  hPillOn: {backgroundColor: 'rgba(37,99,235,.10)', borderColor: colors.blue},
  hPillTxt: {fontSize: 13, color: colors.text2},
  hPillTxtOn: {color: colors.blue, fontWeight: typography.weight.medium},
  sheetErr: {fontSize: 12.5, color: '#b91c1c', paddingHorizontal: 8, paddingVertical: 4},
  deptChips: {flexDirection: 'row', gap: 6, paddingHorizontal: 10, paddingVertical: 6},
  deptChip: {
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: 999,
    borderWidth: 1,
    borderColor: colors.border,
    backgroundColor: colors.surface,
  },
  deptChipOn: {borderColor: colors.brand, backgroundColor: colors.brandSoft},
  deptChipText: {fontSize: 11.5, color: colors.text2},
  deptChipTextOn: {color: colors.brand, fontWeight: typography.weight.bold},
  sheetFoot: {flexDirection: 'row', justifyContent: 'flex-end', gap: 10, marginTop: 4},
  sheetCancel: {height: 38, justifyContent: 'center', paddingHorizontal: 14},
  sheetCancelText: {fontSize: 13, color: colors.text2},
  sheetSubmit: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    height: 38,
    paddingHorizontal: 16,
    borderRadius: radii.control,
    backgroundColor: colors.brand,
    justifyContent: 'center',
  },
  sheetSubmitText: {fontSize: 13, color: '#fff', fontWeight: typography.weight.bold},
});
