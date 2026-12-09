import React, {useEffect, useRef, useState} from 'react';
import {Animated, Easing, Pressable, StyleSheet, Text, View} from 'react-native';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {Avatar} from '../../components/Avatar';
import {incomingTitleFrame} from './callUiWeb';
import {
  answerIncomingCall,
  dismissIncomingCall,
  listIncomingCalls,
} from '../../shared/api/endpoints';
import {type CallTokenFailure} from './callTokenFailure';
import {
  activeIncomingCalls,
  incomingCallKey,
  isIncomingCallGoneError,
  nextIncomingExpiryDelay,
  removeIncomingCall,
  type IncomingCallsData,
} from './incomingCallState';
import {playEndTone, playRingtone} from '../../shared/callAudio';
import {useMemberName} from '../../data/names';
import {useI18n} from '../../i18n';
export type IncomingCall = {
  room: string;
  channel_id: string;
  call_session_id?: string;
  from?: string;
};
export function IncomingCallWatcher({
  enabled,
  onAccept,
}: {
  enabled: boolean;
  onAccept: (
    call: IncomingCall,
  ) => Promise<CallTokenFailure | null> | CallTokenFailure | null | void;
}) {
  const {t} = useI18n();
  const [working, setWorking] = useState<'answer' | 'decline' | ''>('');
  const [answerFailure, setAnswerFailure] = useState<CallTokenFailure | null>(null);
  const [endedNotice, setEndedNotice] = useState(false);
  const closedRef = useRef<Set<string>>(new Set());
  const [nowMs, setNowMs] = useState(() => Date.now());
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ['incoming-calls'],
    queryFn: listIncomingCalls,
    enabled,
    retry: 0,
    staleTime: 30000,
    refetchInterval: enabled ? 60000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: 'always',
    refetchOnReconnect: 'always',
  });
  const nameOf = useMemberName();
  const listed = ((q.data as any)?.calls || []) as any[];
  const raw = activeIncomingCalls(listed, nowMs, closedRef.current) as any[];
  const call = raw[0];
  const expiryDelay = nextIncomingExpiryDelay(listed, nowMs);
  useEffect(() => {
    if (expiryDelay === null) return undefined;
    const timer = setTimeout(() => setNowMs(Date.now()), Math.min(expiryDelay + 50, 2147000000));
    return () => clearTimeout(timer);
  }, [expiryDelay, q.dataUpdatedAt]);
  useEffect(() => {
    if (!endedNotice) return undefined;
    const timer = setTimeout(() => setEndedNotice(false), 3000);
    return () => clearTimeout(timer);
  }, [endedNotice]);
  const hasCall = enabled && !!call;
  const ringRef = useRef<(() => void) | null>(null);
  const stopRing = () => {
    ringRef.current?.();
    ringRef.current = null;
  };
  useEffect(() => {
    if (hasCall) {
      if (!ringRef.current) ringRef.current = playRingtone();
    } else {
      stopRing();
    }
    return stopRing;
  }, [hasCall, incomingCallKey(call)]);
  const enter = useRef(new Animated.Value(0)).current;
  const ring = useRef(new Animated.Value(0)).current;
  useEffect(() => {
    if (!hasCall) return;
    enter.setValue(0);
    Animated.timing(enter, {
      toValue: 1,
      duration: 280,
      easing: Easing.out(Easing.back(1.5)),
      useNativeDriver: false,
    }).start();
    const loop = Animated.loop(
      Animated.sequence([
        Animated.timing(ring, {
          toValue: 1,
          duration: 900,
          easing: Easing.out(Easing.quad),
          useNativeDriver: false,
        }),
        Animated.timing(ring, {toValue: 0, duration: 0, useNativeDriver: false}),
      ]),
    );
    loop.start();
    return () => loop.stop();
  }, [hasCall]);
  const callerName = hasCall
    ? String(call.caller_display || '').trim() ||
      nameOf(String(call.caller || call.caller_username || '')) ||
      String(call.caller || '') ||
      t('call.unknownCaller')
    : '';
  const callKey = hasCall ? String(call.call_session_id || call.room || '') : '';
  useEffect(() => {
    if (!callKey || typeof document === 'undefined') return undefined;
    const flashTitle = t('call.incomingTitleFlash', {name: callerName});
    let originalTitle = document.title;
    let timer: ReturnType<typeof setInterval> | null = null;
    let notification: Notification | null = null;
    let tick = 0;
    const stopFlash = () => {
      if (timer) clearInterval(timer);
      timer = null;
      if (document.title === flashTitle) document.title = originalTitle;
    };
    const startFlash = () => {
      if (timer || !document.hidden) return;
      originalTitle = document.title;
      tick = 0;
      document.title = flashTitle;
      timer = setInterval(() => {
        tick += 1;
        document.title = incomingTitleFrame(tick, flashTitle, originalTitle);
      }, 1000);
      if (
        !notification &&
        typeof Notification !== 'undefined' &&
        Notification.permission === 'granted'
      ) {
        try {
          notification = new Notification(flashTitle, {
            body: t('call.voiceCall'),
            tag: `jclaw-call-${callKey}`,
            requireInteraction: true,
          });
          notification.onclick = () => {
            window.focus();
            notification?.close();
          };
        } catch {
          notification = null;
        }
      }
    };
    const onVisibility = () => (document.hidden ? startFlash() : stopFlash());
    startFlash();
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      document.removeEventListener('visibilitychange', onVisibility);
      stopFlash();
      notification?.close();
    };
  }, [callKey, callerName, t]);
  if (!enabled || !call) {
    if (!enabled || !endedNotice) return null;
    return (
      <View style={styles.host} pointerEvents="box-none">
        <View style={[styles.card, styles.noticeCard]} testID="incoming-call-ended-notice">
          <Icon name="phone" size={14} color={colors.onCallMuted} />
          <Text style={styles.sub}>{t('call.incomingEnded')}</Text>
        </View>
      </View>
    );
  }
  const callerUser = String(call.caller || call.caller_username || '');
  const callerDisplay = String(call.caller_display || '').trim();
  const c: IncomingCall = {
    room: String(call.room || ''),
    channel_id: String(call.channel_id || ''),
    call_session_id: call.call_session_id ? String(call.call_session_id) : undefined,
    from:
      callerDisplay ||
      nameOf(callerUser) ||
      callerUser ||
      call.from_display ||
      call.initiator_display ||
      call.from ||
      call.initiator_username,
  };
  const key = incomingCallKey(call);
  const closeLocally = (target: IncomingCall, key: string) => {
    stopRing();
    if (key) closedRef.current.add(key);
    qc.setQueryData<IncomingCallsData>(['incoming-calls'], (data) =>
      removeIncomingCall(data, target.call_session_id, target.room),
    );
    setAnswerFailure(null);
  };
  const callGone = (target: IncomingCall, key: string) => {
    closeLocally(target, key);
    setEndedNotice(true);
    q.refetch().catch(() => {});
  };
  async function answer() {
    if (working) return;
    setWorking('answer');
    setAnswerFailure(null);
    stopRing();
    try {
      await answerIncomingCall(c.room, c.call_session_id);
      const failure = (await onAccept(c)) || null;
      if (failure) {
        setAnswerFailure(failure);
        if (failure.kind === 'busy') {
          await dismissIncomingCall(c.room, c.call_session_id).catch(() => {});
          await q.refetch();
          return;
        }
        if (!ringRef.current) ringRef.current = playRingtone();
        return;
      }
      await q.refetch();
    } catch (error) {
      if (isIncomingCallGoneError(error)) {
        callGone(c, key);
        return;
      }
      setAnswerFailure({kind: 'network', autoRetry: false, terminal: false});
      if (!ringRef.current) ringRef.current = playRingtone();
    } finally {
      setWorking('');
    }
  }
  function failureText(failure: CallTokenFailure): string {
    if (failure.kind === 'busy') return t('call.peerBusy');
    if (failure.kind === 'business') return failure.serverMessage || t('call.answerFailed');
    return t('call.networkRetry');
  }
  async function decline() {
    if (working) return;
    setWorking('decline');
    closeLocally(c, key);
    playEndTone();
    try {
      await dismissIncomingCall(c.room, c.call_session_id);
    } catch (error) {
      if (!isIncomingCallGoneError(error)) {
        dismissIncomingCall(c.room, c.call_session_id).catch(() => {});
      }
    } finally {
      setWorking('');
      q.refetch().catch(() => {});
    }
  }
  const translateY = enter.interpolate({inputRange: [0, 1], outputRange: [-20, 0]});
  const ringScale = ring.interpolate({inputRange: [0, 1], outputRange: [0.9, 2.2]});
  const ringOpacity = ring.interpolate({inputRange: [0, 1], outputRange: [0.55, 0]});
  return (
    <View style={styles.host} pointerEvents="box-none">
      <Animated.View style={[styles.card, {opacity: enter, transform: [{translateY}]}]}>
        <View style={styles.avatarWrap}>
          <Animated.View
            style={[styles.ripple, {transform: [{scale: ringScale}], opacity: ringOpacity}]}
          />

          <View style={styles.avatar}>
            <Avatar
              name={c.from || callerUser || '?'}
              username={callerUser || undefined}
              size={44}
            />
          </View>
        </View>
        <View style={{flex: 1, minWidth: 0}}>
          <View style={styles.tagRow}>
            <View style={styles.tag}>
              <Text style={styles.tagText}>{t('call.incomingTag')}</Text>
            </View>
            <View style={styles.kind}>
              <Icon name="phone" size={11} color={colors.onCallMuted} />
              <Text style={styles.kindText}>{t('call.voiceCall')}</Text>
            </View>
          </View>
          <Text style={styles.name} numberOfLines={1}>
            {c.from || t('call.unknownCaller')}
          </Text>
          {answerFailure ? (
            <Text style={styles.subError} numberOfLines={2}>
              {failureText(answerFailure)}
            </Text>
          ) : (
            <Text style={styles.sub}>{t('call.ringing')}</Text>
          )}
        </View>
        <Pressable
          style={[styles.btn, styles.decline, working ? styles.disabled : null]}
          disabled={!!working}
          onPress={decline}
        >
          <Text style={styles.btnText}>{working === 'decline' ? '…' : t('call.decline')}</Text>
        </Pressable>
        <Pressable
          style={[styles.btn, styles.accept, working ? styles.disabled : null]}
          disabled={!!working}
          onPress={answer}
        >
          <Text style={styles.btnText}>
            {working === 'answer'
              ? '…'
              : answerFailure && !answerFailure.terminal
                ? t('call.retry')
                : t('call.accept')}
          </Text>
        </Pressable>
      </Animated.View>
    </View>
  );
}
const styles = StyleSheet.create({
  subError: {fontSize: 12, color: colors.red, marginTop: 2},
  noticeCard: {width: 'auto', gap: 8, paddingVertical: 10},
  host: {position: 'absolute', top: 16, right: 16, zIndex: 50},
  card: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 13,
    width: 380,
    maxWidth: '100%',
    backgroundColor: colors.surfaceCall,
    borderRadius: 16,
    paddingVertical: 14,
    paddingHorizontal: 15,
    borderWidth: 1,
    borderColor: colors.callDivider,
    shadowColor: colors.text,
    shadowOpacity: 0.32,
    shadowRadius: 22,
    shadowOffset: {width: 0, height: 10},
  },
  avatarWrap: {width: 44, height: 44, alignItems: 'center', justifyContent: 'center'},
  ripple: {
    position: 'absolute',
    width: 44,
    height: 44,
    borderRadius: 22,
    backgroundColor: colors.green,
  },
  avatar: {
    width: 44,
    height: 44,
    borderRadius: 22,
    overflow: 'hidden',
    alignItems: 'center',
    justifyContent: 'center',
  },
  tagRow: {flexDirection: 'row', alignItems: 'center', gap: 6, marginBottom: 3},
  tag: {backgroundColor: colors.green, borderRadius: 5, paddingHorizontal: 6, paddingVertical: 1},
  tagText: {
    fontSize: 10.5,
    color: colors.onCall,
    fontWeight: typography.weight.bold,
    letterSpacing: 0.3,
  },
  kind: {flexDirection: 'row', alignItems: 'center', gap: 3},
  kindText: {fontSize: 11, color: colors.onCallMuted},
  name: {fontSize: 15.5, fontWeight: typography.weight.bold, color: colors.onCall},
  sub: {fontSize: 12, color: colors.onCallMuted, marginTop: 1},
  btn: {paddingVertical: 9, paddingHorizontal: 15, borderRadius: radii.control},
  decline: {backgroundColor: colors.red},
  accept: {backgroundColor: colors.green},
  btnText: {fontSize: 13, color: colors.onCall, fontWeight: typography.weight.bold},
  disabled: {opacity: 0.55},
});
