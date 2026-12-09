import {planItemFromTask} from '../data/planItemFromTask';
import React, {useEffect, useMemo, useRef, useState} from 'react';
import {
  Animated,
  Easing,
  Modal,
  Pressable,
  StyleSheet,
  Text,
  useWindowDimensions,
  View,
} from 'react-native';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {
  getTaskById,
  listColleagues,
  listAnnouncements,
  type AnnouncementItem,
} from '../shared/api/endpoints';
import {colors, radii, typography} from '../theme/tokens';
import {useAuth} from '../features/auth/AuthProvider';
import {roleTitleI18nKey} from '../shared/api/auth';
import {buildScope, Task, ViewerRole} from '../data/model';
import {EMPLOYEES} from '../data/seed';
import {adaptTask, useLiveTasks} from '../data/live';
import {useNotificationSummary, useNotifications} from '../data/more';
import {useMemberName} from '../data/names';
import {
  callTerminalInvalidationKeys,
  isIncomingCallTerminalEvent,
  removeIncomingCall,
  type IncomingCallsData,
} from '../features/calls/incomingCallState';
import {installAudioUnlockOnFirstGesture} from '../shared/callAudio';
import {
  decideCallJoin,
  endCall,
  getCallStatus,
  getCallToken,
  openDmWith,
  postCallPresence,
  startCallRecording,
  stopCallRecording,
  subscribeCallControlEvents,
} from '../shared/api/endpoints';
import {useI18n} from '../i18n';
import {Sidebar} from './Sidebar';
import {TopBar} from './TopBar';
import {MiddleColumn} from './MiddleColumn';
import {StaffTaskOverview} from '../features/overview/StaffTaskOverview';
import {NewPlanModal} from '../features/plan/NewPlanModal';
import {WorkSelection, selectionFromDeepLink} from '../data/workbenchDirectory';
import {MyPlanView} from '../features/plan/MyPlanView';
import {PlanItemDetailModal} from '../features/plan/PlanItemDetailModal';
import {mondayOf, PlanItem, useWeekPlan, weekOfDate} from '../data/plan';
import {
  clearPlanPicked,
  FOLLOW_CURRENT_WEEK,
  navigatePlanWeek,
  resolvePlanWeek,
  setPlanPicked,
  type PlanWeekNav,
} from '../data/planWeekNav';
import {PublishTaskModal, TaskCreateContext} from '../features/tasks/PublishTaskModal';
import {TaskPoolPrefill, TaskPoolScreen} from '../features/tasks/TaskPoolScreen';
import {TaskDetailModal} from '../features/tasks/TaskDetailModal';
import {CallRealtimeContext, CallView, CallViewHandle} from '../features/calls/CallView';
import {
  busySkippedNames,
  CALL_NOTICE_VISIBLE_MS,
  CALL_PRESENCE_HEARTBEAT_MS,
  callPresenceState,
  canAcceptRoutedCall,
  classifyCallStartFailure,
  readBusyNotice,
  type CallPresenceState,
  type CallStartFailure,
} from '../features/calls/callStartFailure';
import {IncomingCall, IncomingCallWatcher} from '../features/calls/IncomingCallWatcher';
import {RECONNECT_FAIL_MS, type CallUiEvent} from '../features/calls/callUiState';
import {callStartOutcome, serverEndReason} from '../features/calls/callUiWeb';
import {
  CALL_TOKEN_RETRY_DELAYS_MS,
  classifyCallTokenFailure,
  type CallTokenFailure,
} from '../features/calls/callTokenFailure';
import {
  MessageAlertPayload,
  useMessageAlerts,
  useFeedUnreadChime,
  notifyPromptVisible,
  dismissNotifyPrompt,
  enableDesktopNotify,
} from '../shared/messageAlerts';
import {applyWebUnread} from '../shared/webAttention';
import {MineScreen} from '../features/settings/MineScreen';
import {feedbackIdFromUrl} from '../features/settings/feedbackModel';
import {mineRoute, type MineDestination} from '../features/settings/mineNavigation';
import {ChatScreen} from '../features/chat/ChatScreen';
import {ChatCallRecord, patchChatChannelPreview, useChat} from '../data/chat';
import {NotificationsScreen} from '../features/notifications/NotificationsScreen';
import {AnnouncementsScreen} from '../features/announcements/AnnouncementsScreen';
import {MarkdownPreview} from '../components/MarkdownPreview.web';
import {LibraryScreen} from '../features/library/LibraryScreen';
import {OPEN_RESOURCE_EVENT} from '../shared/resourceLinks';
import {Icon} from '../components/Icon';
import {useCurrentJstDay} from '../data/useCurrentJstDay';
import {usePresenceHeartbeat} from '../shared/presence';
import {useAppRealtime} from '../data/appRealtime';
type MessageBanner = MessageAlertPayload & {
  id: string;
  kind?: 'message' | 'call';
};
type CallRedialTarget =
  | {
      kind: 'channel';
      channelId: string;
      peers?: string[];
    }
  | {
      kind: 'dm';
      username: string;
    };
export function DesktopShell() {
  const {role, titleKey, user, demo} = useAuth();
  const {t} = useI18n();
  const {width: windowWidth} = useWindowDimensions();
  const compactWorkbench = windowWidth < 1000;
  const [compactPane, setCompactPane] = useState<'list' | 'detail'>('detail');
  const viewer: ViewerRole = role;
  const title = t(roleTitleI18nKey(titleKey));
  const me = user?.username || '';
  usePresenceHeartbeat(!demo && !!me, me);
  useAppRealtime(!demo && !!me, me);
  const isManager = viewer === 'boss' || viewer === 'manager';
  const qc = useQueryClient();
  const currentToday = useCurrentJstDay();
  const [nav, setNav] = useState('workdesk');
  const [libraryQuick, setLibraryQuick] = useState<'all' | 'mine'>('all');
  const [messageBanner, setMessageBanner] = useState<MessageBanner | null>(null);
  const messageBannerTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const shellChat = useChat(!demo, me);
  const chatBadge = shellChat.totalUnread;
  function showTransientBanner(alert: Omit<MessageBanner, 'id'>) {
    const id = `${Date.now()}-${Math.random()}`;
    setMessageBanner({id, ...alert});
    if (messageBannerTimer.current) clearTimeout(messageBannerTimer.current);
    messageBannerTimer.current = setTimeout(() => setMessageBanner(null), 5000);
  }
  useMessageAlerts(!demo, nav, t, (alert) => {
    patchChatChannelPreview(qc, {
      channelId: alert.channel,
      preview: alert.text,
      lastPostAt: alert.at,
      senderUsername: alert.senderUsername,
      currentUsername: me,
    });
    showTransientBanner({...alert, kind: 'message'});
  });
  useEffect(
    () => () => {
      if (messageBannerTimer.current) clearTimeout(messageBannerTimer.current);
    },
    [],
  );
  const [selectedTask, setSelectedTask] = useState<Task | undefined>();
  const [showPublish, setShowPublish] = useState(false);
  const [taskCreateContext, setTaskCreateContext] = useState<TaskCreateContext>({mode: 'normal'});
  const [pendingPoolTaskId, setPendingPoolTaskId] = useState('');
  const [pendingAnnouncementId, setPendingAnnouncementId] = useState('');
  const [feedbackRequest, setFeedbackRequest] = useState<
    | {
        id?: string;
        nonce: number;
      }
    | undefined
  >();
  const feedbackFromRef = useRef('');
  useEffect(() => {
    if (nav !== 'mine') feedbackFromRef.current = nav;
  }, [nav]);
  const [announcementPopupSnoozed, setAnnouncementPopupSnoozed] = useState(false);
  const [taskDetailIntent, setTaskDetailIntent] = useState<'complete' | undefined>();
  const [taskPoolPrefill, setTaskPoolPrefill] = useState<TaskPoolPrefill>();
  const [showPlan, setShowPlan] = useState(false);
  const [editPlanItem, setEditPlanItem] = useState<PlanItem | null>(null);
  const [planPresetWork, setPlanPresetWork] = useState<WorkSelection>(null);
  const onPlanWork = (sel: WorkSelection) => {
    setEditPlanItem(null);
    setPlanPickedHours('');
    setPlanEditTarget('');
    setPlanPresetWork(sel);
    setShowPlan(true);
  };
  const [planNav, setPlanNav] = useState<PlanWeekNav>(FOLLOW_CURRENT_WEEK);
  const [planPickedHours, setPlanPickedHours] = useState('');
  const [planEditTarget, setPlanEditTarget] = useState('');
  const onInsertPlanDay = (date: string, remain: number) => {
    setEditPlanItem(null);
    setPlanPickedHours(String(remain));
    setPlanNav((nav) => setPlanPicked(nav, date));
    setPlanEditTarget('');
    setShowPlan(true);
  };
  const onEditPlanTask = (tk: Task) => {
    setSelectedTask(undefined);
    setEditPlanItem(planItemFromTask(tk));
    setPlanEditTarget((tk.assignees || [])[0] || me);
    setPlanPickedHours('');
    setPlanNav(clearPlanPicked);
    setShowPlan(true);
  };
  const planEnabled = !demo;
  const {monday: planMonday, pickedDate: planPickedDate} = resolvePlanWeek(planNav, currentToday);
  const goPlanWeek = (monday: string, picked = '') =>
    setPlanNav(navigatePlanWeek(currentToday, monday, picked));
  const [staffTab, setStaffTab] = useState<'plan' | 'stats'>('plan');
  const [planItemDetail, setPlanItemDetail] = useState<{
    item: PlanItem;
    mode: 'owner' | 'manager';
  } | null>(null);
  const weekOf = weekOfDate(planMonday);
  const [inCall, setInCall] = useState(false);
  const [chatTarget, setChatTarget] = useState<string | undefined>();
  const [chatChannelTarget, setChatChannelTarget] = useState<string | undefined>();
  const previousTodayRef = useRef(currentToday);
  useEffect(() => {
    const previousToday = previousTodayRef.current;
    if (previousToday === currentToday) return;
    previousTodayRef.current = currentToday;
    void qc.invalidateQueries({queryKey: ['plan-week']});
    void qc.invalidateQueries({queryKey: ['tasks']});
  }, [currentToday, qc]);
  const callRef = useRef<CallViewHandle>(null);
  const callStartingRef = useRef(false);
  const callReconnectingRef = useRef(false);
  const [pendingJoinRequests, setPendingJoinRequests] = useState<
    {
      username: string;
      displayName: string;
      callSessionId: string;
    }[]
  >([]);
  const pendingCallConnect = useRef<{
    url: string;
    token: string;
    realtime?: CallRealtimeContext;
  } | null>(null);
  const callCtx = useRef<{
    room: string;
    channelId: string;
    callSessionId: string;
    rootPostId: string;
    participants: string[];
    recording: boolean;
    realtimeTranscription: boolean;
    started: boolean;
    recordingStarting: boolean;
    recordingAttempts: number;
    redial?: CallRedialTarget;
  } | null>(null);
  type CallFailureOutcome = Extract<
    CallUiEvent,
    | {
        type: 'end';
      }
    | {
        type: 'fail';
      }
  >;
  const [callFailure, setCallFailure] = useState<{
    id: number;
    outcome: CallFailureOutcome;
    message: string;
    redial?: CallRedialTarget;
  } | null>(null);
  const [callNotice, setCallNotice] = useState('');
  const callFailureSeqRef = useRef(0);
  const callNoticeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  function dismissCallFailure() {
    setCallFailure(null);
  }
  function showCallFailure(
    message: string,
    redial?: CallRedialTarget,
    outcome: CallFailureOutcome = {type: 'fail', reason: 'unknown'},
  ) {
    callFailureSeqRef.current += 1;
    setCallFailure({id: callFailureSeqRef.current, outcome, message, redial});
  }
  function showCallNotice(text: string) {
    if (callNoticeTimerRef.current) clearTimeout(callNoticeTimerRef.current);
    setCallNotice(text);
    callNoticeTimerRef.current = setTimeout(() => {
      callNoticeTimerRef.current = null;
      setCallNotice('');
    }, CALL_NOTICE_VISIBLE_MS);
  }
  function reportCallStartFailure(
    failure: CallStartFailure,
    redial: CallRedialTarget,
    channelId = '',
  ) {
    if (failure.kind === 'busy' && failure.busy) {
      showCallFailure(t(failure.busy.messageKey), redial, callStartOutcome(failure));
      return;
    }
    if (failure.callSessionId && !demo) {
      endCallReliably({
        room: failure.room,
        channel_id: channelId,
        call_session_id: failure.callSessionId,
        reason: 'start-failed',
      }).catch(() => {});
    }
    showCallFailure(
      failure.kind === 'network'
        ? t('call.networkError')
        : t('call.startFailed', {message: failure.message || t('call.networkRetry')}),
      redial,
      callStartOutcome(failure),
    );
  }
  function redialCall(target: CallRedialTarget) {
    dismissCallFailure();
    const dial =
      target.kind === 'dm'
        ? startCall({username: target.username})
        : startCallInChannel(target.channelId, target.peers);
    dial.catch(() => {});
  }
  useEffect(() => {
    if (inCall) {
      dismissCallFailure();
      return;
    }
    if (callNoticeTimerRef.current) clearTimeout(callNoticeTimerRef.current);
    callNoticeTimerRef.current = null;
    setCallNotice('');
  }, [inCall]);
  useEffect(
    () => () => {
      if (callNoticeTimerRef.current) clearTimeout(callNoticeTimerRef.current);
    },
    [],
  );
  const presenceSentRef = useRef<CallPresenceState>('idle');
  useEffect(() => {
    if (demo) return undefined;
    const tick = () => {
      const state = callPresenceState(inCall, false);
      if (state === 'idle' && presenceSentRef.current === 'idle') return;
      presenceSentRef.current = state;
      postCallPresence(state).catch(() => {});
    };
    tick();
    const timer = setInterval(tick, CALL_PRESENCE_HEARTBEAT_MS);
    return () => clearInterval(timer);
  }, [demo, inCall]);
  useEffect(() => {
    if (typeof window === 'undefined') return undefined;
    const leave = () => {
      if (presenceSentRef.current === 'idle') return;
      presenceSentRef.current = 'idle';
      postCallPresence('idle').catch(() => {});
    };
    window.addEventListener('pagehide', leave);
    return () => {
      window.removeEventListener('pagehide', leave);
      leave();
    };
  }, []);
  function showCallAndConnect(url: string, token: string, realtime?: CallRealtimeContext) {
    pendingCallConnect.current = {url, token, realtime};
    setInCall(true);
  }
  useEffect(() => {
    if (!inCall || !pendingCallConnect.current) return;
    const timer = setTimeout(() => {
      const pending = pendingCallConnect.current;
      if (!pending || !callRef.current) return;
      pendingCallConnect.current = null;
      callRef.current.connect(pending.url, pending.token, pending.realtime);
    }, 0);
    return () => clearTimeout(timer);
  }, [inCall]);
  function recordingStartAccepted(result: Awaited<ReturnType<typeof startCallRecording>>) {
    const recording =
      result?.recording && typeof result.recording === 'object' ? result.recording : {};
    const status = String(recording.status || result?.state || result?.status || '')
      .trim()
      .toLowerCase();
    const egressId = String(
      recording.recordingEgressId || recording.recording_egress_id || '',
    ).trim();
    return Boolean(egressId) || status === 'recording';
  }
  function recordingStartWaitingForParticipants(
    result: Awaited<ReturnType<typeof startCallRecording>>,
  ) {
    const recording =
      result?.recording && typeof result.recording === 'object' ? result.recording : {};
    const status = String(recording.status || result?.state || result?.status || '')
      .trim()
      .toLowerCase();
    return status === 'waiting_for_participants' || !recordingStartAccepted(result);
  }
  function beginCallRecording(reason = 'remote-participant') {
    const c = callCtx.current;
    if (!c || !c.recording || c.started || c.recordingStarting) return;
    if (!c.room || !c.channelId || c.recordingAttempts >= 8) return;
    c.recordingStarting = true;
    c.recordingAttempts += 1;
    startCallRecording({
      room: c.room,
      channel_id: c.channelId,
      root_post_id: c.rootPostId,
      call_session_id: c.callSessionId,
      participant_usernames: c.participants,
    })
      .then((result) => {
        if (callCtx.current !== c) return;
        c.recordingStarting = false;
        if (recordingStartAccepted(result)) {
          c.started = true;
          return;
        }
        if (recordingStartWaitingForParticipants(result) && c.recordingAttempts < 8) {
          setTimeout(
            () => {
              if (callCtx.current === c && !c.started)
                beginCallRecording('retry-waiting-for-participants');
            },
            reason === 'retry-waiting-for-participants' ? 1000 : 600,
          );
        }
      })
      .catch(() => {
        if (callCtx.current !== c) return;
        c.recordingStarting = false;
        if (c.recordingAttempts < 3) {
          setTimeout(() => {
            if (callCtx.current === c && !c.started) beginCallRecording('retry-error');
          }, 1000);
        }
      });
  }
  async function endCallReliably(body: Record<string, unknown>) {
    for (const delay of [0, 400, 1200, 3000, 7000, 15000]) {
      if (delay) await new Promise((resolve) => setTimeout(resolve, delay));
      try {
        await endCall(body);
        return;
      } catch {}
    }
  }
  function finishCall(
    options: {
      notifyServer?: boolean;
      stopRecording?: boolean;
      reason?: string;
    } = {},
  ) {
    const notifyServer = options.notifyServer !== false;
    const stopRecording = options.stopRecording !== false;
    const c = callCtx.current;
    callCtx.current = null;
    setPendingJoinRequests([]);
    pendingCallConnect.current = null;
    setInCall(false);
    if (!c || demo) return;
    if (notifyServer && c.callSessionId) {
      endCallReliably({
        room: c.room,
        channel_id: c.channelId,
        call_session_id: c.callSessionId,
        reason: options.reason || 'hangup',
      }).catch(() => {});
    }
    if (stopRecording && c.recording && c.started && c.room)
      stopCallRecording(c.room).catch(() => {});
  }
  useEffect(() => installAudioUnlockOnFirstGesture(), []);
  useEffect(() => {
    if (demo) return;
    return subscribeCallControlEvents((event) => {
      if (event.kind === 'call-join-requested') {
        const c = callCtx.current;
        if (c && event.call_session_id === c.callSessionId && event.actor) {
          setPendingJoinRequests((current) =>
            current.some((item) => item.username === event.actor)
              ? current
              : [
                  ...current,
                  {
                    username: event.actor!,
                    displayName: event.actor_display || event.actor!,
                    callSessionId: event.call_session_id || '',
                  },
                ],
          );
        }
        return;
      }
      if (
        event.kind === 'call-join-approved' &&
        event.call_session_id &&
        event.channel_id &&
        event.room
      ) {
        joinCallSession(event.channel_id, event.room, event.call_session_id).catch(() => {});
        return;
      }
      if (event.kind === 'call-join-declined') return;
      if (
        event.kind === 'ready' ||
        event.kind === 'incoming-call' ||
        event.kind === 'call-answered' ||
        event.kind === 'call-cancel' ||
        event.kind === 'call-ended' ||
        event.kind === 'call-declined' ||
        event.kind === 'call-missed'
      ) {
        if (isIncomingCallTerminalEvent(event.kind) && (event.call_session_id || event.room)) {
          qc.setQueryData<IncomingCallsData>(['incoming-calls'], (data) =>
            removeIncomingCall(data, event.call_session_id || undefined, event.room || undefined),
          );
        }
        qc.invalidateQueries({queryKey: ['incoming-calls']});
        qc.invalidateQueries({queryKey: ['calls-all']});
        for (const queryKey of callTerminalInvalidationKeys(event))
          qc.invalidateQueries({queryKey});
      }
      if (event.kind !== 'call-ended' && event.kind !== 'call-declined') return;
      const c = callCtx.current;
      if (!c) return;
      const sameSession =
        !!event.call_session_id && !!c.callSessionId && event.call_session_id === c.callSessionId;
      const sameRoom = !event.call_session_id && !!event.room && event.room === c.room;
      if (!sameSession && !sameRoom) return;
      const closeLocalCall = () => {
        if (callCtx.current?.callSessionId !== c.callSessionId) return;
        finishCall({notifyServer: false, reason: event.reason || event.kind});
        callRef.current?.hangup(serverEndReason({kind: event.kind, reason: event.reason}, true));
      };
      if (event.kind === 'call-ended') {
        closeLocalCall();
      } else {
        getCallStatus(c.callSessionId)
          .then((latest) => {
            if (latest?.terminal) closeLocalCall();
          })
          .catch(() => {});
      }
    });
  }, [demo, qc]);
  useEffect(() => {
    if (demo || !inCall) return;
    let stopped = false;
    let polling = false;
    const reconcile = async () => {
      if (stopped || polling) return;
      const c = callCtx.current;
      if (!c?.callSessionId) return;
      polling = true;
      try {
        const status = await getCallStatus(c.callSessionId);
        if (!stopped && status.terminal && callCtx.current?.callSessionId === c.callSessionId) {
          finishCall({
            notifyServer: false,
            reason: `reconciled-${status.status || 'ended'}`,
          });
          callRef.current?.hangup(serverEndReason({status: status.status}, true));
        }
      } catch {
      } finally {
        polling = false;
      }
    };
    reconcile().catch(() => {});
    const timer = setInterval(() => reconcile().catch(() => {}), 3000);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, [demo, inCall]);
  const taskParticipants =
    !demo && user?.viewer_scope_mode !== 'all' && viewer !== 'boss'
      ? [
          ...new Set(
            [
              me,
              ...(user?.team_usernames || user?.scope_usernames || []),
              ...(user?.managed_usernames || []),
              ...(user?.department_tree_scope_usernames || []),
            ]
              .map((v) => (v || '').toLowerCase())
              .filter(Boolean),
          ),
        ]
      : undefined;
  const tasksLive = useLiveTasks(!demo, taskParticipants);
  useEffect(() => {
    if (!pendingPoolTaskId) return;
    const task = tasksLive.data.find(
      (candidate) =>
        candidate.id === pendingPoolTaskId &&
        (candidate.assignees || []).some((owner) => owner.toLowerCase() === me.toLowerCase()),
    );
    if (!task) return;
    setSelectedTask(task);
    setPendingPoolTaskId('');
  }, [pendingPoolTaskId, tasksLive.data, me]);
  const notif = useNotifications(!demo);
  const notifSummary = useNotificationSummary(!demo);
  useFeedUnreadChime(notif.unreadCount, !demo, t);
  const planWeek = useWeekPlan(weekOf, planEnabled);
  const live = tasksLive.live;
  const liveNote = tasksLive.note;
  const scopeSet: Set<string> | null = demo
    ? buildScope(me, viewer, EMPLOYEES).usernames
    : !taskParticipants
      ? null
      : new Set<string>(taskParticipants);
  const inScope = (u?: string) => !!u && (scopeSet === null || scopeSet.has(u.toLowerCase()));
  const tasks =
    scopeSet === null
      ? tasksLive.data
      : tasksLive.data.filter(
          (t) => inScope(t.created_by) || (t.assignees || []).some((a) => inScope(a)),
        );
  const announcementUnread = useMemo(() => {
    const map: Record<string, string> = {};
    for (const n of notif.items as any[]) {
      if (String(n?.ref_type || '') !== 'announcement') continue;
      if (n?.read_at) continue;
      const rid = String(n?.ref_id || '');
      if (rid) map[rid] = String(n?.id || '');
    }
    return map;
  }, [notif.items]);
  const announcementBadge = Object.keys(announcementUnread).length;
  const announcementListQuery = useQuery({
    queryKey: ['announcements'],
    queryFn: () => listAnnouncements(),
    enabled: !demo,
    refetchInterval: 60000,
    refetchOnWindowFocus: true,
    retry: 1,
  });
  const popupAnnouncement = useMemo(() => {
    if (demo || announcementPopupSnoozed || announcementBadge === 0) return null;
    if (nav === 'announcements') return null;
    const items = ((announcementListQuery.data as any)?.items || []) as AnnouncementItem[];
    const unread = items.filter((item) => announcementUnread[String(item.id)]);
    if (!unread.length) return null;
    const sorted = [...unread].sort((a, b) => {
      if (Boolean(a.pinned) !== Boolean(b.pinned)) return a.pinned ? -1 : 1;
      return String(b.publish_at || '').localeCompare(String(a.publish_at || ''));
    });
    return sorted[0];
  }, [
    demo,
    announcementPopupSnoozed,
    nav,
    announcementBadge,
    announcementListQuery.data,
    announcementUnread,
  ]);
  function acknowledgeAnnouncement() {
    const id = popupAnnouncement ? String(popupAnnouncement.id) : '';
    const notifId = id ? announcementUnread[id] : '';
    if (notifId) notif.markRead([notifId]);
  }
  function snoozeAnnouncementPopup() {
    setAnnouncementPopupSnoozed(true);
  }
  function openAnnouncementsFromPopup() {
    const id = popupAnnouncement ? String(popupAnnouncement.id) : '';
    acknowledgeAnnouncement();
    if (id) setPendingAnnouncementId(id);
    setNav('announcements');
  }
  const notificationBadge = notif.live
    ? Number(notifSummary.data.todo?.total || 0) + notif.unreadCount
    : tasks.filter(
        (t) =>
          t.pending_request?.status === 'pending' &&
          (t.created_by || '').toLowerCase() === me.toLowerCase(),
      ).length;
  useEffect(() => {
    if (typeof window === 'undefined' || demo) return;
    const total = chatBadge + notificationBadge;
    const shell = (window as any).jclawDesktopCallState;
    try {
      shell?.setBadge?.(total);
    } catch {}
    if (!shell?.isDesktopShell?.()) applyWebUnread(total);
  }, [chatBadge, demo, notificationBadge]);
  const deepLinkDone = useRef(false);
  useEffect(() => {
    if (deepLinkDone.current || typeof window === 'undefined' || !me) return;
    const id = new URLSearchParams(window.location.search).get('open_task_id');
    if (!id) return;
    deepLinkDone.current = true;
    openTaskById(id);
    const url = new URL(window.location.href);
    url.searchParams.delete('open_task_id');
    window.history.replaceState({}, '', url.pathname + url.search + url.hash);
  }, [me]);
  const workLinkDone = useRef(false);
  useEffect(() => {
    if (workLinkDone.current || typeof window === 'undefined' || !me) return;
    const params = new URLSearchParams(window.location.search);
    if (!params.get('open_work_goal') && !params.get('open_work_task')) return;
    workLinkDone.current = true;
    const sel = selectionFromDeepLink(params);
    if (sel) openWorkPlan(sel);
    const url = new URL(window.location.href);
    url.searchParams.delete('open_work_goal');
    url.searchParams.delete('open_work_task');
    window.history.replaceState({}, '', url.pathname + url.search + url.hash);
  }, [me]);
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const id = new URLSearchParams(window.location.search).get('open_announcement_id');
    if (!id) return;
    setPendingAnnouncementId(id);
    setNav('announcements');
    const url = new URL(window.location.href);
    url.searchParams.delete('open_announcement_id');
    window.history.replaceState({}, '', url.pathname + url.search + url.hash);
  }, []);
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const id = feedbackIdFromUrl(window.location.pathname + window.location.search);
    if (!id) return;
    setFeedbackRequest({id, nonce: Date.now()});
    setNav('mine');
    const url = new URL(window.location.href);
    url.searchParams.delete('open_feedback');
    window.history.replaceState(
      {},
      '',
      url.pathname.replace(/\/?feedback\/[^/]+\/?$/, '/') + url.search + url.hash,
    );
  }, []);
  useEffect(() => {
    if (typeof window === 'undefined') return;
    if (new URLSearchParams(window.location.search).get('open_resource')) setNav('library');
  }, []);
  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onOpen = () => setNav('library');
    window.addEventListener(OPEN_RESOURCE_EVENT, onOpen);
    return () => window.removeEventListener(OPEN_RESOURCE_EVENT, onOpen);
  }, []);
  useEffect(() => {
    if (typeof window === 'undefined' || demo) return undefined;
    (window as any).__jclawDesktopHandleRoute = (payload: any) => {
      try {
        const kind = String(payload?.kind || '');
        if (kind === 'chat-open') {
          const channel = String(payload?.channel_id || '');
          if (channel) setChatChannelTarget(channel);
          setNav('chat');
          return true;
        }
        if (kind === 'incoming-call-accepted') {
          const call = payload?.call || {};
          const room = String(call.room || '');
          if (!room) return false;
          if (
            !canAcceptRoutedCall({
              inCall,
              hasCallContext: !!callCtx.current,
              starting: callStartingRef.current,
            })
          )
            return true;
          acceptIncoming({
            room,
            channel_id: String(call.channel_id || ''),
            call_session_id: call.call_session_id ? String(call.call_session_id) : undefined,
            from: String(call.caller_display || call.caller || '') || undefined,
          });
          return true;
        }
      } catch {}
      return false;
    };
    return () => {
      delete (window as any).__jclawDesktopHandleRoute;
    };
  });
  const consumedBootLink = useRef(false);
  useEffect(() => {
    if (typeof window === 'undefined' || demo || consumedBootLink.current) return;
    consumedBootLink.current = true;
    const q = new URLSearchParams(window.location.search);
    const stripParams = (...keys: string[]) => {
      const url = new URL(window.location.href);
      keys.forEach((k) => url.searchParams.delete(k));
      window.history.replaceState({}, '', url.pathname + url.search + url.hash);
    };
    const callRoom = String(q.get('call') || '');
    if (callRoom) {
      acceptIncoming({
        room: callRoom,
        channel_id: String(q.get('channel') || ''),
        call_session_id: q.get('call_session_id') || undefined,
        from: q.get('caller_display') || q.get('caller') || undefined,
      });
      stripParams('call', 'channel', 'call_session_id', 'caller', 'caller_display', 'answered');
      return;
    }
    if (q.get('tab') === 'chat') {
      const channel = String(q.get('channel') || '');
      if (channel) setChatChannelTarget(channel);
      setNav('chat');
      stripParams('tab', 'channel', 'post');
    }
    if (q.get('tab') === 'mine') {
      setNav('mine');
      stripParams('tab');
    }
  }, []);
  useEffect(() => {
    if (!selectedTask?.id) return;
    const fresh = tasksLive.data.find((t) => t.id === selectedTask.id);
    if (!fresh) return;
    if (fresh !== selectedTask) setSelectedTask(fresh);
  }, [selectedTask, tasksLive.data]);
  const openTaskById = (id: string) => {
    const tk = tasks.find((t) => t.id === id);
    if (tk) {
      setSelectedTask(tk);
      return;
    }
    getTaskById(id)
      .then((res) => {
        const one = adaptTask(res?.task);
        if (one.id) setSelectedTask(one);
      })
      .catch(() => {});
  };
  const openTaskSettle = (id: string) => {
    setTaskDetailIntent('complete');
    openTaskById(id);
  };
  const openMyPlanItem = (it: PlanItem) => {
    if (it.plan_status === 'approved') {
      openTaskById(it.id);
      return;
    }
    setEditPlanItem(it);
    setPlanEditTarget('');
    setShowPlan(true);
  };
  const memberName = useMemberName();
  const nameOf = (u: string) => memberName(u) || u;
  const colleaguesQ = useQuery({
    queryKey: ['colleagues'],
    queryFn: listColleagues,
    enabled: !demo,
    retry: 1,
    staleTime: 60000,
  });
  const colleagueCandidates = (((colleaguesQ.data as any)?.members || []) as any[])
    .filter((m) => !m.left_at && (m.active === undefined || m.active))
    .map((m) => ({
      id: String(m.username || '').toLowerCase(),
      name: m.display_name || m.username,
      self: !!m.is_self,
    }))
    .filter((c) => c.id);
  const publishCandidates: {
    id: string;
    name: string;
  }[] =
    !demo && (user?.allowed_assignees?.length ?? 0) > 0
      ? user!.allowed_assignees!.map((u) => ({id: u, name: nameOf(u)}))
      : demo
        ? Object.values(EMPLOYEES)
            .filter((e) => scopeSet === null || scopeSet.has(e.username))
            .map((e) => ({id: e.username, name: e.display_name || e.username}))
        : colleagueCandidates.map((c) => ({id: c.id, name: c.name}));
  const transferCandidates = (() => {
    if (demo) return publishCandidates;
    const list = colleagueCandidates.filter((c) => !c.self).map((c) => ({id: c.id, name: c.name}));
    return list.length ? list : publishCandidates;
  })();
  const onNewTask = () => {
    setTaskCreateContext({mode: 'normal'});
    setShowPublish(true);
  };
  const planAction = {
    label: t('plan.new'),
    icon: 'plus' as const,
    onPress: () => setShowPlan(true),
  };
  const newTaskAction = {label: t('action.newTask'), icon: 'plus' as const, onPress: onNewTask};
  const primaryAction = planAction;
  const secondaryAction = isManager ? [newTaskAction] : [];
  const callParticipantSeeds = (usernames: string[]) => {
    const directory = ((colleaguesQ.data as any)?.members || []) as any[];
    const uniqueUsernames = [
      ...new Map(
        usernames.map((username) => [username.trim().toLowerCase(), username.trim()]),
      ).values(),
    ].filter(Boolean);
    return uniqueUsernames.map((username) => {
      const member = directory.find(
        (item) => String(item?.username || '').toLowerCase() === username.toLowerCase(),
      );
      return {username, displayName: String(member?.display_name || username)};
    });
  };
  async function reconnectActiveCall() {
    const c = callCtx.current;
    if (!c?.channelId || !c.callSessionId || callReconnectingRef.current) return false;
    callReconnectingRef.current = true;
    try {
      const info: any = await getCallToken({
        channel_id: c.channelId,
        is_initiator: false,
        room: c.room,
        call_session_id: c.callSessionId,
      });
      const url = String(info?.signal_url || info?.url || '');
      const token = String(info?.token || '');
      if (!url || !token) return false;
      callRef.current?.connect(url, token, {
        room: c.room,
        channelId: c.channelId,
        callSessionId: c.callSessionId,
        enabled: c.realtimeTranscription,
        currentUsername: String(info?.username || me),
        participants: callParticipantSeeds(c.participants),
      });
      return true;
    } catch {
      return false;
    } finally {
      callReconnectingRef.current = false;
    }
  }
  const lastResumeAttemptRef = useRef(0);
  async function resumeLostCall(lost: typeof callCtx.current) {
    if (!lost) return;
    const deadline = Date.now() + RECONNECT_FAIL_MS;
    while (callCtx.current === lost && Date.now() < deadline) {
      const wait = lastResumeAttemptRef.current + 2000 - Date.now();
      if (wait > 0) await new Promise((resolve) => setTimeout(resolve, wait));
      if (callCtx.current !== lost) return;
      lastResumeAttemptRef.current = Date.now();
      if (await reconnectActiveCall()) return;
    }
  }
  async function joinCallSession(
    channelId: string,
    room: string,
    callSessionId: string,
    participants: string[] = [],
  ) {
    if (!channelId || !room || !callSessionId || callStartingRef.current) return false;
    callStartingRef.current = true;
    try {
      const info: any = await getCallToken({
        channel_id: channelId,
        is_initiator: false,
        room,
        call_session_id: callSessionId,
      });
      const url = String(info?.signal_url || info?.url || '');
      const token = String(info?.token || '');
      if (!url || !token) return false;
      const callParticipants = Array.isArray(info?.call_participants)
        ? info.call_participants
        : participants;
      callCtx.current = {
        room: String(info?.room || room),
        channelId,
        callSessionId,
        rootPostId: String(info?.call_invite_post_id || callSessionId),
        participants: callParticipants,
        recording: !!info?.recording_summary_enabled,
        realtimeTranscription:
          info?.realtime_transcription_enabled === true || info?.recording_summary_enabled === true,
        started: false,
        recordingStarting: false,
        recordingAttempts: 0,
      };
      setPendingJoinRequests([]);
      showCallAndConnect(url, token, {
        room: callCtx.current.room,
        channelId,
        callSessionId,
        enabled: callCtx.current.realtimeTranscription,
        isIncoming: true,
        currentUsername: String(info?.username || me),
        participants: callParticipantSeeds(callParticipants),
      });
      return true;
    } finally {
      callStartingRef.current = false;
    }
  }
  function joinCallFromRecord(record: ChatCallRecord, room: string) {
    return joinCallSession(
      record.channelId,
      room,
      record.callSessionId,
      record.participantUsernames,
    );
  }
  async function decidePendingJoin(username: string, approved: boolean) {
    const request = pendingJoinRequests.find((item) => item.username === username);
    if (!request) return;
    await decideCallJoin(request.callSessionId, username, approved);
    setPendingJoinRequests((current) => current.filter((item) => item.username !== username));
  }
  async function startCallInChannel(channelId: string, peerUsernames?: string[]) {
    if (!channelId || inCall || callStartingRef.current) return;
    if (demo) {
      showCallAndConnect('wss://livekit.example', 'DEMO_TOKEN');
      return;
    }
    callStartingRef.current = true;
    dismissCallFailure();
    const redial: CallRedialTarget = {kind: 'channel', channelId, peers: peerUsernames};
    try {
      const info: any = await getCallToken({
        channel_id: channelId,
        is_initiator: true,
        ...(peerUsernames && peerUsernames.length ? {peer_usernames: peerUsernames} : {}),
      });
      const url = String(info?.signal_url || info?.url || '');
      const token = String(info?.token || '');
      const busy = readBusyNotice(info);
      if (busy.busy) {
        showCallFailure(t(busy.messageKey), redial, {
          type: 'end',
          reason: 'busy',
          busyReason: busy.reason,
        });
        return;
      }
      if (!url || !token) {
        reportCallStartFailure(classifyCallStartFailure({payload: info}), redial, channelId);
        return;
      }
      {
        callCtx.current = {
          room: String(info?.room || ''),
          channelId,
          callSessionId: String(info?.call_session_id || ''),
          rootPostId: String(info?.call_invite_post_id || info?.call_session_id || ''),
          participants: Array.isArray(info?.call_participants)
            ? info.call_participants
            : peerUsernames || [],
          recording: !!info?.recording_summary_enabled,
          realtimeTranscription:
            info?.realtime_transcription_enabled === true ||
            info?.recording_summary_enabled === true,
          started: false,
          recordingStarting: false,
          recordingAttempts: 0,
          redial,
        };
        const c = callCtx.current;
        const callParticipants = c?.participants || [];
        showCallAndConnect(
          url,
          token,
          c
            ? {
                room: c.room,
                channelId: c.channelId,
                callSessionId: c.callSessionId,
                enabled: c.realtimeTranscription,
                isIncoming: false,
                currentUsername: String(info?.username || me),
                participants: callParticipantSeeds(callParticipants),
              }
            : undefined,
        );
        if (busy.skipped.length) {
          showCallNotice(t('call.busySkipped', {names: busySkippedNames(busy.skipped, nameOf)}));
        }
      }
    } catch (error) {
      reportCallStartFailure(classifyCallStartFailure({error}), redial, channelId);
    } finally {
      callStartingRef.current = false;
    }
  }
  async function startCall(m: {username: string}) {
    if (demo) {
      showCallAndConnect('wss://livekit.example', 'DEMO_TOKEN');
      return;
    }
    if (inCall || callStartingRef.current) return;
    try {
      const dm: any = await openDmWith(m.username);
      const channelId = String(dm?.channel_id || dm?.id || '');
      if (!channelId) throw new Error(t('call.networkRetry'));
      await startCallInChannel(channelId, [m.username]);
    } catch (error) {
      reportCallStartFailure(classifyCallStartFailure({error}), {kind: 'dm', username: m.username});
    }
  }
  async function openDmWithUser(username: string) {
    if (demo || !username) {
      setNav('chat');
      return;
    }
    try {
      const dm: any = await openDmWith(username);
      const channelId = String(dm?.channel_id || dm?.id || '');
      if (channelId) setChatChannelTarget(channelId);
    } catch {}
    setNav('chat');
  }
  async function acceptIncoming(call: IncomingCall): Promise<CallTokenFailure | null> {
    const attemptToken = async (): Promise<CallTokenFailure | null> => {
      let payload: unknown = null;
      let status = 200;
      let threw = false;
      try {
        payload = await getCallToken({
          channel_id: call.channel_id,
          is_initiator: false,
          room: call.room,
          ...(call.call_session_id ? {call_session_id: call.call_session_id} : {}),
        });
      } catch (err: any) {
        threw = true;
        status = Number(err?.status) || 0;
        payload = err?.payload ?? null;
      }
      const failure = classifyCallTokenFailure(payload, status, threw);
      if (failure) return failure;
      const info: any = payload;
      const url = String(info?.signal_url || info?.url || '');
      const token = String(info?.token || '');
      if (!url || !token) {
        return {kind: 'retryable', autoRetry: true, terminal: false};
      }
      callCtx.current = {
        room: String(info?.room || call.room || ''),
        channelId: call.channel_id,
        callSessionId: String(info?.call_session_id || call.call_session_id || ''),
        rootPostId: String(info?.call_invite_post_id || info?.call_session_id || ''),
        participants: Array.isArray(info?.call_participants) ? info.call_participants : [],
        recording: !!info?.recording_summary_enabled,
        realtimeTranscription:
          info?.realtime_transcription_enabled === true || info?.recording_summary_enabled === true,
        started: false,
        recordingStarting: false,
        recordingAttempts: 0,
        redial: call.channel_id ? {kind: 'channel', channelId: call.channel_id} : undefined,
      };
      const c = callCtx.current;
      const callParticipants = c?.participants || [];
      showCallAndConnect(
        url,
        token,
        c
          ? {
              room: c.room,
              channelId: c.channelId,
              callSessionId: c.callSessionId,
              enabled: c.realtimeTranscription,
              isIncoming: true,
              currentUsername: String(info?.username || me),
              participants: callParticipantSeeds(callParticipants),
            }
          : undefined,
      );
      return null;
    };
    let failure = await attemptToken();
    for (const delay of CALL_TOKEN_RETRY_DELAYS_MS) {
      if (!failure?.autoRetry) break;
      await new Promise((resolve) => setTimeout(resolve, delay));
      failure = await attemptToken();
    }
    return failure;
  }
  function selectNav(next: string) {
    if (next === 'library') setLibraryQuick('all');
    setNav(next);
  }
  function openPlanWeek(_username: string, monday: string) {
    const week = monday || mondayOf(currentToday);
    setCompactPane('detail');
    setStaffTab('plan');
    goPlanWeek(week);
    setNav('workdesk');
  }
  function openWorkPlan(sel: WorkSelection) {
    if (!sel || !me) return;
    openPlanWeek(me, '');
    onPlanWork(sel);
  }
  function openMineDestination(destination: MineDestination) {
    const route = mineRoute(destination);
    if (route.personalPlan) setStaffTab('plan');
    if (route.libraryQuick) setLibraryQuick(route.libraryQuick);
    if (route.feedback) setFeedbackRequest({nonce: Date.now()});
    setNav(route.nav);
  }
  return (
    <View style={styles.root}>
      <View style={styles.win}>
        <TopBar
          primary={primaryAction}
          secondary={secondaryAction}
          onAnnouncements={() => {
            setPendingAnnouncementId('');
            setNav('announcements');
          }}
          announcementTitles={
            announcementListQuery.isLoading || announcementListQuery.isError
              ? []
              : (announcementListQuery.data?.items || [])
                  .map((item) => String(item.title || ''))
                  .filter(Boolean)
          }
          announcementText={
            announcementListQuery.isLoading
              ? t('common.loading')
              : announcementListQuery.isError
                ? t('ann.loadFailed')
                : (announcementListQuery.data?.items || [])
                    .map((item) => String(item.title || ''))
                    .filter(Boolean)
                    .join('　 ·　 ') || t('ann.empty')
          }
        />
        <View style={styles.body}>
          <Sidebar
            active={nav === 'applications' ? 'mine' : nav}
            onSelect={selectNav}
            userName={user?.display_name || user?.username || t('common.me')}
            username={user?.username}
            roleTitle={title}
            chatBadge={chatBadge}
            notifBadge={notificationBadge}
            annBadge={announcementBadge}
          />
          <View style={styles.main}>
            {nav === 'workdesk' ? (
              <View style={styles.workdeskFrame}>
                {compactWorkbench ? (
                  <View style={styles.paneTabs}>
                    {(['list', 'detail'] as const).map((pane) => (
                      <Pressable
                        key={pane}
                        style={[styles.paneTab, compactPane === pane && styles.paneTabOn]}
                        onPress={() => setCompactPane(pane)}
                        accessibilityRole="button"
                        accessibilityState={{selected: compactPane === pane}}
                      >
                        <Text style={styles.paneTabText}>
                          {t(pane === 'list' ? 'shell.listView' : 'shell.detailView')}
                        </Text>
                      </Pressable>
                    ))}
                  </View>
                ) : null}
                <View style={styles.workdesk}>
                  <View
                    style={[
                      styles.workdeskList,
                      compactWorkbench && styles.paneFull,
                      compactWorkbench && compactPane !== 'list' && styles.paneHidden,
                    ]}
                  >
                    <MiddleColumn
                      role={viewer}
                      planMode={planEnabled}
                      planWeekOf={weekOf}
                      taskHasMore={tasksLive.hasMore}
                      taskLoadingMore={tasksLive.loadingMore}
                      onLoadMoreTasks={tasksLive.loadMore}
                      taskLoadError={tasksLive.error}
                      onRetryTasks={tasksLive.refresh}
                      me={me}
                      tasks={tasks}
                      live={live}
                      liveNote={liveNote}
                      onTask={setSelectedTask}
                      onPlanItem={(item, mode) => setPlanItemDetail({item, mode})}
                    />
                  </View>
                  <View
                    style={[
                      styles.workdeskDetail,
                      compactWorkbench && compactPane !== 'detail' && styles.paneHidden,
                    ]}
                  >
                    {planEnabled ? (
                      <View style={{flex: 1, minHeight: 0, gap: 10}}>
                        <View style={styles.mgrToggle}>
                          <Pressable
                            style={[styles.mgrTogBtn, staffTab === 'plan' && styles.mgrTogOn]}
                            onPress={() => setStaffTab('plan')}
                          >
                            <Text
                              style={[styles.mgrTogTxt, staffTab === 'plan' && styles.mgrTogTxtOn]}
                            >
                              {t('plan.toggleMine')}
                            </Text>
                          </Pressable>
                          <Pressable
                            style={[styles.mgrTogBtn, staffTab === 'stats' && styles.mgrTogOn]}
                            onPress={() => setStaffTab('stats')}
                          >
                            <Text
                              style={[styles.mgrTogTxt, staffTab === 'stats' && styles.mgrTogTxtOn]}
                            >
                              {t('plan.toggleCompletion')}
                            </Text>
                          </Pressable>
                        </View>
                        {staffTab === 'stats' ? (
                          <StaffTaskOverview tasks={tasks} me={me} />
                        ) : (
                          <MyPlanView
                            tasks={tasks}
                            me={me}
                            demo={demo}
                            weekMonday={planMonday}
                            pickedDate={planPickedDate}
                            onWeekMonday={(mon) => goPlanWeek(mon)}
                            onPickDay={(d) => goPlanWeek(mondayOf(d), d)}
                            onNew={() => {
                              setEditPlanItem(null);
                              setPlanPickedHours('');
                              setShowPlan(true);
                            }}
                            onOpenItem={openMyPlanItem}
                            onInsertDay={onInsertPlanDay}
                            onPlanWork={onPlanWork}
                            onOpenTask={openTaskById}
                          />
                        )}
                      </View>
                    ) : (
                      <StaffTaskOverview tasks={tasks} me={me} />
                    )}
                  </View>
                </View>
              </View>
            ) : nav === 'chat' ? (
              <ChatScreen
                initialDm={chatTarget}
                onConsumeInitialDm={() => setChatTarget(undefined)}
                initialChannel={chatChannelTarget}
                onConsumeInitialChannel={() => setChatChannelTarget(undefined)}
                onOpenTask={openTaskById}
                onOpenTaskSettle={openTaskSettle}
                canDispatch={isManager}
                dispatchCandidates={publishCandidates}
                onCall={startCall}
                onCallChannel={(channelId, peerUsername, peerUsernames) =>
                  startCallInChannel(
                    channelId,
                    peerUsernames?.length
                      ? peerUsernames
                      : peerUsername
                        ? [peerUsername]
                        : undefined,
                  )
                }
                onJoinCall={(record, room) => {
                  void joinCallFromRecord(record, room);
                }}
              />
            ) : nav === 'taskPool' ? (
              <TaskPoolScreen
                demo={demo}
                me={me}
                canDispatch={isManager}
                dispatchCandidates={publishCandidates}
                prefill={taskPoolPrefill}
                onPrefillConsumed={() => setTaskPoolPrefill(undefined)}
                onOpenTask={(taskId, task) => {
                  if (task) {
                    setSelectedTask(task);
                    return;
                  }
                  setPendingPoolTaskId(taskId);
                  qc.invalidateQueries({queryKey: ['tasks']});
                }}
              />
            ) : nav === 'announcements' ? (
              <AnnouncementsScreen
                unreadIds={announcementUnread}
                onRead={(id) => notif.markRead([id])}
                initialId={pendingAnnouncementId}
              />
            ) : nav === 'notifications' ? (
              <NotificationsScreen
                me={me}
                tasks={tasks}
                canApprove={isManager}
                onTask={setSelectedTask}
                onTaskId={openTaskById}
                onNavigate={setNav}
                onPlanWeek={openPlanWeek}
                onPlanWork={openWorkPlan}
                onMine={openMineDestination}
                onAnnouncement={(id) => {
                  setPendingAnnouncementId(id);
                  setNav('announcements');
                }}
                onMessageUser={openDmWithUser}
                onFeedback={(id) => {
                  setFeedbackRequest({id, nonce: Date.now()});
                  setNav('mine');
                }}
              />
            ) : nav === 'library' ? (
              <LibraryScreen me={me} myDept={user?.department} initialQuick={libraryQuick} />
            ) : (
              <MineScreen
                onDestination={openMineDestination}
                feedbackRequest={feedbackRequest}
                feedbackFrom={feedbackFromRef.current}
              />
            )}
          </View>
        </View>
      </View>

      {!demo ? <NotifyPrompt /> : null}

      <MessageBannerOverlay
        banner={messageBanner}
        onPress={() => {
          if (messageBanner?.channel) {
            setChatChannelTarget(messageBanner.channel);
            setNav('chat');
          }
          setMessageBanner(null);
        }}
        onDismiss={() => setMessageBanner(null)}
      />

      <PublishTaskModal
        visible={showPublish}
        onClose={() => {
          setShowPublish(false);
          setTaskCreateContext({mode: 'normal'});
        }}
        candidates={publishCandidates}
        currentUsername={me}
        context={taskCreateContext}
      />
      {planEnabled ? (
        <NewPlanModal
          visible={showPlan}
          weekOf={weekOf}
          days={planWeek.isPlaceholderData ? undefined : planWeek.data?.days}
          demo={demo}
          editItem={editPlanItem}
          weekItems={planWeek.isPlaceholderData ? undefined : planWeek.data?.items}
          defaultPlanDate={planPickedDate}
          defaultHours={planPickedHours || undefined}
          targetUser={planEditTarget || undefined}
          presetWork={planPresetWork}
          onClose={() => {
            setShowPlan(false);
            setEditPlanItem(null);
            setPlanPickedHours('');
            setPlanEditTarget('');
            setPlanPresetWork(null);
          }}
          onCreated={() => {
            qc.invalidateQueries({queryKey: ['plan-week']});
            qc.invalidateQueries({queryKey: ['plan-month']});
            qc.invalidateQueries({queryKey: ['tasks']});
          }}
        />
      ) : null}
      {popupAnnouncement ? (
        <Modal visible transparent animationType="fade" onRequestClose={snoozeAnnouncementPopup}>
          <View style={styles.annPopupBackdrop}>
            <View style={styles.annPopupSheet}>
              <View style={styles.annPopupHead}>
                <Text style={styles.annPopupKicker}>{t('ann.newBadge')}</Text>
                <View style={{flex: 1}} />
                <Pressable
                  onPress={snoozeAnnouncementPopup}
                  hitSlop={8}
                  accessibilityLabel={t('ann.later')}
                >
                  <Text style={styles.checkoutClose}>✕</Text>
                </Pressable>
              </View>
              <View style={styles.annPopupBody}>
                <Text style={styles.annPopupTitle}>
                  {popupAnnouncement.pinned ? '📌 ' : ''}
                  {String(popupAnnouncement.title || '')}
                </Text>
                <MarkdownPreview content={String(popupAnnouncement.content_md || '')} />
              </View>
              <View style={styles.annPopupFoot}>
                <Pressable onPress={openAnnouncementsFromPopup} style={styles.annPopupLink}>
                  <Text style={styles.annPopupLinkText}>{t('ann.viewAll')}</Text>
                </Pressable>
                <View style={{flex: 1}} />
                <Pressable onPress={acknowledgeAnnouncement} style={styles.annPopupPrimary}>
                  <Text style={styles.annPopupPrimaryText}>{t('ann.gotIt')}</Text>
                </Pressable>
              </View>
            </View>
          </View>
        </Modal>
      ) : null}
      <TaskDetailModal
        task={selectedTask}
        me={me}
        isBoss={viewer === 'boss'}
        isAdmin={!!user?.is_admin}
        isManager={isManager}
        onEditPlan={onEditPlanTask}
        transferCandidates={transferCandidates}
        editCandidates={publishCandidates}
        demo={demo}
        initialMode={taskDetailIntent}
        onCompletionFailed={(failedTask) => setSelectedTask(failedTask)}
        onClose={() => {
          setSelectedTask(undefined);
          setTaskDetailIntent(undefined);
        }}
      />
      <PlanItemDetailModal
        item={planItemDetail?.item || null}
        mode={planItemDetail?.mode || 'owner'}
        demo={demo}
        onClose={() => setPlanItemDetail(null)}
      />
      <IncomingCallWatcher enabled={!demo && !inCall} onAccept={acceptIncoming} />
      <CallView
        ref={callRef}
        visible={inCall}
        joinRequests={pendingJoinRequests}
        onJoinDecision={(username, approved) => {
          void decidePendingJoin(username, approved);
        }}
        failure={
          !inCall && callFailure
            ? {
                id: callFailure.id,
                outcome: callFailure.outcome,
                message: callFailure.message,
                onRedial: callFailure.redial
                  ? () => {
                      if (callFailure.redial) redialCall(callFailure.redial);
                    }
                  : undefined,
                onDismiss: dismissCallFailure,
              }
            : null
        }
        notice={callNotice}
        onEvent={(m) => {
          if (m.type === 'participant') beginCallRecording();
          else if (m.type === 'disconnected') {
            if (m.notifyServer === false && m.reason === 'network-disconnected') {
              void resumeLostCall(callCtx.current);
            } else if (m.reason === 'reconnect-timeout') {
              const lost = callCtx.current;
              finishCall({notifyServer: false, stopRecording: false, reason: m.reason});
              if (lost)
                showCallFailure(t('call.networkError'), lost.redial, {
                  type: 'fail',
                  reason: 'network',
                });
            } else
              finishCall({
                notifyServer: m.notifyServer !== false,
                stopRecording: m.notifyServer !== false,
                reason: m.reason,
              });
          } else if (m.type === 'error') {
            const failed = callCtx.current;
            finishCall({notifyServer: false, stopRecording: false, reason: 'connection-error'});
            if (failed) {
              showCallFailure(
                t('call.connectFailedMsg', {message: m.message || t('call.networkRetry')}),
                failed.redial,
                {type: 'fail', reason: m.failReason || 'unknown'},
              );
            }
          }
        }}
      />
    </View>
  );
}
function NotifyPrompt() {
  const {t} = useI18n();
  const [visible, setVisible] = useState(() => notifyPromptVisible());
  if (!visible) return null;
  return (
    <View style={styles.notifyPromptWrap} pointerEvents="box-none">
      <View style={styles.notifyPromptCard}>
        <View style={styles.notifyPromptIcon}>
          <Icon name="bell" size={18} color={colors.brand} />
        </View>
        <View style={styles.msgBannerText}>
          <Text style={styles.notifyPromptTitle}>{t('notif.prompt.title')}</Text>
          <Text style={styles.notifyPromptBody}>{t('notif.prompt.body')}</Text>
        </View>
        <Pressable
          style={styles.notifyPromptLater}
          onPress={() => {
            dismissNotifyPrompt();
            setVisible(false);
          }}
        >
          <Text style={styles.notifyPromptLaterText}>{t('notif.prompt.later')}</Text>
        </Pressable>
        <Pressable
          style={styles.notifyPromptEnable}
          onPress={async () => {
            await enableDesktopNotify();
            dismissNotifyPrompt();
            setVisible(false);
          }}
        >
          <Text style={styles.notifyPromptEnableText}>{t('notif.prompt.enable')}</Text>
        </Pressable>
      </View>
    </View>
  );
}
function MessageBannerOverlay({
  banner,
  onPress,
  onDismiss,
}: {
  banner: MessageBanner | null;
  onPress: () => void;
  onDismiss: () => void;
}) {
  const {t} = useI18n();
  const enter = useRef(new Animated.Value(0)).current;
  const pulse = useRef(new Animated.Value(0)).current;
  const bannerKey = banner ? `${banner.who}|${banner.text}` : '';
  useEffect(() => {
    if (!banner) return;
    enter.setValue(0);
    Animated.timing(enter, {
      toValue: 1,
      duration: 260,
      easing: Easing.out(Easing.back(1.4)),
      useNativeDriver: false,
    }).start();
    const loop = Animated.loop(
      Animated.sequence([
        Animated.timing(pulse, {
          toValue: 1,
          duration: 620,
          easing: Easing.inOut(Easing.quad),
          useNativeDriver: false,
        }),
        Animated.timing(pulse, {
          toValue: 0,
          duration: 620,
          easing: Easing.inOut(Easing.quad),
          useNativeDriver: false,
        }),
      ]),
    );
    loop.start();
    return () => loop.stop();
  }, [bannerKey]);
  if (!banner) return null;
  const translateY = enter.interpolate({inputRange: [0, 1], outputRange: [-24, 0]});
  const scale = pulse.interpolate({inputRange: [0, 1], outputRange: [1, 1.035]});
  const glow = pulse.interpolate({inputRange: [0, 1], outputRange: [0.35, 0.7]});
  return (
    <View style={styles.msgBannerWrap} pointerEvents="box-none">
      <Animated.View
        style={{
          opacity: enter,
          transform: [{translateY}, {scale}],
          shadowColor: colors.brand,
          shadowOpacity: glow as any,
          shadowRadius: 18,
          shadowOffset: {width: 0, height: 6},
          borderRadius: 14,
        }}
      >
        <Pressable style={styles.msgBannerCard} onPress={onPress}>
          <View style={styles.msgBannerIcon}>
            <Icon
              name={banner.kind === 'call' ? 'phone' : 'message'}
              size={19}
              color={colors.brand}
            />
          </View>
          <View style={styles.msgBannerText}>
            <View style={styles.msgBannerTagRow}>
              <View style={styles.msgBannerTag}>
                <Text style={styles.msgBannerTagText}>{t('notif.desktop.newTag')}</Text>
              </View>
              <Text style={styles.msgBannerWho} numberOfLines={1}>
                {banner.who || t('notif.desktop.msgTitle')}
              </Text>
            </View>
            <Text style={styles.msgBannerBody} numberOfLines={2}>
              {banner.text || t('notif.desktop.msgBody')}
            </Text>
          </View>
          <Pressable
            hitSlop={8}
            onPress={(event: any) => {
              event?.stopPropagation?.();
              onDismiss();
            }}
          >
            <Icon name="close" size={16} color="rgba(255,255,255,0.85)" />
          </Pressable>
        </Pressable>
      </Animated.View>
    </View>
  );
}
const styles = StyleSheet.create({
  notifyPromptWrap: {
    position: 'absolute',
    bottom: 20,
    left: 0,
    right: 0,
    alignItems: 'center',
    zIndex: 1900,
  },
  notifyPromptCard: {
    width: 520,
    maxWidth: '94%',
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    backgroundColor: colors.surface,
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 14,
    paddingHorizontal: 14,
    paddingVertical: 12,
    shadowColor: '#000',
    shadowOpacity: 0.12,
    shadowRadius: 16,
    shadowOffset: {width: 0, height: 6},
  },
  notifyPromptIcon: {
    width: 34,
    height: 34,
    borderRadius: 17,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.brandSoft,
  },
  notifyPromptTitle: {fontSize: 13.5, color: colors.text, fontWeight: typography.weight.bold},
  notifyPromptBody: {fontSize: 12, color: colors.text2, marginTop: 2, lineHeight: 16},
  notifyPromptLater: {paddingHorizontal: 10, paddingVertical: 7},
  notifyPromptLaterText: {fontSize: 12.5, color: colors.text2},
  notifyPromptEnable: {
    backgroundColor: colors.brand,
    borderRadius: 8,
    paddingHorizontal: 14,
    paddingVertical: 7,
  },
  notifyPromptEnableText: {fontSize: 12.5, color: '#fff', fontWeight: typography.weight.bold},
  msgBannerWrap: {
    position: 'absolute',
    top: 14,
    left: 0,
    right: 0,
    alignItems: 'center',
    zIndex: 2000,
  },
  msgBannerCard: {
    width: 380,
    maxWidth: '92%',
    flexDirection: 'row',
    alignItems: 'center',
    gap: 11,
    borderWidth: 1,
    borderColor: colors.brandStrong,
    borderRadius: 14,
    backgroundColor: colors.brand,
    paddingHorizontal: 13,
    paddingVertical: 11,
  },
  msgBannerIcon: {
    width: 34,
    height: 34,
    borderRadius: 10,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#fff',
  },
  msgBannerText: {flex: 1, minWidth: 0},
  msgBannerTagRow: {flexDirection: 'row', alignItems: 'center', gap: 7},
  msgBannerTag: {
    backgroundColor: 'rgba(255,255,255,0.22)',
    borderRadius: 5,
    paddingHorizontal: 6,
    paddingVertical: 1,
  },
  msgBannerTagText: {
    fontSize: 10.5,
    color: '#fff',
    fontWeight: typography.weight.bold,
    letterSpacing: 0.3,
  },
  msgBannerWho: {
    flex: 1,
    minWidth: 0,
    fontSize: 13.5,
    color: '#fff',
    fontWeight: typography.weight.bold,
  },
  msgBannerBody: {fontSize: 12.5, color: 'rgba(255,255,255,0.95)', marginTop: 3, lineHeight: 17},
  checkoutClose: {fontSize: 17, color: colors.muted},
  annPopupBackdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.45)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 24,
  },
  annPopupSheet: {
    width: 620,
    maxWidth: '100%',
    maxHeight: '80%',
    backgroundColor: colors.surface,
    borderRadius: radii.sheet,
    overflow: 'hidden',
  },
  annPopupHead: {flexDirection: 'row', alignItems: 'center', paddingHorizontal: 20, paddingTop: 16},
  annPopupKicker: {
    fontSize: 12,
    fontWeight: typography.weight.bold,
    color: colors.brand,
    letterSpacing: 0.5,
  },
  annPopupBody: {paddingHorizontal: 20, paddingTop: 8, paddingBottom: 16},
  annPopupTitle: {
    fontSize: 19,
    fontWeight: typography.weight.bold,
    color: colors.text,
    marginBottom: 10,
  },
  annPopupFoot: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: 20,
    paddingVertical: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  annPopupLink: {paddingVertical: 6, paddingHorizontal: 4},
  annPopupLinkText: {fontSize: 13, color: colors.muted},
  annPopupPrimary: {
    paddingVertical: 9,
    paddingHorizontal: 20,
    borderRadius: 8,
    backgroundColor: colors.brand,
  },
  annPopupPrimaryText: {fontSize: 14, fontWeight: typography.weight.bold, color: '#fff'},
  root: {flex: 1, width: '100%', minHeight: 0, backgroundColor: colors.bg},
  win: {flex: 1, width: '100%', minHeight: 0, backgroundColor: colors.bg},
  mgrToggle: {
    flexDirection: 'row',
    gap: 6,
    alignSelf: 'flex-start',
    backgroundColor: colors.surface2,
    borderRadius: 999,
    padding: 3,
  },
  mgrTogBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 14,
    paddingVertical: 6,
    borderRadius: 999,
  },
  mgrTogOn: {
    backgroundColor: colors.surface,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  mgrTogTxt: {fontSize: 12.5, color: colors.text2, fontWeight: typography.weight.medium},
  mgrTogTxtOn: {color: colors.brand},
  body: {flex: 1, flexDirection: 'row', minHeight: 0},
  main: {flex: 1, minWidth: 0, minHeight: 0},
  workdeskFrame: {flex: 1, minHeight: 0},
  workdesk: {flex: 1, flexDirection: 'row', minHeight: 0, minWidth: 0},
  workdeskList: {width: '30%', minWidth: 220, maxWidth: 300, flexShrink: 0, minHeight: 0},
  workdeskDetail: {flex: 1, minWidth: 0, minHeight: 0},
  paneFull: {width: '100%', minWidth: 0, maxWidth: '100%', flex: 1},
  paneHidden: {display: 'none'},
  paneTabs: {flexDirection: 'row', gap: 8, padding: 8, backgroundColor: colors.surface},
  paneTab: {paddingHorizontal: 16, paddingVertical: 8, borderRadius: radii.control},
  paneTabOn: {backgroundColor: colors.brandSoft},
  paneTabText: {fontSize: 13, color: colors.text2},
});
