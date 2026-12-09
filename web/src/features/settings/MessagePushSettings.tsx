import React, {useState} from 'react';
import {
  ActivityIndicator,
  Modal,
  Pressable,
  StyleSheet,
  Switch,
  Text,
  TextInput,
  View,
} from 'react-native';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {colors, radii, typography} from '../../theme/tokens';
import {useI18n} from '../../i18n';
import {Icon} from '../../components/Icon';
import {
  getChatPushSettings,
  setChatPushEnabled,
  issueChatPushToken,
  revokeChatPushToken,
  setChatPushWebhook,
  issueChatPushWebhookSecret,
  testChatPushWebhook,
  listChatPushDeliveries,
  type ChatPushDelivery,
} from '../../shared/api/endpoints';
import {webhookUrlError, canSubmitWebhook} from './webhookUrl';
function Row({label, children}: {label: string; children: React.ReactNode}) {
  return (
    <View style={s.row}>
      <Text style={s.rowLabel}>{label}</Text>
      <View style={s.rowValue}>{children}</View>
    </View>
  );
}
export function MessagePushSettings() {
  const {t} = useI18n();
  const qc = useQueryClient();
  const [plain, setPlain] = useState('');
  const [copied, setCopied] = useState(false);
  const [confirm, setConfirm] = useState<'reset' | 'revoke' | 'secret' | null>(null);
  const [err, setErr] = useState('');
  const [hookUrl, setHookUrl] = useState('');
  const [hookUrlTouched, setHookUrlTouched] = useState(false);
  const [testResult, setTestResult] = useState<{
    status_code?: number;
    error?: string;
    latency_ms?: number;
  } | null>(null);
  const q = useQuery({queryKey: ['chat-push-settings'], queryFn: getChatPushSettings, retry: 1});
  const deliveriesQ = useQuery({
    queryKey: ['chat-push-deliveries'],
    queryFn: () => listChatPushDeliveries('', 20),
    enabled: !!q.data?.webhook_enabled,
    retry: 1,
  });
  const data = q.data;
  const invalidate = () => qc.invalidateQueries({queryKey: ['chat-push-settings']});
  const show = (e: unknown) => {
    const raw = String(
      (
        e as {
          message?: string;
        }
      )?.message ||
        e ||
        '',
    );
    setErr(
      raw.includes('409') || raw.includes('mm_token')
        ? t('push.errNoMmToken')
        : raw || t('push.errGeneric'),
    );
  };
  const toggle = useMutation({
    mutationFn: (next: boolean) => setChatPushEnabled(next),
    onSuccess: () => {
      setErr('');
      invalidate();
    },
    onError: show,
  });
  const issue = useMutation({
    mutationFn: issueChatPushToken,
    onSuccess: (res) => {
      setErr('');
      setConfirm(null);
      if (res.token) {
        setPlain(res.token);
        setCopied(false);
      }
      invalidate();
    },
    onError: show,
  });
  const revoke = useMutation({
    mutationFn: revokeChatPushToken,
    onSuccess: () => {
      setErr('');
      setConfirm(null);
      invalidate();
    },
    onError: show,
  });
  const saveHook = useMutation({
    mutationFn: (next: {enabled: boolean; url: string}) =>
      setChatPushWebhook(next.enabled, next.url),
    onSuccess: () => {
      setErr('');
      setHookUrlTouched(false);
      invalidate();
    },
    onError: show,
  });
  const issueSecret = useMutation({
    mutationFn: issueChatPushWebhookSecret,
    onSuccess: (res) => {
      setErr('');
      setConfirm(null);
      if (res.secret) {
        setPlain(res.secret);
        setCopied(false);
      }
      invalidate();
    },
    onError: show,
  });
  const sendTest = useMutation({
    mutationFn: testChatPushWebhook,
    onSuccess: (res) => {
      setErr('');
      setTestResult(res);
    },
    onError: (e) => {
      setTestResult(null);
      show(e);
    },
  });
  React.useEffect(() => {
    if (!hookUrlTouched && typeof data?.webhook_url === 'string') setHookUrl(data.webhook_url);
  }, [data?.webhook_url, hookUrlTouched]);
  const hasToken = !!data?.token_hint;
  const mmReady = !!data?.mm_token_ready;
  const busy =
    toggle.isPending ||
    issue.isPending ||
    revoke.isPending ||
    saveHook.isPending ||
    issueSecret.isPending ||
    sendTest.isPending;
  const hasSecret = !!data?.webhook_secret_hint;
  const urlErr = webhookUrlError(hookUrl);
  const deliveries: ChatPushDelivery[] = deliveriesQ.data?.deliveries || [];
  const testOk =
    !!testResult &&
    !testResult.error &&
    typeof testResult.status_code === 'number' &&
    testResult.status_code >= 200 &&
    testResult.status_code < 300;
  const copy = () => {
    if (typeof navigator !== 'undefined' && navigator.clipboard) {
      navigator.clipboard.writeText(plain);
      setCopied(true);
    }
  };
  const closePlain = () => {
    setPlain('');
    setCopied(false);
  };
  return (
    <>
      <Text style={s.sectionLabel}>{t('push.title')}</Text>
      <View style={s.card}>
        <Text style={s.hint}>{t('push.intro')}</Text>

        {q.isLoading ? (
          <ActivityIndicator color={colors.brand} />
        ) : q.isError ? (
          <Text style={s.err}>{t('push.errLoad')}</Text>
        ) : (
          <>
            <Row label={t('push.enabled')}>
              <Switch
                value={!!data?.enabled}
                disabled={!mmReady || busy}
                onValueChange={(next) => toggle.mutate(next)}
              />
            </Row>

            {!mmReady ? <Text style={s.warn}>{t('push.needMmToken')}</Text> : null}

            <View style={s.divider} />

            <Row label={t('push.token')}>
              {hasToken ? (
                <View style={s.tokenBox}>
                  <Text style={s.mono}>{data?.token_hint}</Text>
                  <Text style={s.sub}>
                    {t('push.issuedAt', {at: data?.token_issued_at || '—'})}
                  </Text>
                </View>
              ) : (
                <Text style={s.sub}>{t('push.tokenNone')}</Text>
              )}
            </Row>
            <View style={s.btnRow}>
              <Pressable
                disabled={busy}
                onPress={() => (hasToken ? setConfirm('reset') : issue.mutate())}
                style={[s.primary, busy && s.off]}
              >
                <Text style={s.primaryText}>{hasToken ? t('push.reset') : t('push.generate')}</Text>
              </Pressable>
              {hasToken ? (
                <Pressable
                  disabled={busy}
                  onPress={() => setConfirm('revoke')}
                  style={[s.danger, busy && s.off]}
                >
                  <Text style={s.dangerText}>{t('push.revoke')}</Text>
                </Pressable>
              ) : null}
            </View>

            <View style={s.divider} />

            <Row label={t('push.wsUrl')}>
              <Text style={s.mono} selectable>
                {data?.ws_url || '—'}
              </Text>
            </Row>
            <Text style={s.sub}>{t('push.wsHowTo')}</Text>
            <Row label={t('push.connections')}>
              <Text style={s.rowText}>{String(data?.active_connections ?? 0)}</Text>
            </Row>

            <View style={s.divider} />
            <Text style={s.subhead}>{t('push.hookTitle')}</Text>
            <Text style={s.hint}>{t('push.hookIntro')}</Text>

            <Text style={s.fieldLabel}>{t('push.hookUrl')}</Text>
            <TextInput
              style={[s.input, urlErr && hookUrlTouched ? s.inputBad : null]}
              value={hookUrl}
              onChangeText={(v) => {
                setHookUrl(v);
                setHookUrlTouched(true);
              }}
              placeholder="https://..."
              placeholderTextColor={colors.muted}
              autoCapitalize="none"
              autoCorrect={false}
            />

            {urlErr && hookUrlTouched ? (
              <Text style={s.err}>{t('push.hookUrlErr.' + urlErr)}</Text>
            ) : null}

            <Row label={t('push.hookEnabled')}>
              <Switch
                value={!!data?.webhook_enabled}
                disabled={busy || !hasSecret || !canSubmitWebhook(true, hookUrl)}
                onValueChange={(next) => saveHook.mutate({enabled: next, url: hookUrl.trim()})}
              />
            </Row>

            {!hasSecret ? <Text style={s.warn}>{t('push.hookNeedSecret')}</Text> : null}

            <View style={s.btnRow}>
              <Pressable
                disabled={busy || !canSubmitWebhook(!!data?.webhook_enabled, hookUrl)}
                onPress={() =>
                  saveHook.mutate({enabled: !!data?.webhook_enabled, url: hookUrl.trim()})
                }
                style={[
                  s.ghost,
                  (busy || !canSubmitWebhook(!!data?.webhook_enabled, hookUrl)) && s.off,
                ]}
              >
                <Text style={s.ghostText}>{t('push.hookSaveUrl')}</Text>
              </Pressable>
              <Pressable
                disabled={busy || !!urlErr}
                onPress={() => {
                  setTestResult(null);
                  sendTest.mutate();
                }}
                style={[s.ghost, (busy || !!urlErr) && s.off]}
              >
                <Text style={s.ghostText}>
                  {sendTest.isPending ? t('push.hookTesting') : t('push.hookTest')}
                </Text>
              </Pressable>
            </View>
            {testResult ? (
              <Text style={testOk ? s.okText : s.err}>
                {testOk
                  ? t('push.hookTestOk', {
                      code: testResult.status_code ?? 0,
                      ms: testResult.latency_ms ?? 0,
                    })
                  : t('push.hookTestFail', {
                      code: testResult.status_code ?? 0,
                      msg: testResult.error || '—',
                    })}
              </Text>
            ) : null}

            <Row label={t('push.hookSecret')}>
              {hasSecret ? (
                <View style={s.tokenBox}>
                  <Text style={s.mono}>{data?.webhook_secret_hint}</Text>
                  <Text style={s.sub}>
                    {t('push.issuedAt', {at: data?.webhook_secret_issued_at || '—'})}
                  </Text>
                </View>
              ) : (
                <Text style={s.sub}>{t('push.tokenNone')}</Text>
              )}
            </Row>
            <View style={s.btnRow}>
              <Pressable
                disabled={busy}
                onPress={() => (hasSecret ? setConfirm('secret') : issueSecret.mutate())}
                style={[s.primary, busy && s.off]}
              >
                <Text style={s.primaryText}>
                  {hasSecret ? t('push.reset') : t('push.hookGenSecret')}
                </Text>
              </Pressable>
            </View>

            {data?.webhook_enabled ? (
              <>
                <Text style={s.fieldLabel}>{t('push.hookDeliveries')}</Text>
                {deliveriesQ.isLoading ? (
                  <ActivityIndicator color={colors.brand} />
                ) : !deliveries.length ? (
                  <Text style={s.sub}>{t('push.hookNoDeliveries')}</Text>
                ) : (
                  deliveries.map((d) => (
                    <View key={d.id} style={s.delivRow}>
                      <Text style={s.delivTime}>
                        {(d.created_at || '').slice(0, 16).replace('T', ' ')}
                      </Text>

                      <Text
                        style={[
                          s.delivStatus,
                          d.status === 'failed'
                            ? s.delivFailed
                            : d.status === 'delivered'
                              ? s.delivOk
                              : s.delivPending,
                        ]}
                      >
                        {t('push.hookStatus.' + d.status)}
                      </Text>
                      <Text style={s.sub}>{t('push.hookAttempts', {n: d.attempts ?? 0})}</Text>
                      {d.status === 'failed' && (d.last_error || d.last_status_code) ? (
                        <Text style={s.delivErr} numberOfLines={2}>
                          {d.last_status_code ? String(d.last_status_code) + ' ' : ''}
                          {d.last_error || ''}
                        </Text>
                      ) : null}
                    </View>
                  ))
                )}
              </>
            ) : null}
          </>
        )}

        {err ? <Text style={s.err}>{err}</Text> : null}
      </View>

      <Modal visible={!!plain} transparent animationType="fade" onRequestClose={closePlain}>
        <Pressable style={s.overlay} onPress={closePlain}>
          <Pressable style={s.modal} onPress={(e) => e.stopPropagation()}>
            <Text style={s.modalTitle}>{t('push.plainTitle')}</Text>

            <Text style={s.warn}>{t('push.plainOnce')}</Text>
            <View style={s.plainBox}>
              <Text style={s.plain} selectable>
                {plain}
              </Text>
            </View>
            <View style={s.btnRow}>
              <Pressable onPress={copy} style={s.primary}>
                <Icon name={copied ? 'check' : 'key'} size={14} color="#fff" />
                <Text style={s.primaryText}>{copied ? t('push.copied') : t('push.copy')}</Text>
              </Pressable>
              <Pressable onPress={closePlain} style={s.ghost}>
                <Text style={s.ghostText}>{t('push.plainDone')}</Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>

      <Modal
        visible={!!confirm}
        transparent
        animationType="fade"
        onRequestClose={() => setConfirm(null)}
      >
        <Pressable style={s.overlay} onPress={() => setConfirm(null)}>
          <Pressable style={s.modal} onPress={(e) => e.stopPropagation()}>
            <Text style={s.modalTitle}>
              {t(
                confirm === 'revoke'
                  ? 'push.revokeTitle'
                  : confirm === 'secret'
                    ? 'push.hookSecretResetTitle'
                    : 'push.resetTitle',
              )}
            </Text>

            <Text style={s.hint}>
              {t(
                confirm === 'revoke'
                  ? 'push.revokeDesc'
                  : confirm === 'secret'
                    ? 'push.hookSecretResetDesc'
                    : 'push.resetDesc',
              )}
            </Text>
            <View style={s.btnRow}>
              <Pressable onPress={() => setConfirm(null)} style={s.ghost}>
                <Text style={s.ghostText}>{t('common.cancel')}</Text>
              </Pressable>
              <Pressable
                disabled={busy}
                onPress={() =>
                  confirm === 'revoke'
                    ? revoke.mutate()
                    : confirm === 'secret'
                      ? issueSecret.mutate()
                      : issue.mutate()
                }
                style={[s.danger, busy && s.off]}
              >
                <Text style={s.dangerText}>
                  {t(confirm === 'revoke' ? 'push.revoke' : 'push.reset')}
                </Text>
              </Pressable>
            </View>
          </Pressable>
        </Pressable>
      </Modal>
    </>
  );
}
const s = StyleSheet.create({
  sectionLabel: {
    fontSize: 12,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    marginTop: 8,
  },
  card: {
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    padding: 16,
    gap: 10,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
  },
  hint: {fontSize: 12, color: colors.text2, lineHeight: 18},
  warn: {fontSize: 12, color: colors.red, lineHeight: 18},
  err: {fontSize: 12, color: colors.red, lineHeight: 18},
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 12,
    minHeight: 32,
  },
  rowLabel: {fontSize: 13, color: colors.text, fontWeight: typography.weight.medium},
  rowValue: {flexShrink: 1, alignItems: 'flex-end'},
  rowText: {fontSize: 13, color: colors.text},
  tokenBox: {alignItems: 'flex-end', gap: 2},
  mono: {fontSize: 12.5, color: colors.text, fontVariant: ['tabular-nums']},
  sub: {fontSize: 11.5, color: colors.muted, lineHeight: 17},
  divider: {height: StyleSheet.hairlineWidth, backgroundColor: colors.border, marginVertical: 2},
  btnRow: {flexDirection: 'row', gap: 8, justifyContent: 'flex-end', flexWrap: 'wrap'},
  primary: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 8,
  },
  primaryText: {color: '#fff', fontSize: 12.5, fontWeight: typography.weight.medium},
  danger: {
    borderWidth: 1,
    borderColor: colors.red,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 8,
  },
  dangerText: {color: colors.red, fontSize: 12.5, fontWeight: typography.weight.medium},
  ghost: {
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 14,
    paddingVertical: 8,
  },
  ghostText: {color: colors.text2, fontSize: 12.5},
  off: {opacity: 0.5},
  overlay: {
    flex: 1,
    backgroundColor: 'rgba(15,23,42,.38)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 20,
  },
  modal: {
    width: '100%',
    maxWidth: 460,
    backgroundColor: colors.surface,
    borderRadius: radii.card,
    padding: 18,
    gap: 12,
  },
  modalTitle: {fontSize: 15, fontWeight: typography.weight.bold, color: colors.text},
  plainBox: {backgroundColor: colors.surface2, borderRadius: radii.control, padding: 12},
  plain: {fontSize: 12.5, color: colors.text, lineHeight: 19},
  subhead: {fontSize: 13, color: colors.text, fontWeight: typography.weight.bold, marginTop: 2},
  fieldLabel: {
    fontSize: 12,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    marginTop: 4,
  },
  input: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: radii.control,
    paddingHorizontal: 12,
    paddingVertical: 9,
    fontSize: 13,
    color: colors.text,
  },
  inputBad: {borderColor: colors.red},
  okText: {fontSize: 12, color: colors.green, lineHeight: 18},
  delivRow: {
    gap: 2,
    paddingVertical: 6,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  delivTime: {fontSize: 11.5, color: colors.text2, fontVariant: ['tabular-nums']},
  delivStatus: {fontSize: 12, fontWeight: typography.weight.medium},
  delivOk: {color: colors.green},
  delivFailed: {color: colors.red},
  delivPending: {color: colors.muted},
  delivErr: {fontSize: 11.5, color: colors.red, lineHeight: 17},
});
