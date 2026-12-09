import React, {useEffect, useState} from 'react';
import {
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  useWindowDimensions,
  View,
} from 'react-native';
import {useMutation, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {Avatar} from '../../components/Avatar';
import {Icon, IconName} from '../../components/Icon';
import {PendingReqType, Task, taskIsOverdue} from '../../data/model';
import {taskAwaitingAccept} from '../../data/taskLifecycle';
import {useAuth} from '../auth/AuthProvider';
import {useNotificationSummary, useNotifications} from '../../data/more';
import type {NotifAction, NotifFlow, NotifItem} from '../../shared/api/endpoints';
import {useMemberName} from '../../data/names';
import {actOnNotification, listNotifications, taskAction} from '../../shared/api/endpoints';
import {useI18n} from '../../i18n';
import {DynamicText} from '../../shared/i18n/dynamicText';
import {
  actionDoneLabelKey,
  decidedStatusKey,
  isApprovalOverrideCancelled,
  notifOpenLabelKey,
  notifOpenTarget,
  resolveNotifTitle,
  sendWithOverrideConfirm,
  showLoadMore,
  groupNotifSections,
} from './notifModel';
import {confirmApprovalOverride} from './overrideConfirm';
import {WorkSelection, goalSelection, taskSelection} from '../../data/workbenchDirectory';
const REQ_LABEL_KEY: Record<PendingReqType, string> = {
  reschedule: 'notif.reqReschedule',
  transfer: 'notif.reqTransfer',
  delay: 'notif.reqDelay',
  block: 'notif.reqBlock',
  cancel: 'notif.reqCancel',
};
const CAT_ICON: Record<string, IconName> = {
  approval: 'check',
  task: 'inbox',
  plan: 'calendar',
  announcement: 'megaphone',
  digest: 'calendar',
  call: 'phone',
};
const KIND_ICON: Record<string, IconName> = {
  task_overdue: 'clock',
  task_due_soon: 'clock',
  task_escalated: 'bell',
  task_supervised: 'bell',
  call_missed: 'phone',
};
const CAT_TINT: Record<string, string> = {
  approval: colors.orange,
  plan: colors.blue,
  task: colors.primary,
  announcement: colors.brand,
  digest: colors.blue,
  call: colors.green,
};
function catTint(item: NotifItem): string {
  return CAT_TINT[item.category || ''] || colors.text2;
}
function itemIcon(item: NotifItem): IconName {
  return KIND_ICON[item.kind] || CAT_ICON[item.category || ''] || 'bell';
}
type NotifView = 'todo' | 'unread' | 'all';
const VIEWS: NotifView[] = ['todo', 'unread', 'all'];
const CAT_ORDER = ['approval', 'plan', 'task', 'call', 'announcement', 'digest'];
const TODO_SECTION_KEY: Record<string, string> = {
  approval: 'notif.summary.todo',
  plan: 'notif.summary.plans',
  task: 'notif.cat.task',
};
const WIDE_MIN = 960;
function ymdLocal(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}
function dayKey(iso?: string | null): string {
  if (!iso) return '0000-00-00';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '0000-00-00' : ymdLocal(d);
}
function dayLabel(k: string, t: (key: string) => string): string {
  const now = new Date();
  if (k === ymdLocal(now)) return t('day.today');
  if (k === ymdLocal(new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1)))
    return t('day.yesterday');
  const [, m, d] = k.split('-');
  return `${Number(m)}/${Number(d)}`;
}
function shortTime(iso?: string | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const p = (n: number) => String(n).padStart(2, '0');
  if (ymdLocal(d) === ymdLocal(new Date())) return `${p(d.getHours())}:${p(d.getMinutes())}`;
  return `${d.getMonth() + 1}/${d.getDate()}`;
}
function fullTime(iso?: string | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getMonth() + 1}/${d.getDate()} ${p(d.getHours())}:${p(d.getMinutes())}`;
}
function planReqDateHours(pr: any): string {
  if (!pr) return '';
  const raw = pr.plan_date || pr.target_date;
  if (!raw) return '';
  const d = new Date(/^\d{4}-\d{2}-\d{2}$/.test(raw) ? raw + 'T12:00:00' : raw);
  if (Number.isNaN(d.getTime())) return '';
  const md = `${d.getMonth() + 1}/${d.getDate()}`;
  const h =
    pr.estimate_hours != null
      ? ` · ${Math.round((Number(pr.estimate_hours) || 0) * 10) / 10}H`
      : '';
  return md + h;
}
async function confirmAsync(
  message: string,
  okLabel: string,
  cancelLabel: string,
): Promise<boolean> {
  const g = globalThis as {
    confirm?: (m: string) => boolean;
  };
  if (Platform.OS === 'web' && typeof g.confirm === 'function') return g.confirm(message);
  const {Alert} = await import('react-native');
  return new Promise((resolve) =>
    Alert.alert('', message, [
      {text: cancelLabel, style: 'cancel', onPress: () => resolve(false)},
      {text: okLabel, onPress: () => resolve(true)},
    ]),
  );
}
export function NotificationsScreen({
  me,
  tasks,
  canApprove,
  onTask,
  onTaskId,
  onNavigate,
  onPlanWeek,
  onPlanWork,
  onMine,
  onAnnouncement,
  onMessageUser,
  onFeedback,
}: {
  me: string;
  tasks: Task[];
  canApprove: boolean;
  onTask?: (t: Task) => void;
  onTaskId?: (id: string) => void;
  onNavigate?: (nav: string) => void;
  onPlanWeek?: (username: string, monday: string) => void;
  onPlanWork?: (sel: WorkSelection) => void;
  onMine?: (dest: 'tasks' | 'plan') => void;
  onAnnouncement?: (id: string) => void;
  onMessageUser?: (username: string) => void;
  onFeedback?: (id: string) => void;
}) {
  const {demo} = useAuth();
  const {t, locale} = useI18n();
  const qc = useQueryClient();
  const nameOf = useMemberName();
  const {width} = useWindowDimensions();
  const wide = width >= WIDE_MIN;
  const [view, setView] = useState<NotifView>('todo');
  const [cat, setCat] = useState<string>('all');
  const [catOpen, setCatOpen] = useState(false);
  const [selectedId, setSelectedId] = useState<string>('');
  const [readLocal, setReadLocal] = useState<Record<string, NotifItem>>({});
  const [detailOpen, setDetailOpen] = useState(false);
  const [checked, setChecked] = useState<Set<string>>(() => new Set());
  const [doneIds, setDoneIds] = useState<Record<string, string>>({});
  const [patched, setPatched] = useState<Record<string, NotifItem>>({});
  const [moreItems, setMoreItems] = useState<NotifItem[]>([]);
  const [moreCursor, setMoreCursor] = useState('');
  const [loadingMore, setLoadingMore] = useState(false);
  const [note, setNote] = useState('');
  const [noteOpen, setNoteOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [batchMsg, setBatchMsg] = useState('');
  const [seenCats, setSeenCats] = useState<Set<string>>(() => new Set());
  const feed = useNotifications(!demo, {
    category: view === 'todo' ? 'all' : cat,
    lang: locale,
    view,
  });
  const summary = useNotificationSummary(!demo);
  useEffect(() => {
    setMoreItems([]);
    setMoreCursor('');
    setChecked(new Set());
    setReadLocal({});
  }, [cat, view, locale]);
  useEffect(() => {
    const present = feed.items.map((it) => it.category || 'task');
    if (present.some((c) => !seenCats.has(c)))
      setSeenCats((prev) => new Set([...prev, ...present]));
  }, [feed.items, seenCats]);
  const act = useMutation({
    mutationFn: ({id, path, note: n}: {id: string; path: string; note?: string}) =>
      taskAction(id, path, n ? {note: n} : {}),
    onSuccess: () => qc.invalidateQueries({queryKey: ['tasks']}),
  });
  async function loadMore(cursor: string) {
    if (!cursor || loadingMore || view === 'todo') return;
    setLoadingMore(true);
    try {
      const r = await listNotifications(cursor, view === 'unread', 30, cat, locale, '');
      setMoreItems((prev) => [...prev, ...((r?.items || []) as NotifItem[])]);
      setMoreCursor(String(r?.next_cursor || ''));
    } catch {}
    setLoadingMore(false);
  }
  function notifParams(item: NotifItem): Record<string, string | number> {
    const p = item.payload || {};
    const params: Record<string, string | number> = {};
    for (const [k, v] of Object.entries(p))
      if (v != null && typeof v !== 'object') params[k] = String(v);
    if (p.actor) params.actor = nameOf(String(p.actor));
    if (p.target_assignee) params.target_assignee = nameOf(String(p.target_assignee));
    if (p.username) params.username = nameOf(String(p.username));
    if (item.kind === 'approval_decided') {
      params.statusText = t(decidedStatusKey(p.status));
    }
    return params;
  }
  const localText = (key: string | undefined, params: Record<string, string | number>): string => {
    if (!key || !key.startsWith('notif.')) return '';
    const raw = t(key);
    return raw === key ? '' : t(key, params);
  };
  const notifTitle = (item: NotifItem) => {
    const dyn = item.payload?.dynamic_title;
    if (dyn) return String(dyn);
    const params = notifParams(item);
    return resolveNotifTitle(item, (key) => localText(key, params)) || t('nav.notifications');
  };
  const notifDetail = (item: NotifItem) => {
    if (!item.body) return '';
    if (!item.body.startsWith('notif.')) return item.body;
    return localText(item.body_key || item.body, notifParams(item));
  };
  const rawItems: NotifItem[] = feed.hasFeed
    ? withReadLocal([...feed.items, ...moreItems], readLocal, view === 'unread')
    : derivedItems({me, tasks, nameOf, t});
  const feedItems = rawItems.map((it) => patched[it.id] || it);
  const allItems = feedItems;
  const nextCursor = feed.hasFeed ? moreCursor || feed.nextCursor : '';
  const effCat = view === 'todo' ? 'all' : cat;
  const shown = allItems.filter((it) => {
    if (view === 'todo' && !(it.actionable && !doneIds[it.id])) return false;
    if (view === 'unread' && it.read_at && !readLocal[it.id]) return false;
    if (effCat !== 'all' && (it.category || 'task') !== effCat) return false;
    return true;
  });
  type Section = {
    key: string;
    label: string;
    items: NotifItem[];
  };
  const sections: Section[] = groupNotifSections(shown, view, dayKey).map((section) => ({
    ...section,
    label:
      view === 'todo'
        ? t(TODO_SECTION_KEY[section.key] || 'notif.sectionOther')
        : dayLabel(section.key, t),
  }));
  const todoCount = Math.max(
    Number(summary.data.todo?.total || 0),
    view === 'todo' ? shown.length : 0,
  );
  const scopedCat = view !== 'todo' && cat !== 'all' ? cat : '';
  const unreadCount = feed.hasFeed
    ? scopedCat
      ? feed.categoryUnreadCount
      : feed.unreadCount
    : allItems.filter((it) => !it.read_at && (!scopedCat || (it.category || 'task') === scopedCat))
        .length;
  const catChips = CAT_ORDER.filter((c) => seenCats.has(c) || c === cat);
  useEffect(() => {
    if (selectedId && !shown.some((i) => i.id === selectedId)) {
      setSelectedId('');
      setDetailOpen(false);
    }
    if (wide && !selectedId && shown.length) setSelectedId(shown[0].id);
  }, [shown.map((i) => i.id).join(','), wide]);
  useEffect(() => {
    setNote('');
    setNoteOpen(false);
    setErr('');
  }, [selectedId]);
  const selected =
    shown.find((i) => i.id === selectedId) || allItems.find((i) => i.id === selectedId);
  function openItem(item: NotifItem) {
    setSelectedId(item.id);
    if (!wide) setDetailOpen(true);
    if (!item.read_at && !demo && !item.id.startsWith('local:') && !item.id.startsWith('todo:')) {
      setReadLocal((prev) => ({...prev, [item.id]: {...item, read_at: new Date().toISOString()}}));
      feed.markRead([item.id], {
        onError: () =>
          setReadLocal((prev) => {
            const next = {...prev};
            delete next[item.id];
            return next;
          }),
      });
    }
  }
  function openTarget(item: NotifItem) {
    const o = notifOpenTarget(item);
    if (!o) return;
    switch (o.kind) {
      case 'plan_week':
        return onPlanWeek ? onPlanWeek(o.username, o.monday) : onNavigate?.('workdesk');
      case 'announcement':
        return onAnnouncement ? onAnnouncement(o.id) : onNavigate?.('announcements');
      case 'dm':
        return onMessageUser ? onMessageUser(o.username) : onNavigate?.('chat');
      case 'task':
        return openTaskId(o.id);
      case 'my_plan':
        if (onPlanWeek && me) return onPlanWeek(me, o.monday);
        return onMine ? onMine('plan') : onNavigate?.('workdesk');
      case 'tasks':
        return onMine ? onMine('tasks') : onNavigate?.('workdesk');
      case 'work_goal':
        if (onPlanWork) return onPlanWork(goalSelection(o));
        return onMine ? onMine('plan') : onNavigate?.('workdesk');
      case 'work_task':
        if (onPlanWork) return onPlanWork(taskSelection(o));
        return onMine ? onMine('plan') : onNavigate?.('workdesk');
      case 'feedback':
        return onFeedback ? onFeedback(o.id) : onNavigate?.('mine');
      default:
        return onNavigate?.('workdesk');
    }
  }
  function openTaskId(id: string) {
    const tk = tasks.find((x) => x.id === id);
    if (tk && onTask) return onTask(tk);
    if (onTaskId) return onTaskId(id);
    return onNavigate?.('workdesk');
  }
  function overrideAsker(): (serverText: string) => Promise<boolean> {
    let answer: Promise<boolean> | null = null;
    return (serverText) => (answer ||= confirmApprovalOverride({t, nameOf, serverText}));
  }
  async function runAction(
    item: NotifItem,
    action: NotifAction,
    noteText: string,
    confirmOverride: (serverText: string) => Promise<boolean> = overrideAsker(),
  ): Promise<string> {
    if (item.id.startsWith('local:')) {
      const p = (item.payload || {}) as Record<string, unknown>;
      await act.mutateAsync({
        id: String(p.task_id || ''),
        path: action.id === 'approve' ? 'approve-request' : 'reject-request',
        note: noteText || undefined,
      });
      return '';
    }
    let r: Awaited<ReturnType<typeof actOnNotification>>;
    try {
      r = await sendWithOverrideConfirm(
        async (flag) => {
          const res = await actOnNotification(item.id, action.id, noteText || undefined, flag);
          if (res?.error) throw Object.assign(new Error(String(res.error)), {payload: res});
          return res;
        },
        {confirm: confirmOverride},
      );
    } catch (e: any) {
      const payload = e?.payload as
        | {
            stale?: boolean;
            item?: NotifItem;
            error?: string;
          }
        | undefined;
      if (payload?.stale && payload.item) {
        setPatched((p) => ({...p, [item.id]: payload.item as NotifItem}));
        return t('notif.stale');
      }
      if (payload?.error && !isApprovalOverrideCancelled(e)) return String(payload.error);
      throw e;
    }
    if (r?.stale && r.item) {
      setPatched((p) => ({...p, [item.id]: r.item as NotifItem}));
      return t('notif.stale');
    }
    if (r?.error) return String(r.error);
    if (r?.item) setPatched((p) => ({...p, [item.id]: r.item as NotifItem}));
    return '';
  }
  async function onDetailAction(item: NotifItem, action: NotifAction) {
    if (demo || busy) return;
    if (action.requires_note && !note.trim()) {
      setNoteOpen(true);
      setErr(t('notif.noteRequired'));
      return;
    }
    setBusy(true);
    setErr('');
    try {
      const msg = await runAction(item, action, note.trim());
      if (msg) {
        setErr(msg);
        return;
      }
      setDoneIds((d) => ({...d, [item.id]: t(actionDoneLabelKey(action.id))}));
      setNote('');
      setNoteOpen(false);
      feed.refetch();
    } catch (e: any) {
      if (isApprovalOverrideCancelled(e)) return;
      setErr(String(e?.message || t('notif.actionFailed')));
    } finally {
      setBusy(false);
    }
  }
  const selectable = shown.filter((it) => (it.actions || []).some((a) => a.id === 'approve'));
  const checkedCount = [...checked].filter((id) => selectable.some((it) => it.id === id)).length;
  function toggleCheck(id: string) {
    setChecked((s) => {
      const n = new Set(s);
      if (n.has(id)) n.delete(id);
      else n.add(id);
      return n;
    });
  }
  function toggleSection(items: NotifItem[]) {
    const ids = items.filter((it) => selectable.some((s) => s.id === it.id)).map((it) => it.id);
    const all = ids.length > 0 && ids.every((id) => checked.has(id));
    setChecked((s) => {
      const n = new Set(s);
      for (const id of ids) all ? n.delete(id) : n.add(id);
      return n;
    });
  }
  async function batchApprove() {
    if (busy || demo) return;
    const targets = selectable.filter((it) => checked.has(it.id));
    if (!targets.length) return;
    if (
      !(await confirmAsync(
        t('notif.batchApproveConfirm', {count: targets.length}),
        t('common.confirm'),
        t('common.cancel'),
      ))
    )
      return;
    setBusy(true);
    let ok = 0;
    let fail = 0;
    const askOverride = overrideAsker();
    for (const it of targets) {
      try {
        const action = (it.actions || []).find((a) => a.id === 'approve')!;
        const msg = await runAction(it, action, '', askOverride);
        if (msg) fail++;
        else {
          ok++;
          setDoneIds((d) => ({...d, [it.id]: t('notif.approved')}));
        }
      } catch (e) {
        if (isApprovalOverrideCancelled(e)) continue;
        fail++;
      }
    }
    setBusy(false);
    setChecked(new Set());
    setBatchMsg(t('notif.batchResult', {ok, fail}));
    feed.refetch();
    qc.invalidateQueries({queryKey: ['tasks']});
  }
  function renderRow(item: NotifItem) {
    const on = item.id === selectedId;
    const unread = !item.read_at && !item.id.startsWith('todo:');
    const resolved = doneIds[item.id];
    const canCheck = view === 'todo' && selectable.some((s) => s.id === item.id) && !resolved;
    const p = (item.payload || {}) as Record<string, unknown>;
    const actorU = String(p.actor || item.actor || '');
    const critical = item.priority === 'critical' && item.actionable && !resolved;
    const title = notifTitle(item);
    return (
      <Pressable
        key={item.id}
        onPress={() => openItem(item)}
        style={({hovered}: any) => [
          styles.row,
          hovered && !on && styles.rowHover,
          on && styles.rowOn,
        ]}
      >
        {on ? <View style={styles.rowAccent} /> : null}
        <View style={styles.rowLead}>
          {canCheck ? (
            <Pressable
              onPress={() => toggleCheck(item.id)}
              hitSlop={8}
              style={[styles.checkbox, checked.has(item.id) && styles.checkboxOn]}
            >
              {checked.has(item.id) ? <Icon name="check" size={11} color="#fff" /> : null}
            </Pressable>
          ) : (
            <View style={[styles.dot, unread && styles.dotOn]} />
          )}
        </View>
        {actorU ? (
          <Avatar name={nameOf(actorU)} username={actorU} size={26} />
        ) : (
          <View style={[styles.rowIcon, {backgroundColor: catTint(item) + '1a'}]}>
            <Icon name={itemIcon(item)} size={14} color={catTint(item)} />
          </View>
        )}
        <View style={styles.rowMain}>
          {p.dynamic_title ? (
            <DynamicText
              value={String(p.dynamic_title)}
              locale={locale}
              style={[styles.rowTitle, unread && styles.rowTitleUnread]}
              numberOfLines={1}
            />
          ) : (
            <Text style={[styles.rowTitle, unread && styles.rowTitleUnread]} numberOfLines={1}>
              {title}
            </Text>
          )}
          <Text style={styles.rowMeta} numberOfLines={1}>
            {[
              actorU ? nameOf(actorU) : '',
              t('notif.cat.' + (item.category || 'task')),
              resolved || String(p.meta_label || '') || notifDetail(item),
            ]
              .filter(Boolean)
              .join(' · ')}
          </Text>
        </View>
        <View style={styles.rowRight}>
          {critical ? <View style={styles.critDot} /> : null}
          <Text style={styles.rowTime}>{shortTime(item.created_at)}</Text>
        </View>
      </Pressable>
    );
  }
  function renderDetail() {
    if (!selected) {
      return (
        <View style={styles.detailEmpty}>
          <Icon name="inbox" size={28} color={colors.muted} />
          <Text style={styles.detailEmptyText}>{t('notif.detailEmpty')}</Text>
        </View>
      );
    }
    const item = selected;
    const p = (item.payload || {}) as Record<string, unknown>;
    const actorU = String(p.actor || item.actor || '');
    const resolved = doneIds[item.id];
    const actions = resolved ? [] : item.actions || [];
    const detail = notifDetail(item);
    const facts: [string, string][] = [];
    if (p.task_title) facts.push([t('notif.cat.task'), String(p.task_title)]);
    if (p.date) facts.push([t('notif.factDate'), String(p.date)]);
    if (p.start_date || p.end_date)
      facts.push([t('notif.factDate'), [p.start_date, p.end_date].filter(Boolean).join(' ~ ')]);
    if (p.reason) facts.push([t('notif.factReason'), String(p.reason)]);
    if (p.note) facts.push([t('notif.factNote'), String(p.note)]);
    if (p.summary && p.summary !== detail) facts.push([t('notif.factSummary'), String(p.summary)]);
    if (item.kind === 'call_missed') {
      const caller = String(p.caller || '');
      const callerName = String(p.caller_name || '') || (caller ? nameOf(caller) : '');
      if (callerName) facts.push([t('notif.factCaller'), callerName]);
      if (p.at) facts.push([t('notif.factCallTime'), fullTime(String(p.at))]);
    }
    const openTo = notifOpenTarget(item);
    const digest = item.kind === 'daily_plan' || item.kind === 'daily_summary';
    return (
      <ScrollView style={styles.detail} contentContainerStyle={styles.detailInner}>
        <View style={styles.detailCard}>
          {!wide ? (
            <Pressable style={styles.backBtn} onPress={() => setDetailOpen(false)}>
              <Icon name="chevronLeft" size={14} color={colors.text2} />
              <Text style={styles.backText}>{t('notif.back')}</Text>
            </Pressable>
          ) : null}
          {digest ? (
            <DailyDigestCard
              item={item}
              t={t}
              onOpenTask={openTaskId}
              onOpenWorkdesk={() => (onMine ? onMine('tasks') : onNavigate?.('workdesk'))}
            />
          ) : (
            <View>
              <View style={styles.detailHead}>
                <View style={[styles.detailIcon, {backgroundColor: catTint(item) + '1a'}]}>
                  <Icon name={itemIcon(item)} size={18} color={catTint(item)} />
                </View>
                <View style={{flex: 1, minWidth: 0}}>
                  <Text style={[styles.detailCat, {color: catTint(item)}]}>
                    {t('notif.cat.' + (item.category || 'task'))}
                  </Text>
                  {p.dynamic_title ? (
                    <DynamicText
                      value={String(p.dynamic_title)}
                      locale={locale}
                      style={styles.detailTitle}
                    />
                  ) : (
                    <Text style={styles.detailTitle}>{notifTitle(item)}</Text>
                  )}
                </View>
              </View>
              <View style={styles.detailWho}>
                {actorU ? <Avatar name={nameOf(actorU)} username={actorU} size={22} /> : null}
                {actorU ? <Text style={styles.detailWhoText}>{nameOf(actorU)}</Text> : null}
                <Text style={styles.detailTime}>{fullTime(item.created_at)}</Text>
              </View>
              {detail ? <Text style={styles.detailBody}>{detail}</Text> : null}
              {facts.length ? (
                <View style={styles.facts}>
                  {facts.map(([k, v], i) => (
                    <View key={i} style={styles.factRow}>
                      <Text style={styles.factKey}>{k}</Text>
                      <Text style={styles.factVal}>{v}</Text>
                    </View>
                  ))}
                </View>
              ) : null}
              {p.capacity_warning ? (
                <Text style={styles.warnText}>
                  ⚠{' '}
                  {typeof p.capacity_warning === 'string'
                    ? p.capacity_warning
                    : t('task.capacityOver')}
                </Text>
              ) : null}
              <FlowSteps flow={item.flow} t={t} />
              {resolved ? <Text style={styles.resolvedTag}>{resolved}</Text> : null}
              {noteOpen ? (
                <TextInput
                  style={styles.noteInput}
                  value={note}
                  onChangeText={(v) => {
                    setNote(v);
                    if (err) setErr('');
                  }}
                  placeholder={t('notif.notePlaceholder')}
                  placeholderTextColor={colors.muted}
                  maxLength={300}
                  multiline
                  textAlignVertical="top"
                />
              ) : null}
              {err ? <Text style={styles.errText}>{err}</Text> : null}
              <View style={styles.detailActions}>
                {actions.map((a) => {
                  const solid = a.style === 'primary';
                  const danger = a.style === 'danger';
                  return (
                    <Pressable
                      key={a.id}
                      disabled={busy}
                      style={[
                        solid ? styles.btnPrimary : danger ? styles.btnDanger : styles.btnNeutral,
                        busy && styles.btnBusy,
                      ]}
                      onPress={() => {
                        if (a.requires_note && !noteOpen) {
                          setNoteOpen(true);
                          return;
                        }
                        onDetailAction(item, a);
                      }}
                    >
                      <Text
                        style={
                          solid
                            ? styles.btnPrimaryText
                            : danger
                              ? styles.btnDangerText
                              : styles.btnNeutralText
                        }
                      >
                        {t(a.label)}
                      </Text>
                    </Pressable>
                  );
                })}
                {openTo ? (
                  <Pressable style={styles.btnNeutral} onPress={() => openTarget(item)}>
                    <Text style={styles.btnNeutralText}>{t(notifOpenLabelKey(openTo))}</Text>
                  </Pressable>
                ) : null}
              </View>
            </View>
          )}
        </View>
      </ScrollView>
    );
  }
  const list = (
    <ScrollView style={styles.list} contentContainerStyle={styles.listInner}>
      {sections.length === 0 ? (
        feed.loading ? (
          <View style={styles.empty}>
            <Text style={styles.emptyText}>{t('notif.loading')}</Text>
          </View>
        ) : feed.error ? (
          <View style={styles.empty}>
            <Icon name="refresh" size={22} color={colors.muted} />
            <Text style={styles.emptyText}>{t('notif.loadFailed')}</Text>
            <Pressable onPress={() => feed.refetch()}>
              <Text style={styles.secAction}>{t('common.retry')}</Text>
            </Pressable>
          </View>
        ) : (
          <View style={styles.empty}>
            <Icon name="check" size={22} color={colors.green} />
            <Text style={styles.emptyText}>
              {view === 'todo' ? t('notif.emptyTodo') : t('notif.filterEmpty')}
            </Text>
          </View>
        )
      ) : null}
      {sections.map((sec) => {
        const secSelectable = sec.items.filter((it) => selectable.some((s) => s.id === it.id));
        const allOn = secSelectable.length > 0 && secSelectable.every((it) => checked.has(it.id));
        return (
          <View key={sec.key}>
            <View style={styles.secHead}>
              <Text style={styles.secLabel}>{sec.label}</Text>
              <Text style={styles.secCount}>{sec.items.length}</Text>
              <View style={{flex: 1}} />
              {view === 'todo' && secSelectable.length > 1 ? (
                <Pressable onPress={() => toggleSection(sec.items)} hitSlop={6}>
                  <Text style={styles.secAction}>
                    {allOn ? t('notif.clearSel') : t('notif.selectAll')}
                  </Text>
                </Pressable>
              ) : null}
            </View>
            {sec.items.map(renderRow)}
          </View>
        );
      })}

      {showLoadMore(view, nextCursor) && !(view === 'unread' && unreadCount === 0) ? (
        <Pressable
          style={styles.loadMore}
          onPress={() => loadMore(nextCursor)}
          disabled={loadingMore}
        >
          <Text style={styles.loadMoreText}>
            {loadingMore ? t('notif.loading') : t('notif.loadEarlier')}
          </Text>
        </Pressable>
      ) : null}
    </ScrollView>
  );
  return (
    <View style={styles.root}>
      <View style={styles.head}>
        <Text style={styles.title}>{t('notif.title')}</Text>
        <View style={styles.segment}>
          {VIEWS.map((v) => {
            const on = view === v;
            const badge = v === 'todo' ? todoCount : v === 'unread' ? unreadCount : 0;
            return (
              <Pressable
                key={v}
                style={[styles.segItem, on && styles.segItemOn]}
                onPressIn={() => setView(v)}
                onPress={() => setView(v)}
              >
                <Text style={[styles.segText, on && styles.segTextOn]}>{t('notif.view.' + v)}</Text>
                {badge > 0 ? (
                  <Text style={[styles.segBadge, on && styles.segBadgeOn]}>
                    {badge > 99 ? '99+' : badge}
                  </Text>
                ) : null}
              </Pressable>
            );
          })}
        </View>
        <View style={{flex: 1}} />
        {view !== 'todo' ? (
          <View style={styles.catWrap}>
            <Pressable style={styles.catBtn} onPress={() => setCatOpen((o) => !o)}>
              <Text style={styles.catBtnText}>
                {cat === 'all' ? t('notif.allCategories') : t('notif.cat.' + cat)}
              </Text>
              <Icon name="chevronDown" size={12} color={colors.muted} />
            </Pressable>
            {catOpen ? (
              <View style={styles.catMenu}>
                {['all', ...catChips].map((c) => (
                  <Pressable
                    key={c}
                    style={styles.catOpt}
                    onPress={() => {
                      setCat(c);
                      setCatOpen(false);
                    }}
                  >
                    <Text style={[styles.catOptText, cat === c && styles.catOptTextOn]}>
                      {c === 'all' ? t('notif.allCategories') : t('notif.cat.' + c)}
                    </Text>
                  </Pressable>
                ))}
              </View>
            ) : null}
          </View>
        ) : null}
        <Pressable
          style={[
            styles.markAllBtn,
            (unreadCount === 0 || feed.markingAll) && styles.markAllBtnOff,
          ]}
          disabled={unreadCount === 0 || feed.markingAll}
          onPress={() => {
            setReadLocal({});
            feed.markAll(scopedCat);
          }}
        >
          <Text style={[styles.markAllText, unreadCount === 0 && styles.markAllTextOff]}>
            {t('notif.markAllRead')}
          </Text>
        </Pressable>
      </View>

      <View style={styles.body}>
        {wide ? (
          <>
            <View style={styles.listPane}>{list}</View>
            <View style={styles.detailPane}>{renderDetail()}</View>
          </>
        ) : detailOpen && selected ? (
          renderDetail()
        ) : (
          list
        )}
      </View>

      {checkedCount > 0 ? (
        <View style={styles.batchBar}>
          <Text style={styles.batchText}>{t('notif.selectedCount', {count: checkedCount})}</Text>
          <View style={{flex: 1}} />
          <Pressable style={styles.btnNeutral} onPress={() => setChecked(new Set())}>
            <Text style={styles.btnNeutralText}>{t('notif.clearSel')}</Text>
          </Pressable>
          <Pressable
            style={[styles.btnPrimary, busy && styles.btnBusy]}
            disabled={busy}
            onPress={batchApprove}
          >
            <Text style={styles.btnPrimaryText}>{t('notif.batchApprove')}</Text>
          </Pressable>
        </View>
      ) : batchMsg ? (
        <Pressable style={styles.batchBar} onPress={() => setBatchMsg('')}>
          <Text style={styles.batchText}>{batchMsg}</Text>
        </Pressable>
      ) : null}
    </View>
  );
}
function FlowSteps({flow, t}: {flow?: NotifFlow; t: (k: string) => string}) {
  if (!flow || !flow.steps?.length) return null;
  const tone = (st: string) =>
    st === 'approved'
      ? colors.green
      : st === 'current'
        ? colors.brand
        : st === 'returned' || st === 'rejected'
          ? colors.red
          : colors.muted;
  return (
    <View style={styles.flowBox}>
      <Text style={styles.flowTitle}>{t('notif.flowTitle')}</Text>
      {flow.steps.map((st, i) => (
        <View key={i} style={styles.flowStep}>
          <View style={styles.flowRail}>
            <View
              style={[
                styles.flowDot,
                {
                  borderColor: tone(st.status),
                  backgroundColor:
                    st.status === 'approved' || st.status === 'current'
                      ? tone(st.status)
                      : colors.surface,
                },
              ]}
            >
              {st.status === 'approved' ? <Icon name="check" size={9} color="#fff" /> : null}
            </View>
            {i < flow.steps.length - 1 ? (
              <View
                style={[
                  styles.flowLine,
                  st.status === 'approved' && {backgroundColor: colors.green},
                ]}
              />
            ) : null}
          </View>
          <View style={styles.flowMain}>
            <View style={styles.flowHead}>
              <Text style={[styles.flowLabel, st.status === 'current' && {color: colors.brand}]}>
                {st.label}
              </Text>
              <Text style={[styles.flowStatus, {color: tone(st.status)}]}>
                {t('notif.flow.status.' + st.status)}
              </Text>
            </View>
            <Text style={styles.flowNames} numberOfLines={2}>
              {(st.by ? [st.by] : st.approvers).join('、')}
              {st.at ? '  ·  ' + fullTime(st.at) : ''}
            </Text>
            {st.note ? <Text style={styles.flowNote}>{st.note}</Text> : null}
          </View>
        </View>
      ))}
    </View>
  );
}
function withReadLocal(
  items: NotifItem[],
  readLocal: Record<string, NotifItem>,
  keepMissing: boolean,
): NotifItem[] {
  const ids = Object.keys(readLocal);
  if (!ids.length) return items;
  const seen = new Set(items.map((it) => it.id));
  const merged = items.map((it) =>
    readLocal[it.id] ? {...it, read_at: it.read_at || readLocal[it.id].read_at} : it,
  );
  if (!keepMissing) return merged;
  const missing = ids.filter((id) => !seen.has(id)).map((id) => readLocal[id]);
  if (!missing.length) return merged;
  return [...merged, ...missing].sort((a, b) =>
    String(b.created_at || '').localeCompare(String(a.created_at || '')),
  );
}
function derivedItems({
  me,
  tasks,
  nameOf,
  t,
}: {
  me: string;
  tasks: Task[];
  nameOf: (u?: string) => string;
  t: (k: string, v?: Record<string, string | number>) => string;
}): NotifItem[] {
  const approveAction: NotifAction = {
    id: 'approve',
    label: 'notif.action.approve',
    style: 'primary',
  };
  const returnAction: NotifAction = {
    id: 'return',
    label: 'notif.action.return',
    style: 'danger',
    requires_note: true,
  };
  const out: NotifItem[] = [];
  const meLc = me.toLowerCase();
  const nowIso = new Date().toISOString();
  for (const task of tasks) {
    const pr = task.pending_request;
    if (!pr || pr.status !== 'pending' || (task.created_by || '').toLowerCase() !== meLc) continue;
    const isPlanT = !!task.plan_kind || task.estimate_hours != null;
    const bits = [pr.reason || pr.note || ''];
    if (pr.target_date || pr.plan_date)
      bits.push(
        isPlanT
          ? t('notif.planTo', {date: planReqDateHours(pr)})
          : t('notif.expectDate', {date: fullTime(pr.target_date)}),
      );
    if (pr.target_assignee) bits.push(t('notif.transferTo', {name: nameOf(pr.target_assignee)}));
    out.push({
      id: 'local:task:' + task.id,
      kind: 'approval_requested',
      title: '',
      body: bits.filter(Boolean).join(' · '),
      created_at: task.created_at || nowIso,
      actor: pr.requested_by,
      payload: {
        task_id: task.id,
        actor: pr.requested_by,
        dynamic_title: task.message || '',
        meta_label: REQ_LABEL_KEY[pr.type] ? t(REQ_LABEL_KEY[pr.type]) : pr.type || '',
        ...(pr.capacity_warning ? {capacity_warning: pr.capacity_warning as string | boolean} : {}),
      },
      category: 'approval',
      priority: 'critical',
      actionable: true,
      actions: [approveAction, returnAction],
      target: {type: 'task', id: task.id, task_id: task.id},
    });
  }
  const nowMs = Date.now();
  for (const tk of tasks) {
    if (tk.status === 'done' || tk.status === 'cancelled') continue;
    if (!(tk.assignees || []).some((a) => (a || '').toLowerCase() === meLc)) continue;
    const overdue = taskIsOverdue(tk, nowMs);
    const reasons: string[] = [];
    if (taskAwaitingAccept(tk)) reasons.push(t('notif.alertPendingAccept'));
    if (overdue) reasons.push(t('notif.alertOverdue'));
    if (tk.supervision_started_at) reasons.push(t('notif.alertSupervise'));
    if (!reasons.length) continue;
    out.push({
      id: 'local:alert:' + tk.id,
      kind: overdue ? 'task_overdue' : 'task_supervised',
      title: '',
      body: tk.due_at ? t('notif.alertDue', {time: fullTime(tk.due_at)}) : '',
      created_at: tk.due_at || tk.created_at || nowIso,
      payload: {task_id: tk.id, dynamic_title: tk.message || '', meta_label: reasons.join(' · ')},
      category: 'task',
      priority: overdue ? 'critical' : 'high',
      actionable: false,
      target: {type: 'task', id: tk.id, task_id: tk.id},
    });
  }
  return out;
}
type DigestTaskItem = {
  id?: string;
  title?: string;
  due_at?: string;
  assignee_name?: string;
};
type DigestDeptItem = {
  department?: string;
  completed?: number;
  overdue?: number;
  completion_rate?: number;
};
function DailyDigestCard({
  item,
  t,
  onOpenTask,
  onOpenWorkdesk,
}: {
  item: NotifItem;
  t: (k: string, v?: Record<string, string | number>) => string;
  onOpenTask: (id: string) => void;
  onOpenWorkdesk: () => void;
}) {
  const p = (item.payload || {}) as Record<string, unknown>;
  const isPlan = item.kind === 'daily_plan';
  const role = String(p.role || 'staff');
  const tint = isPlan ? colors.blue : colors.brand;
  const title =
    item.title && !item.title.startsWith('notif.')
      ? item.title
      : t(`notif.kind.${item.kind}.title`);
  const list = (isPlan ? p.due_today : p.unfinished) as DigestTaskItem[] | undefined;
  const items = Array.isArray(list) ? list : [];
  const visible = items.slice(0, 5);
  const more = Math.max(0, items.length - visible.length);
  const depts = (Array.isArray(p.by_department) ? (p.by_department as DigestDeptItem[]) : []).slice(
    0,
    8,
  );
  const primaryNum = Number((isPlan ? p.due_today_count : p.completed_count) || 0);
  const secondaryNum = Number((isPlan ? p.in_progress_count : p.overdue_count) || 0);
  const showByDept = (role === 'manager' || role === 'boss') && depts.length > 0;
  return (
    <View>
      <View style={styles.detailHead}>
        <View style={styles.detailIcon}>
          <Icon name="calendar" size={18} color={tint} />
        </View>
        <View style={{flex: 1}}>
          <Text style={styles.detailCat}>{t('notif.cat.digest')}</Text>
          <Text style={styles.detailTitle}>{title}</Text>
        </View>
      </View>
      <Text style={styles.detailTime}>{fullTime(item.created_at)}</Text>
      <View style={styles.digestStats}>
        <View style={styles.digestStatBox}>
          <Text style={[styles.digestStatNum, {color: tint}]}>{primaryNum}</Text>
          <Text style={styles.digestStatLabel}>
            {t(isPlan ? 'notif.digest.dueToday' : 'notif.digest.completed')}
          </Text>
        </View>
        <View
          style={[
            styles.digestStatBox,
            {borderLeftWidth: StyleSheet.hairlineWidth, borderLeftColor: colors.border},
          ]}
        >
          <Text style={[styles.digestStatNum, {color: isPlan ? colors.muted : colors.red}]}>
            {secondaryNum}
          </Text>
          <Text style={styles.digestStatLabel}>
            {t(isPlan ? 'notif.digest.inProgress' : 'notif.digest.overdue')}
          </Text>
        </View>
      </View>
      {visible.length > 0 ? (
        <View style={styles.digestSection}>
          <Text style={styles.digestSectionLabel}>
            {t(isPlan ? 'notif.digest.dueToday' : 'notif.digest.unfinishedList')}
          </Text>
          {visible.map((it, i) => {
            const tid = String(it.id || '');
            const due = it.due_at ? fullTime(it.due_at) : '';
            const owner = it.assignee_name ? String(it.assignee_name) : '';
            return (
              <Pressable
                key={'di' + i + tid}
                style={styles.digestRow}
                onPress={() => (tid ? onOpenTask(tid) : onOpenWorkdesk())}
              >
                <View style={{flex: 1, minWidth: 0}}>
                  <Text style={styles.digestRowTitle} numberOfLines={1}>
                    {it.title || ''}
                  </Text>
                  {owner || due ? (
                    <Text style={styles.digestRowMeta} numberOfLines={1}>
                      {[owner, due ? t('notif.digest.dueAt', {time: due}) : '']
                        .filter(Boolean)
                        .join('  ·  ')}
                    </Text>
                  ) : null}
                </View>
                <Icon name="chevronRight" size={14} color={colors.muted} />
              </Pressable>
            );
          })}
          {more > 0 ? (
            <Pressable onPress={onOpenWorkdesk}>
              <Text style={styles.digestMore}>{t('notif.digest.moreCount', {count: more})}</Text>
            </Pressable>
          ) : null}
        </View>
      ) : null}
      {showByDept ? (
        <View style={styles.digestSection}>
          <Text style={styles.digestSectionLabel}>{t('notif.digest.byDepartment')}</Text>
          {depts.map((d, i) => {
            const pct = Math.round(Math.max(0, Math.min(1, Number(d.completion_rate || 0))) * 100);
            const barColor = pct >= 80 ? colors.green : pct >= 50 ? colors.orange : colors.red;
            return (
              <View key={'dep' + i} style={styles.deptRow}>
                <Text style={[styles.deptCell, {flex: 2}]} numberOfLines={1}>
                  {d.department || '-'}
                </Text>
                <Text style={[styles.deptCell, styles.deptNumCell, {color: colors.green}]}>
                  {Number(d.completed || 0)}
                </Text>
                <Text style={[styles.deptCell, styles.deptNumCell, {color: colors.red}]}>
                  {Number(d.overdue || 0)}
                </Text>
                <View style={[styles.deptCellBar, {flex: 2}]}>
                  <View style={styles.barTrack}>
                    <View
                      style={[
                        styles.barFill,
                        {width: (pct + '%') as `${number}%`, backgroundColor: barColor},
                      ]}
                    />
                  </View>
                  <Text style={styles.barText}>{pct}%</Text>
                </View>
              </View>
            );
          })}
        </View>
      ) : null}
      <Pressable style={styles.btnLink} onPress={onOpenWorkdesk}>
        <Text style={styles.btnLinkText}>{t('notif.openTask')}</Text>
        <Icon name="arrowRight" size={12} color={colors.blue} />
      </Pressable>
    </View>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, backgroundColor: colors.surface},
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 14,
    paddingHorizontal: 20,
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
    zIndex: 20,
  },
  title: {fontSize: 17, fontWeight: typography.weight.bold, color: colors.text},
  segment: {
    flexDirection: 'row',
    backgroundColor: colors.surface2,
    borderRadius: radii.control,
    padding: 3,
    gap: 2,
  },
  segItem: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 12,
    paddingVertical: 5,
    borderRadius: 9,
  },
  segItemOn: {
    backgroundColor: colors.surface,
    ...(Platform.OS === 'web' ? ({boxShadow: '0 1px 2px rgba(15,23,42,0.08)'} as any) : {}),
  },
  segText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  segTextOn: {color: colors.text, fontWeight: typography.weight.bold},
  segBadge: {
    fontSize: 11,
    color: colors.text2,
    backgroundColor: colors.border,
    borderRadius: radii.pill,
    minWidth: 18,
    textAlign: 'center',
    paddingHorizontal: 5,
    paddingVertical: 1,
    overflow: 'hidden',
    fontWeight: typography.weight.bold,
  },
  segBadgeOn: {backgroundColor: colors.brand, color: '#fff'},
  catWrap: {position: 'relative', zIndex: 30},
  catBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 10,
    paddingVertical: 6,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  catBtnText: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  catMenu: {
    position: 'absolute',
    top: 34,
    right: 0,
    minWidth: 140,
    backgroundColor: colors.surface,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingVertical: 4,
    ...(Platform.OS === 'web' ? ({boxShadow: '0 8px 24px rgba(15,23,42,0.12)'} as any) : {}),
  },
  catOpt: {paddingHorizontal: 14, paddingVertical: 8},
  catOptText: {fontSize: 13, color: colors.text2},
  catOptTextOn: {color: colors.brand, fontWeight: typography.weight.bold},
  markAllBtn: {paddingHorizontal: 10, paddingVertical: 6},
  markAllBtnOff: {opacity: 0.5},
  markAllText: {fontSize: 12.5, color: colors.blue, fontWeight: typography.weight.medium},
  markAllTextOff: {color: colors.muted},
  body: {flex: 1, flexDirection: 'row'},
  listPane: {
    width: 420,
    borderRightWidth: StyleSheet.hairlineWidth,
    borderRightColor: colors.border,
  },
  detailPane: {flex: 1, backgroundColor: colors.bg},
  list: {flex: 1},
  listInner: {paddingBottom: 80},
  secHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 16,
    paddingTop: 14,
    paddingBottom: 6,
  },
  secLabel: {fontSize: 12, color: colors.muted, fontWeight: typography.weight.bold},
  secCount: {
    fontSize: 11,
    color: colors.text2,
    backgroundColor: colors.surface2,
    borderRadius: radii.pill,
    paddingHorizontal: 6,
    paddingVertical: 1,
    overflow: 'hidden',
    fontWeight: typography.weight.bold,
  },
  secAction: {fontSize: 12, color: colors.blue, fontWeight: typography.weight.medium},
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingVertical: 10,
    paddingRight: 14,
    paddingLeft: 8,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
    position: 'relative',
  },
  rowHover: {backgroundColor: colors.bg},
  rowOn: {backgroundColor: colors.brandSoft},
  rowAccent: {
    position: 'absolute',
    left: 0,
    top: 6,
    bottom: 6,
    width: 3,
    borderRadius: 2,
    backgroundColor: colors.brand,
  },
  rowLead: {width: 18, alignItems: 'center'},
  dot: {width: 7, height: 7, borderRadius: 4, backgroundColor: 'transparent'},
  dotOn: {backgroundColor: colors.brand},
  checkbox: {
    width: 16,
    height: 16,
    borderRadius: 4,
    borderWidth: 1.5,
    borderColor: colors.muted,
    alignItems: 'center',
    justifyContent: 'center',
  },
  checkboxOn: {backgroundColor: colors.brand, borderColor: colors.brand},
  rowIcon: {
    width: 26,
    height: 26,
    borderRadius: 8,
    backgroundColor: colors.surface2,
    alignItems: 'center',
    justifyContent: 'center',
  },
  rowMain: {flex: 1, minWidth: 0},
  rowTitle: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  rowTitleUnread: {fontWeight: typography.weight.bold},
  rowMeta: {fontSize: 11.5, color: colors.muted, marginTop: 2},
  rowRight: {flexDirection: 'row', alignItems: 'center', gap: 6},
  critDot: {width: 6, height: 6, borderRadius: 3, backgroundColor: colors.brand},
  rowTime: {fontSize: 11.5, color: colors.muted, minWidth: 34, textAlign: 'right'},
  empty: {alignItems: 'center', gap: 8, paddingVertical: 48},
  emptyText: {fontSize: 13, color: colors.muted},
  loadMore: {alignSelf: 'center', paddingHorizontal: 18, paddingVertical: 10},
  loadMoreText: {fontSize: 12.5, color: colors.blue, fontWeight: typography.weight.medium},
  detail: {flex: 1},
  detailInner: {padding: 20, maxWidth: 760},
  detailCard: {
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    padding: 22,
  },
  detailEmpty: {flex: 1, alignItems: 'center', justifyContent: 'center', gap: 10},
  detailEmptyText: {fontSize: 13, color: colors.muted},
  backBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    marginBottom: 12,
    alignSelf: 'flex-start',
  },
  backText: {fontSize: 13, color: colors.text2},
  detailHead: {flexDirection: 'row', alignItems: 'flex-start', gap: 12, marginBottom: 10},
  detailIcon: {
    width: 38,
    height: 38,
    borderRadius: 10,
    backgroundColor: colors.surface2,
    alignItems: 'center',
    justifyContent: 'center',
  },
  detailCat: {
    fontSize: 11.5,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    marginBottom: 2,
  },
  detailTitle: {
    fontSize: 17,
    fontWeight: typography.weight.bold,
    color: colors.text,
    lineHeight: 24,
  },
  detailWho: {flexDirection: 'row', alignItems: 'center', gap: 8, marginBottom: 14},
  detailWhoText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  detailTime: {fontSize: 12, color: colors.muted, marginLeft: 'auto'},
  detailBody: {fontSize: 14, color: colors.text, lineHeight: 22, marginBottom: 12},
  facts: {
    backgroundColor: colors.bg,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingHorizontal: 14,
    paddingVertical: 6,
    marginBottom: 12,
  },
  factRow: {flexDirection: 'row', gap: 12, paddingVertical: 6},
  factKey: {fontSize: 12.5, color: colors.muted, width: 64},
  factVal: {fontSize: 13, color: colors.text, flex: 1, lineHeight: 19},
  warnText: {
    fontSize: 12.5,
    color: '#b91c1c',
    fontWeight: typography.weight.medium,
    marginBottom: 8,
  },
  resolvedTag: {
    fontSize: 13,
    color: colors.green,
    fontWeight: typography.weight.medium,
    marginBottom: 8,
  },
  noteInput: {
    minHeight: 72,
    backgroundColor: colors.surface,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 13,
    color: colors.text,
    marginBottom: 8,
  },
  errText: {fontSize: 12.5, color: '#b91c1c', marginBottom: 8},
  detailActions: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    marginTop: 4,
    flexWrap: 'wrap',
  },
  btnPrimary: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 18,
    paddingVertical: 8,
  },
  btnPrimaryText: {color: '#fff', fontSize: 13, fontWeight: typography.weight.medium},
  btnDanger: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 16,
    paddingVertical: 8,
  },
  btnDangerText: {color: colors.text2, fontSize: 13, fontWeight: typography.weight.medium},
  btnNeutral: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 8,
  },
  btnNeutralText: {color: colors.text2, fontSize: 13, fontWeight: typography.weight.medium},
  btnBusy: {opacity: 0.5},
  btnLink: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 3,
    paddingHorizontal: 6,
    paddingVertical: 8,
    marginLeft: 'auto',
  },
  btnLinkText: {fontSize: 13, color: colors.blue, fontWeight: typography.weight.medium},
  batchBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 20,
    paddingVertical: 10,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
    backgroundColor: colors.surface,
  },
  batchText: {fontSize: 13, color: colors.text, fontWeight: typography.weight.medium},
  flowBox: {
    marginTop: 4,
    marginBottom: 14,
    paddingTop: 12,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  flowTitle: {
    fontSize: 11.5,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    marginBottom: 8,
  },
  flowStep: {flexDirection: 'row', gap: 10, minHeight: 40},
  flowRail: {width: 16, alignItems: 'center'},
  flowDot: {
    width: 14,
    height: 14,
    borderRadius: 7,
    borderWidth: 2,
    alignItems: 'center',
    justifyContent: 'center',
    marginTop: 2,
  },
  flowLine: {flex: 1, width: 2, backgroundColor: colors.border, marginVertical: 2},
  flowMain: {flex: 1, paddingBottom: 10},
  flowHead: {flexDirection: 'row', alignItems: 'center', gap: 8},
  flowLabel: {fontSize: 13, color: colors.text, fontWeight: typography.weight.medium},
  flowStatus: {fontSize: 11.5, fontWeight: typography.weight.bold},
  flowNames: {fontSize: 12.5, color: colors.text2, marginTop: 2},
  flowNote: {
    fontSize: 12.5,
    color: colors.text2,
    marginTop: 4,
    backgroundColor: colors.bg,
    borderRadius: 8,
    paddingHorizontal: 8,
    paddingVertical: 5,
  },
  digestStats: {
    flexDirection: 'row',
    backgroundColor: colors.surface,
    borderRadius: radii.control,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingVertical: 12,
    marginTop: 12,
    marginBottom: 6,
  },
  digestStatBox: {flex: 1, alignItems: 'center'},
  digestStatNum: {fontSize: 26, fontWeight: typography.weight.bold, lineHeight: 30},
  digestStatLabel: {fontSize: 11.5, color: colors.muted, marginTop: 2},
  digestSection: {marginTop: 12},
  digestSectionLabel: {
    fontSize: 11.5,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    marginBottom: 6,
  },
  digestRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingVertical: 7,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
  },
  digestRowTitle: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  digestRowMeta: {fontSize: 11.5, color: colors.muted, marginTop: 2},
  digestMore: {
    fontSize: 12,
    color: colors.blue,
    marginTop: 6,
    fontWeight: typography.weight.medium,
  },
  deptRow: {flexDirection: 'row', alignItems: 'center', paddingVertical: 7},
  deptCell: {fontSize: 12.5, color: colors.text},
  deptNumCell: {flex: 1, textAlign: 'center', fontWeight: typography.weight.medium},
  deptCellBar: {flexDirection: 'row', alignItems: 'center', gap: 6},
  barTrack: {
    flex: 1,
    height: 6,
    backgroundColor: colors.surface2,
    borderRadius: 3,
    overflow: 'hidden',
  },
  barFill: {height: '100%', borderRadius: 3},
  barText: {fontSize: 11, color: colors.text2, minWidth: 30, textAlign: 'right'},
});
