import React, {useEffect, useState} from 'react';
import {Pressable, ScrollView, StyleSheet, Text, TextInput, View} from 'react-native';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon, type IconName} from '../../components/Icon';
import {Avatar} from '../../components/Avatar';
import {apiJson} from '../../shared/api/http';
import {MessagePushSettings} from './MessagePushSettings';
import {useAuth} from '../auth/AuthProvider';
import {roleTitleI18nKey} from '../../shared/api/auth';
import {useI18n, LOCALES} from '../../i18n';
import {
  msgSoundEnabled,
  setMsgSoundEnabled,
  desktopNotifyEnabled,
  setDesktopNotify,
  enableDesktopNotify,
} from '../../shared/messageAlerts';
import {Platform} from 'react-native';
import {
  getNotificationPrefs,
  listReleaseNotes,
  putNotificationPrefs,
  resetMmPassword,
  updateDisplayName,
  uploadAvatar,
} from '../../shared/api/endpoints';
import {localToday} from './meModel';
import type {MineDestination} from './mineNavigation';
import {FeedbackPanel} from './FeedbackScreen';
function pickImageBase64(): Promise<{
  mime: string;
  base64: string;
} | null> {
  return new Promise((resolve) => {
    if (Platform.OS !== 'web' || typeof document === 'undefined') return resolve(null);
    const input = document.createElement('input');
    input.type = 'file';
    input.accept = 'image/*';
    input.onchange = () => {
      const f = input.files?.[0];
      if (!f) return resolve(null);
      const reader = new FileReader();
      reader.onload = () => {
        const r = String(reader.result || '');
        const i = r.indexOf(',');
        resolve({mime: f.type || 'image/png', base64: i >= 0 ? r.slice(i + 1) : r});
      };
      reader.onerror = () => resolve(null);
      reader.readAsDataURL(f);
    };
    input.click();
  });
}
const NOTIF_KEY: Record<string, string> = {
  task_assigned: 'notifTaskAssigned',
  task_updated: 'notifTaskUpdated',
  daily_report: 'notifDailyReport',
  chat_message: 'notifChatMessage',
  incoming_call: 'notifIncomingCall',
  approval: 'notifApproval',
  reminder: 'notifReminder',
  system: 'notifSystem',
  mention: 'notifMention',
  channel_invite: 'notifChannelInvite',
  group_message: 'notifGroupMessage',
};
function Group({children, style}: {children: React.ReactNode; style?: any}) {
  const rows = React.Children.toArray(children).filter(Boolean);
  return (
    <View style={[styles.group, style]}>
      {rows.map((c, i) => (
        <View key={i} style={i > 0 ? styles.rowDivider : null}>
          {c}
        </View>
      ))}
    </View>
  );
}
function Cap({children}: {children: React.ReactNode}) {
  return <Text style={styles.cap}>{children}</Text>;
}
function Row({
  icon,
  tint,
  title,
  sub,
  right,
  onPress,
  danger,
}: {
  icon?: IconName;
  tint?: string;
  title: string;
  sub?: string;
  right?: React.ReactNode;
  onPress?: () => void;
  danger?: boolean;
}) {
  return (
    <Pressable
      onPress={onPress}
      disabled={!onPress}
      style={({pressed}) => [styles.row, pressed ? styles.rowPressed : null]}
    >
      {icon ? (
        <View style={[styles.rowIcon, {backgroundColor: tint || colors.muted}]}>
          <Icon name={icon} size={15} color="#fff" />
        </View>
      ) : null}
      <View style={styles.rowBody}>
        <Text style={[styles.rowTitle, danger ? styles.rowDanger : null]} numberOfLines={1}>
          {title}
        </Text>
        {sub ? (
          <Text style={styles.rowSub} numberOfLines={1}>
            {sub}
          </Text>
        ) : null}
      </View>
      {right}
      {onPress ? <Icon name="chevronRight" size={15} color={colors.muted} /> : null}
    </Pressable>
  );
}
function Toggle({on, locked, onPress}: {on: boolean; locked?: boolean; onPress: () => void}) {
  return (
    <Pressable
      onPress={locked ? undefined : onPress}
      style={[styles.toggle, on && styles.toggleOn, locked && styles.toggleLocked]}
    >
      <View style={[styles.knob, on && styles.knobOn]} />
    </Pressable>
  );
}
function useMe() {
  const {user} = useAuth();
  const me = String(user?.username || '');
  const today = localToday();
  const tasks = useQuery({
    queryKey: ['me', 'task-stats', me],
    queryFn: () =>
      apiJson<{
        open?: number;
        in_progress?: number;
        overdue?: number;
      }>(`/api/tasks/stats?scope=received&assignee=${encodeURIComponent(me)}&include_open=1`),
    enabled: !!me,
    retry: 1,
    staleTime: 60000,
  });
  const plan = useQuery({
    queryKey: ['me', 'daily-plan', today],
    queryFn: () =>
      apiJson<{
        slots_today?: unknown[];
        overdue_tasks_count?: number;
      }>('/api/me/daily-plan'),
    retry: 1,
    staleTime: 60000,
  });
  const resources = useQuery({
    queryKey: ['me', 'resources'],
    queryFn: () => apiJson<any>('/api/resources?fields=summary'),
    retry: 1,
    staleTime: 60000,
  });
  const list: any[] = Array.isArray(resources.data)
    ? resources.data
    : resources.data?.items || resources.data?.resources || [];
  const mine = list.filter((r) => String(r?.owner || r?.owner_username || '') === me);
  return {
    me,
    user,
    openTasks: tasks.data?.open ?? tasks.data?.in_progress ?? 0,
    overdueTasks: tasks.data?.overdue ?? 0,
    hasTasks: !!tasks.data,
    planCount: (plan.data?.slots_today || []).length,
    planOverdue: Number(plan.data?.overdue_tasks_count || 0),
    hasPlan: !!plan.data,
    mineCount: mine.length,
    hasResources: !!resources.data,
  };
}
function MeColumn({onDestination}: {onDestination?: (destination: MineDestination) => void}) {
  const {t} = useI18n();
  const {titleKey} = useAuth();
  const title = t(roleTitleI18nKey(titleKey));
  const m = useMe();
  const name = m.user?.display_name || m.me;
  const dept = m.user?.department || '';
  return (
    <View style={styles.leftCol}>
      <View style={styles.identityCard}>
        <View style={styles.identityAccent} />
        <View style={styles.identityAvatar}>
          <Avatar name={name} username={m.me} size={58} />
        </View>
        <View style={styles.identityBody}>
          <Text style={styles.whoName} numberOfLines={1}>
            {name}
          </Text>
          <Text style={styles.identityHandle} numberOfLines={1}>
            @{m.me}
          </Text>
          <View style={styles.whoMeta}>
            {title ? (
              <View style={styles.rolePill}>
                <Text style={styles.roleTxt}>{title}</Text>
              </View>
            ) : null}
            <Text style={styles.whoSub} numberOfLines={1}>
              {dept}
            </Text>
          </View>
        </View>
      </View>

      <Cap>{t('me.sec.mine')}</Cap>
      <Group>
        <Row
          icon="check"
          tint={colors.blue}
          title={t('me.row.tasks')}
          sub={
            m.hasTasks
              ? m.openTasks || m.overdueTasks
                ? t('me.row.tasksSub', {open: m.openTasks, overdue: m.overdueTasks})
                : t('me.row.tasksNone')
              : ''
          }
          right={
            m.overdueTasks ? (
              <Text style={[styles.numBig, styles.numWarn]}>{m.overdueTasks}</Text>
            ) : null
          }
          onPress={onDestination ? () => onDestination('tasks') : undefined}
        />
        <Row
          icon="table"
          tint={colors.text2}
          title={t('me.row.plan')}
          sub={
            m.hasPlan
              ? m.planCount
                ? t('me.row.planSub', {n: m.planCount})
                : t('me.row.planNone')
              : ''
          }
          right={
            m.planOverdue ? (
              <Text style={[styles.numBig, styles.numWarn]}>{m.planOverdue}</Text>
            ) : null
          }
          onPress={onDestination ? () => onDestination('plan') : undefined}
        />
        <Row
          icon="folder"
          tint={colors.brand}
          title={t('me.row.library')}
          sub={
            m.hasResources
              ? m.mineCount
                ? t('me.row.librarySub', {n: m.mineCount})
                : t('me.row.libraryNone')
              : ''
          }
          onPress={onDestination ? () => onDestination('uploads') : undefined}
        />
      </Group>

      {onDestination ? (
        <Group>
          <Row
            icon="message"
            tint={colors.green}
            title={t('feedback.entry')}
            sub={t('feedback.entrySub')}
            onPress={() => onDestination('feedback')}
          />
        </Group>
      ) : null}
    </View>
  );
}
function AccountPanel({initialName, username}: {initialName: string; username: string}) {
  const qc = useQueryClient();
  const {refresh} = useAuth();
  const {t} = useI18n();
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(initialName);
  const [pwdOpen, setPwdOpen] = useState(false);
  const [pwd, setPwd] = useState('');
  const [flash, setFlash] = useState('');
  useEffect(() => setName(initialName), [initialName]);
  const rename = useMutation({
    mutationFn: () => updateDisplayName(name.trim()),
    onSuccess: async () => {
      setFlash(t('mine.nameUpdated'));
      setEditing(false);
      await refresh();
      qc.invalidateQueries({queryKey: ['colleagues']});
      qc.invalidateQueries({queryKey: ['member-names']});
    },
  });
  const repass = useMutation({
    mutationFn: () => resetMmPassword(pwd),
    onSuccess: () => {
      setPwd('');
      setPwdOpen(false);
      setFlash(t('mine.passwordUpdated'));
    },
  });
  const avatar = useMutation({
    mutationFn: (img: {mime: string; base64: string}) => uploadAvatar(img.mime, img.base64),
    onSuccess: () => {
      setFlash(t('mine.avatarUpdated'));
      qc.invalidateQueries({queryKey: ['avatar-versions']});
    },
  });
  async function changeAvatar() {
    const img = await pickImageBase64();
    if (img) avatar.mutate(img);
  }
  return (
    <>
      <View style={styles.capRow}>
        <Cap>{t('mine.accountSettings')}</Cap>
        {flash ? <Text style={styles.flash}>{flash} ✓</Text> : null}
      </View>
      <Group>
        <View style={styles.row}>
          <Avatar name={initialName} username={username} size={40} />
          <View style={styles.rowBody}>
            <Text style={styles.rowTitle}>{t('mine.avatar')}</Text>
          </View>
          <Pressable disabled={avatar.isPending} onPress={changeAvatar} hitSlop={6}>
            <Text style={styles.link}>
              {avatar.isPending ? t('mine.uploading') : t('mine.changeAvatar')}
            </Text>
          </Pressable>
        </View>
        <View style={styles.row}>
          <View style={styles.rowBody}>
            <Text style={styles.rowTitle}>{t('mine.nickname')}</Text>
          </View>
          {editing ? (
            <>
              <TextInput
                style={styles.inlineInput}
                value={name}
                onChangeText={(v) => {
                  setName(v);
                  setFlash('');
                }}
                placeholder={t('mine.namePlaceholder')}
                placeholderTextColor={colors.muted}
                autoFocus
                onSubmitEditing={() => rename.mutate()}
              />
              <Pressable
                disabled={name.trim().length < 2 || name.trim() === initialName || rename.isPending}
                onPress={() => rename.mutate()}
                hitSlop={6}
              >
                <Text
                  style={[
                    styles.link,
                    (name.trim().length < 2 || name.trim() === initialName) && styles.disabled,
                  ]}
                >
                  {t('mine.save')}
                </Text>
              </Pressable>
              <Pressable
                onPress={() => {
                  setEditing(false);
                  setName(initialName);
                }}
                hitSlop={6}
              >
                <Text style={styles.linkMuted}>{t('mine.cancel')}</Text>
              </Pressable>
            </>
          ) : (
            <>
              <Text style={styles.value}>{initialName}</Text>
              <Pressable onPress={() => setEditing(true)} hitSlop={6}>
                <Text style={styles.link}>{t('mine.edit')}</Text>
              </Pressable>
            </>
          )}
        </View>
        <View style={styles.row}>
          <View style={styles.rowBody}>
            <Text style={styles.rowTitle}>{t('mine.resetPassword')}</Text>
            {!pwdOpen ? <Text style={styles.rowSub}>{t('me.profile.resetPwdSub')}</Text> : null}
          </View>
          {pwdOpen ? (
            <>
              <TextInput
                style={styles.inlineInput}
                value={pwd}
                onChangeText={(v) => {
                  setPwd(v);
                  setFlash('');
                }}
                placeholder={t('mine.passwordPlaceholder')}
                placeholderTextColor={colors.muted}
                autoCapitalize="none"
                autoCorrect={false}
                secureTextEntry
                autoFocus
              />
              <Pressable
                disabled={pwd.length < 8 || repass.isPending}
                onPress={() => repass.mutate()}
                hitSlop={6}
              >
                <Text style={[styles.link, pwd.length < 8 && styles.disabled]}>
                  {repass.isPending ? t('mine.updating') : t('mine.update')}
                </Text>
              </Pressable>
              <Pressable
                onPress={() => {
                  setPwdOpen(false);
                  setPwd('');
                }}
                hitSlop={6}
              >
                <Text style={styles.linkMuted}>{t('mine.cancel')}</Text>
              </Pressable>
            </>
          ) : (
            <Pressable onPress={() => setPwdOpen(true)} hitSlop={6}>
              <Text style={styles.link}>{t('mine.edit')}</Text>
            </Pressable>
          )}
        </View>
      </Group>
      {repass.isError ? (
        <Text style={styles.errText}>
          {t('mine.updateFailed', {msg: (repass.error as Error)?.message || t('mine.retryHint')})}
        </Text>
      ) : null}
    </>
  );
}
function NotifPanel() {
  const {t} = useI18n();
  const prefsQ = useQuery({queryKey: ['notif-prefs'], queryFn: getNotificationPrefs, retry: 1});
  const [prefs, setPrefs] = useState<Record<string, boolean>>({});
  const [flash, setFlash] = useState('');
  useEffect(() => {
    const p = (prefsQ.data as any)?.preferences;
    if (p) setPrefs(p);
  }, [prefsQ.data]);
  const save = useMutation({
    mutationFn: (next: Record<string, boolean>) => putNotificationPrefs(next),
    onSuccess: () => setFlash(t('mine.notifPrefsSaved')),
  });
  const keys = Object.keys(prefs);
  return (
    <>
      <View style={styles.capRow}>
        <Cap>{t('mine.notifPrefs')}</Cap>
        {flash ? <Text style={styles.flash}>{flash} ✓</Text> : null}
      </View>
      <Group>
        {keys.length === 0 ? (
          <View style={styles.row}>
            <Text style={styles.rowSub}>
              {prefsQ.isLoading ? t('mine.loading') : t('mine.noConfigurable')}
            </Text>
          </View>
        ) : (
          keys.map((k) => (
            <View key={k} style={styles.row}>
              <View style={styles.rowBody}>
                <Text style={styles.rowTitle}>
                  {NOTIF_KEY[k]
                    ? t(`mine.${NOTIF_KEY[k]}`)
                    : k.replace(/_/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase())}
                </Text>
              </View>
              <Toggle
                on={!!prefs[k]}
                locked={k === 'incoming_call'}
                onPress={() => {
                  const next = {...prefs, [k]: !prefs[k]};
                  setPrefs(next);
                  save.mutate(next);
                }}
              />
            </View>
          ))
        )}
      </Group>
    </>
  );
}
function Chips<T extends string>({
  options,
  value,
  onChange,
}: {
  options: {
    key: T;
    label: string;
  }[];
  value: T;
  onChange: (k: T) => void;
}) {
  return (
    <View style={styles.chips}>
      {options.map((o) => {
        const on = o.key === value;
        return (
          <Pressable
            key={o.key}
            onPress={() => onChange(o.key)}
            style={[styles.chip, on && styles.chipOn]}
          >
            <Text style={[styles.chipTxt, on && styles.chipTxtOn]}>{o.label}</Text>
          </Pressable>
        );
      })}
    </View>
  );
}
export function LanguagePanel() {
  const {locale, setLocale, t} = useI18n();
  return (
    <Group>
      <View style={styles.row}>
        <View style={[styles.rowIcon, {backgroundColor: colors.muted}]}>
          <Icon name="globe" size={15} color="#fff" />
        </View>
        <View style={styles.rowBody}>
          <Text style={styles.rowTitle}>{t('mine.language')}</Text>
        </View>
        <Chips
          options={LOCALES.map((l) => ({key: l.key, label: l.label}))}
          value={locale}
          onChange={setLocale}
        />
      </View>
    </Group>
  );
}
function WebAlertsPanel() {
  const {t} = useI18n();
  const [sound, setSound] = useState(msgSoundEnabled());
  const [notify, setNotify] = useState(desktopNotifyEnabled());
  return (
    <>
      <Cap>{t('mine.webAlerts')}</Cap>
      <Group>
        <View style={styles.row}>
          <View style={styles.rowBody}>
            <Text style={styles.rowTitle}>{t('mine.webSound')}</Text>
          </View>
          <Toggle
            on={sound}
            onPress={() => {
              const n = !sound;
              setSound(n);
              setMsgSoundEnabled(n);
            }}
          />
        </View>
        <View style={styles.row}>
          <View style={styles.rowBody}>
            <Text style={styles.rowTitle}>{t('mine.webNotify')}</Text>
          </View>
          <Toggle
            on={notify}
            onPress={async () => {
              if (notify) {
                setDesktopNotify(false);
                setNotify(false);
              } else {
                setNotify(await enableDesktopNotify());
              }
            }}
          />
        </View>
      </Group>
    </>
  );
}
function ReleaseNotes() {
  const {t} = useI18n();
  const q = useQuery({queryKey: ['release-notes'], queryFn: () => listReleaseNotes(8), retry: 1});
  const notes = ((q.data as any)?.notes || []) as any[];
  const [openId, setOpenId] = useState<string | null>(null);
  if (!notes.length) return null;
  return (
    <>
      <Text style={styles.sectionLabel}>{t('mine.releaseNotes')}</Text>
      <View style={styles.card}>
        {notes.map((n, i) => {
          const id = String(n.id || i);
          const expanded = openId === id;
          const body = String(n.content_md || n.summary || '').trim();
          return (
            <Pressable
              key={id}
              style={[styles.relRow, i === 0 && {borderTopWidth: 0}]}
              onPress={() => setOpenId(expanded ? null : id)}
            >
              <View style={{flexDirection: 'row', alignItems: 'center'}}>
                <Text style={[styles.relTitle, {flex: 1}]}>
                  {n.title}
                  {n.version ? `  ·  ${n.version}` : ''}
                </Text>
                <Text style={styles.relChevron}>{expanded ? '▾' : '▸'}</Text>
              </View>
              {n.summary ? <Text style={styles.relSummary}>{n.summary}</Text> : null}
              {n.release_date ? (
                <Text style={styles.relDate}>{String(n.release_date).slice(0, 10)}</Text>
              ) : null}
              {expanded && body ? <Text style={styles.relBody}>{body}</Text> : null}
            </Pressable>
          );
        })}
      </View>
    </>
  );
}
let consumedFeedbackNonce = 0;
export function MineScreen({
  onDestination,
  feedbackRequest,
  feedbackFrom,
}: {
  onDestination?: (destination: MineDestination) => void;
  feedbackRequest?: {
    id?: string;
    nonce: number;
  };
  feedbackFrom?: string;
} = {}) {
  const {user, logout, demo} = useAuth();
  const {t} = useI18n();
  const fresh =
    feedbackRequest && feedbackRequest.nonce !== consumedFeedbackNonce ? feedbackRequest : null;
  const [feedback, setFeedback] = useState<{
    id?: string;
    nonce: number;
  } | null>(fresh);
  useEffect(() => {
    if (!feedbackRequest || feedbackRequest.nonce === consumedFeedbackNonce) return;
    consumedFeedbackNonce = feedbackRequest.nonce;
    setFeedback(feedbackRequest);
  }, [feedbackRequest]);
  const goDestination = (d: MineDestination) => {
    if (d === 'feedback') setFeedback({nonce: Date.now()});
    else onDestination?.(d);
  };
  const showFeedback = !demo && !!user && !!feedback;
  return (
    <ScrollView style={styles.root} contentContainerStyle={styles.content}>
      <View style={styles.header}>
        <Text style={styles.title}>{t('nav.mine')}</Text>
      </View>
      <View style={styles.cols}>
        {!demo && user ? <MeColumn onDestination={goDestination} /> : null}
        {showFeedback ? (
          <View style={styles.rightCol}>
            <FeedbackPanel
              key={feedback!.nonce}
              initialId={feedback!.id}
              page={feedbackFrom || 'mine'}
              onBack={() => setFeedback(null)}
            />
          </View>
        ) : (
          <View style={styles.rightCol}>
            {!demo && user ? (
              <AccountPanel
                initialName={user.display_name || user.username}
                username={user.username}
              />
            ) : null}
            {!demo && user ? <NotifPanel /> : null}
            <WebAlertsPanel />
            <Cap>{t('me.sec.prefs')}</Cap>
            <LanguagePanel />

            {!demo && user?.task_role === 'ceo' ? <MessagePushSettings /> : null}
            {!demo ? <ReleaseNotes /> : null}
            <View style={styles.bottomRow}>
              <Pressable style={styles.logoutBtn} onPress={logout}>
                <Text style={styles.logoutText}>{t('mine.logout')}</Text>
              </Pressable>
            </View>
          </View>
        )}
      </View>
    </ScrollView>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, backgroundColor: colors.bg},
  header: {flexDirection: 'row', alignItems: 'center', gap: 8},
  title: {fontSize: 17, fontWeight: typography.weight.bold, color: colors.text},
  sectionLabel: {
    fontSize: 12,
    color: colors.muted,
    fontWeight: typography.weight.bold,
    marginTop: 4,
  },
  bottomRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    marginTop: 2,
  },
  logoutBtn: {
    flex: 1,
    paddingVertical: 12,
    alignItems: 'center',
    borderRadius: radii.control,
    borderWidth: 1,
    borderColor: colors.border,
  },
  logoutText: {fontSize: 13, color: colors.text2, fontWeight: typography.weight.medium},
  disabled: {opacity: 0.5},
  flash: {fontSize: 12, color: colors.green, fontWeight: typography.weight.medium},
  errText: {fontSize: 12, color: colors.red, marginTop: 8},
  toggle: {
    width: 40,
    height: 23,
    borderRadius: 12,
    backgroundColor: colors.surface2,
    padding: 2,
    justifyContent: 'center',
  },
  toggleOn: {backgroundColor: colors.green},
  toggleLocked: {opacity: 0.6},
  knob: {width: 19, height: 19, borderRadius: 10, backgroundColor: '#fff'},
  knobOn: {alignSelf: 'flex-end'},
  relRow: {
    paddingVertical: 10,
    gap: 3,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: '#efeff1',
  },
  relTitle: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.medium},
  relSummary: {fontSize: 12.5, color: colors.text2, lineHeight: 18},
  relDate: {fontSize: 11, color: colors.muted},
  relChevron: {fontSize: 12, color: colors.muted, marginLeft: 8},
  relBody: {
    fontSize: 12.5,
    color: colors.text,
    lineHeight: 19,
    marginTop: 6,
    paddingTop: 6,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  content: {padding: 20, gap: 14},
  cols: {flexDirection: 'row', gap: 20, alignItems: 'flex-start'},
  leftCol: {width: 360, gap: 12},
  rightCol: {flex: 1, minWidth: 0, gap: 12},
  whoName: {fontSize: 20, lineHeight: 24, fontWeight: typography.weight.bold, color: colors.text},
  whoMeta: {flexDirection: 'row', alignItems: 'center', gap: 6, marginTop: 4},
  rolePill: {
    backgroundColor: colors.brandSoft,
    borderRadius: radii.pill,
    paddingHorizontal: 7,
    paddingVertical: 1,
  },
  roleTxt: {
    fontSize: typography.caption.fontSize,
    lineHeight: typography.caption.lineHeight,
    color: colors.brand,
    fontWeight: typography.weight.bold,
  },
  whoSub: {
    flex: 1,
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
  },
  cap: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
    paddingHorizontal: 14,
    marginBottom: -4,
  },
  capRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingRight: 14,
  },
  group: {
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    overflow: 'hidden',
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  rowDivider: {borderTopWidth: StyleSheet.hairlineWidth, borderTopColor: colors.border},
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 14,
    paddingVertical: 10,
    minHeight: 50,
  },
  rowPressed: {backgroundColor: colors.surface2},
  rowIcon: {width: 28, height: 28, borderRadius: 7, alignItems: 'center', justifyContent: 'center'},
  rowBody: {flex: 1, minWidth: 0},
  rowTitle: {
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    fontWeight: typography.weight.medium,
    color: colors.text,
  },
  rowDanger: {color: colors.red},
  rowSub: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.muted,
    marginTop: 1,
  },
  value: {
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: colors.text2,
  },
  link: {
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: colors.brand,
    fontWeight: typography.weight.medium,
  },
  linkMuted: {
    fontSize: typography.body.fontSize,
    lineHeight: typography.body.lineHeight,
    color: colors.muted,
  },
  inlineInput: {
    flex: 1,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 10,
    paddingVertical: 6,
    fontSize: typography.body.fontSize,
    color: colors.text,
    backgroundColor: colors.surface2,
  },
  numBig: {
    fontSize: typography.title.fontSize,
    lineHeight: typography.title.lineHeight,
    fontWeight: typography.weight.bold,
    color: colors.text,
  },
  numWarn: {color: colors.orange},
  chips: {flexDirection: 'row', gap: 6, flexWrap: 'wrap', justifyContent: 'flex-end'},
  chip: {
    paddingHorizontal: 11,
    paddingVertical: 5,
    borderRadius: radii.pill,
    backgroundColor: colors.surface2,
  },
  chipOn: {backgroundColor: colors.text},
  chipTxt: {
    fontSize: typography.small.fontSize,
    lineHeight: typography.small.lineHeight,
    color: colors.text2,
  },
  chipTxtOn: {color: '#fff', fontWeight: typography.weight.medium},
  identityCard: {
    minHeight: 108,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 15,
    overflow: 'hidden',
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    paddingHorizontal: 18,
    paddingVertical: 17,
  },
  identityAccent: {
    position: 'absolute',
    top: 0,
    bottom: 0,
    left: 0,
    width: 4,
    backgroundColor: colors.brand,
  },
  identityAvatar: {
    borderRadius: 30,
    borderWidth: 2,
    borderColor: colors.surface2,
    backgroundColor: colors.surface,
  },
  identityBody: {flex: 1, minWidth: 0},
  identityHandle: {
    fontSize: typography.caption.fontSize,
    lineHeight: typography.caption.lineHeight,
    color: colors.muted,
    marginTop: 1,
  },
  card: {
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    padding: 14,
    gap: 12,
  },
});
