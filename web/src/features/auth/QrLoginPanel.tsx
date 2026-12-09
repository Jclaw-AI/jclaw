import React, {useCallback, useEffect, useRef, useState} from 'react';
import {ActivityIndicator, Image, Pressable, StyleSheet, Text, View} from 'react-native';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {
  cancelQrChallenge,
  createQrChallenge,
  fetchQrChallengeStatus,
  qrChallengeExpired,
  qrLoginDeviceId,
  qrPayloadDataUrl,
  qrPollDelay,
  redeemQrChallenge,
  type QrChallenge,
} from './qrLogin';
import type {SessionUser} from '../../shared/api/auth';
import {useI18n} from '../../i18n';
import {friendlyError} from '../../data/friendlyError';
type Props = {
  onSuccess(result: {cookie: string; user: SessionUser}): Promise<void>;
};
export function QrLoginPanel({onSuccess}: Props) {
  const {t} = useI18n();
  const [challenge, setChallenge] = useState<QrChallenge | null>(null);
  const [image, setImage] = useState('');
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  const activeRef = useRef(true);
  const challengeRef = useRef<QrChallenge | null>(null);
  const restart = useCallback(() => {
    const id = challengeRef.current?.challengeId;
    if (id) void cancelQrChallenge(id);
    setChallenge(null);
    setImage('');
    setError('');
    setAttempt((value) => value + 1);
  }, []);
  useEffect(() => {
    activeRef.current = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let current: QrChallenge | null = null;
    const deviceName =
      typeof navigator !== 'undefined'
        ? `JClaw Web · ${navigator.platform || 'Browser'}`
        : 'JClaw Web';
    const run = async () => {
      try {
        current = await createQrChallenge({deviceId: qrLoginDeviceId(), clientName: deviceName});
        if (!activeRef.current) return;
        challengeRef.current = current;
        setChallenge(current);
        setImage(await qrPayloadDataUrl(current.qrPayload));
        while (activeRef.current && current && !qrChallengeExpired(current)) {
          const delay = qrPollDelay(current.status);
          if (!delay) break;
          await new Promise<void>((resolve) => {
            timer = setTimeout(resolve, delay);
          });
          if (!activeRef.current) break;
          current = await fetchQrChallengeStatus(current);
          challengeRef.current = current;
          setChallenge(current);
          if (current.status === 'APPROVED') {
            const result = await redeemQrChallenge(current.challengeId);
            current = {...current, status: 'CONSUMED'};
            challengeRef.current = current;
            if (activeRef.current) await onSuccess(result);
            return;
          }
        }
        if (activeRef.current && current && qrChallengeExpired(current)) setChallenge(current);
      } catch (reason) {
        if (activeRef.current) setError(friendlyError(reason, t, 'auth:qrLogin'));
      }
    };
    void run();
    return () => {
      activeRef.current = false;
      if (timer) clearTimeout(timer);
      const id = current?.challengeId;
      if (id && current?.status !== 'CONSUMED') void cancelQrChallenge(id);
    };
  }, [attempt, onSuccess, t]);
  const terminal = !!challenge && qrChallengeExpired(challenge);
  const scanned = challenge?.status === 'SCANNED';
  return (
    <View style={styles.root}>
      <View style={styles.qrShell}>
        {image ? (
          <Image source={{uri: image}} style={styles.qr} resizeMode="contain" />
        ) : (
          <ActivityIndicator color={colors.brand} />
        )}
        {scanned ? (
          <View style={styles.cover}>
            <View style={styles.successIcon}>
              <Icon name="check" size={28} color="#fff" />
            </View>
            <Text style={styles.coverTitle}>{t('login.qrScanned')}</Text>
            <Text style={styles.coverText}>{t('login.qrConfirm')}</Text>
          </View>
        ) : terminal || error ? (
          <Pressable style={styles.cover} onPress={restart}>
            <View style={styles.refreshIcon}>
              <Icon name="refresh" size={25} color={colors.text2} />
            </View>
            <Text style={styles.coverTitle}>
              {error && !challenge
                ? t('login.qrLoadFailed')
                : challenge?.status === 'DENIED'
                  ? t('login.qrDenied')
                  : t('login.qrExpired')}
            </Text>
            <Text style={styles.coverText}>{t('login.qrRefresh')}</Text>
          </Pressable>
        ) : null}
      </View>
      <View style={styles.instruction}>
        <View style={styles.phoneIcon}>
          <Icon name="camera" size={18} color={colors.brand} />
        </View>
        <View style={styles.instructionText}>
          <Text style={styles.title}>{t('login.qrTitle')}</Text>
          <Text style={styles.hint}>{t('login.qrHint')}</Text>
        </View>
      </View>
      {challenge?.displayCode ? (
        <Text style={styles.code}>{t('login.qrSecurityCode', {code: challenge.displayCode})}</Text>
      ) : null}
      {error && !terminal ? <Text style={styles.error}>{error}</Text> : null}
    </View>
  );
}
const styles = StyleSheet.create({
  root: {alignItems: 'center', paddingTop: 4},
  qrShell: {
    width: 260,
    height: 260,
    padding: 12,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#fff',
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 8,
    overflow: 'hidden',
  },
  qr: {width: 236, height: 236},
  cover: {
    ...StyleSheet.absoluteFillObject,
    alignItems: 'center',
    justifyContent: 'center',
    gap: 7,
    backgroundColor: 'rgba(255,255,255,0.96)',
  },
  successIcon: {
    width: 52,
    height: 52,
    borderRadius: 26,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.green,
  },
  refreshIcon: {
    width: 52,
    height: 52,
    borderRadius: 26,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.surface2,
  },
  coverTitle: {fontSize: 16, color: colors.text, fontWeight: typography.weight.bold},
  coverText: {fontSize: 12.5, color: colors.muted},
  instruction: {marginTop: 18, flexDirection: 'row', alignItems: 'center', gap: 11},
  phoneIcon: {
    width: 36,
    height: 36,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: colors.brandSoft,
  },
  instructionText: {gap: 2},
  title: {fontSize: 14, color: colors.text, fontWeight: typography.weight.bold},
  hint: {fontSize: 12, color: colors.muted},
  code: {marginTop: 14, fontSize: 12, color: colors.text2, fontVariant: ['tabular-nums']},
  error: {marginTop: 10, color: colors.red, fontSize: 12},
});
