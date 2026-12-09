import React, {useEffect, useState} from 'react';
import {
  ActivityIndicator,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  useWindowDimensions,
  View,
} from 'react-native';
import {colors, radii, typography} from '../../theme/tokens';
import {Icon} from '../../components/Icon';
import {Logo} from '../../components/Logo';
import {useAuth} from './AuthProvider';
import {useI18n} from '../../i18n';
import {friendlyError} from '../../data/friendlyError';
import {safeLoginNextPath} from './loginNavigation';
import {QrLoginPanel} from './QrLoginPanel';
export function LoginScreen() {
  const {t} = useI18n();
  const {login, acceptQrLogin, reloginReason} = useAuth();
  const {width} = useWindowDimensions();
  const wide = width >= 860;
  const [loginId, setLoginId] = useState('');
  const [password, setPassword] = useState('');
  const [showPwd, setShowPwd] = useState(false);
  const [focus, setFocus] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [mode, setMode] = useState<'qr' | 'account'>('qr');
  useEffect(() => {
    try {
      const location = globalThis.location;
      const params = new URLSearchParams(location?.search || '');
      const message = params.get('err');
      if (message) {
        setError(message);
        params.delete('err');
        const cleanSearch = params.toString();
        globalThis.history?.replaceState(
          globalThis.history.state,
          '',
          `${location.pathname}${cleanSearch ? `?${cleanSearch}` : ''}${location.hash || ''}`,
        );
      } else {
        const reloginMessage = globalThis.sessionStorage?.getItem('jclawReloginReason') || '';
        if (reloginMessage) setError(reloginMessage);
      }
    } catch {}
  }, []);
  async function submit() {
    if (submitting) return;
    if (!loginId.trim() || !password) {
      setError(t('login.errEmpty'));
      return;
    }
    setSubmitting(true);
    setError('');
    try {
      await Promise.race([
        login(loginId.trim(), password),
        new Promise<never>((_, reject) =>
          setTimeout(() => reject(new Error(t('login.errTimeout'))), 12000),
        ),
      ]);
      try {
        globalThis.sessionStorage?.removeItem('jclawReloginReason');
      } catch {}
      const next = safeLoginNextPath(globalThis.location?.search || '');
      if (next) globalThis.location?.replace(next);
    } catch (e) {
      setError(friendlyError(e, t, 'auth:login'));
    } finally {
      setSubmitting(false);
    }
  }
  const completeQrLogin = React.useCallback(
    async (result: Parameters<typeof acceptQrLogin>[0]) => {
      await acceptQrLogin(result);
      const next = safeLoginNextPath(globalThis.location?.search || '');
      if (next) globalThis.location?.replace(next);
    },
    [acceptQrLogin],
  );
  return (
    <View style={styles.root}>
      {wide ? (
        <View style={styles.brand}>
          <View style={styles.brandAccent} />
          <View style={styles.brandInner}>
            <View style={styles.logo}>
              <Logo size={56} radius={14} />
            </View>
            <Text style={styles.brandName}>JClaw</Text>
            <Text style={styles.brandTag}>{t('login.brandTag')}</Text>
            <View style={styles.features}>
              {[t('login.feat1'), t('login.feat2'), t('login.feat3'), t('login.feat4')].map((f) => (
                <View key={f} style={styles.featRow}>
                  <View style={styles.featDot}>
                    <Icon name="check" size={12} color={colors.brandStrong} />
                  </View>
                  <Text style={styles.featText}>{f}</Text>
                </View>
              ))}
            </View>
          </View>
          <Text style={styles.brandFoot}>JClaw Community Edition</Text>
        </View>
      ) : null}

      <View style={styles.formWrap}>
        <View style={styles.form}>
          {!wide ? (
            <View style={styles.logoSmall}>
              <Logo size={44} radius={11} />
            </View>
          ) : null}
          <Text style={styles.title}>{t('login.welcome')}</Text>
          <Text style={styles.subtitle}>{t('login.subtitle')}</Text>

          {reloginReason ? (
            <View style={styles.banner}>
              <Text style={styles.bannerText}>{reloginReason}</Text>
            </View>
          ) : null}

          <View style={styles.modeTabs}>
            <Pressable
              style={[styles.modeTab, mode === 'qr' && styles.modeTabOn]}
              onPress={() => setMode('qr')}
            >
              <Text style={[styles.modeText, mode === 'qr' && styles.modeTextOn]}>
                {t('login.qrTab')}
              </Text>
            </Pressable>
            <Pressable
              style={[styles.modeTab, mode === 'account' && styles.modeTabOn]}
              onPress={() => setMode('account')}
            >
              <Text style={[styles.modeText, mode === 'account' && styles.modeTextOn]}>
                {t('login.accountTab')}
              </Text>
            </Pressable>
          </View>

          {mode === 'qr' ? (
            <QrLoginPanel onSuccess={completeQrLogin} />
          ) : (
            <>
              <Text style={styles.label}>{t('login.account')}</Text>
              <TextInput
                style={[styles.input, focus === 'id' && styles.inputFocus]}
                placeholder={t('login.accountPlaceholder')}
                placeholderTextColor={colors.muted}
                autoCapitalize="none"
                value={loginId}
                onChangeText={setLoginId}
                onFocus={() => setFocus('id')}
                onBlur={() => setFocus('')}
                onSubmitEditing={submit}
              />

              <Text style={styles.label}>{t('login.password')}</Text>
              <View style={[styles.pwdRow, focus === 'pw' && styles.inputFocus]}>
                <TextInput
                  style={styles.pwdInput}
                  placeholder={t('login.password')}
                  placeholderTextColor={colors.muted}
                  secureTextEntry={!showPwd}
                  value={password}
                  onChangeText={setPassword}
                  onFocus={() => setFocus('pw')}
                  onBlur={() => setFocus('')}
                  onSubmitEditing={submit}
                />
                <Pressable style={styles.eye} onPress={() => setShowPwd((s) => !s)} hitSlop={8}>
                  <Icon name="eye" size={19} color={showPwd ? colors.brand : colors.muted} />
                </Pressable>
              </View>

              {error ? <Text style={styles.error}>{error}</Text> : null}

              <Pressable
                style={[styles.submit, submitting && styles.submitOff]}
                disabled={submitting}
                onPress={submit}
              >
                {submitting ? (
                  <ActivityIndicator color="#fff" />
                ) : (
                  <Text style={styles.submitText}>{t('login.submit')}</Text>
                )}
              </Pressable>
            </>
          )}
        </View>
      </View>
    </View>
  );
}
const styles = StyleSheet.create({
  root: {flex: 1, flexDirection: 'row', backgroundColor: colors.bg},
  brand: {
    flex: 0.82,
    minWidth: 360,
    backgroundColor: colors.surface2,
    paddingHorizontal: 58,
    paddingVertical: 48,
    justifyContent: 'center',
    borderRightWidth: 1,
    borderRightColor: colors.border,
  },
  brandAccent: {
    position: 'absolute',
    left: 0,
    top: 0,
    bottom: 0,
    width: 5,
    backgroundColor: colors.brand,
  },
  brandInner: {flex: 1, justifyContent: 'center', maxWidth: 420},
  logo: {
    alignItems: 'flex-start',
    marginBottom: 22,
  },
  brandName: {fontSize: 34, fontWeight: typography.weight.bold, color: colors.text},
  brandTag: {fontSize: 16, color: colors.text2, marginTop: 7, marginBottom: 34},
  features: {gap: 14},
  featRow: {flexDirection: 'row', alignItems: 'center', gap: 11},
  featDot: {
    width: 22,
    height: 22,
    borderRadius: 11,
    backgroundColor: colors.brandSoft,
    alignItems: 'center',
    justifyContent: 'center',
  },
  featText: {fontSize: 14, color: colors.text2},
  brandFoot: {fontSize: 12, color: colors.muted},
  formWrap: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
    padding: 32,
    backgroundColor: colors.surface,
  },
  form: {width: '100%', maxWidth: 410},
  modeTabs: {
    height: 40,
    flexDirection: 'row',
    padding: 3,
    marginBottom: 22,
    borderRadius: 8,
    backgroundColor: colors.surface2,
  },
  modeTab: {flex: 1, alignItems: 'center', justifyContent: 'center', borderRadius: 6},
  modeTabOn: {backgroundColor: colors.surface, borderWidth: 1, borderColor: colors.border},
  modeText: {fontSize: 13, color: colors.muted, fontWeight: typography.weight.medium},
  modeTextOn: {color: colors.text, fontWeight: typography.weight.bold},
  logoSmall: {
    alignItems: 'center',
    justifyContent: 'center',
    marginBottom: 20,
  },
  title: {fontSize: 25, fontWeight: typography.weight.bold, color: colors.text},
  subtitle: {fontSize: 14, color: colors.muted, marginTop: 7, marginBottom: 28},
  banner: {
    backgroundColor: colors.brandSoft,
    borderRadius: radii.control,
    padding: 11,
    marginBottom: 18,
  },
  bannerText: {fontSize: 12.5, color: colors.brandStrong},
  label: {
    fontSize: 12.5,
    color: colors.text2,
    fontWeight: typography.weight.medium,
    marginBottom: 7,
  },
  input: {
    backgroundColor: colors.surface2,
    borderWidth: 1.5,
    borderColor: 'transparent',
    borderRadius: radii.control,
    paddingHorizontal: 14,
    height: 48,
    fontSize: 15,
    color: colors.text,
    marginBottom: 16,
  },
  inputFocus: {borderColor: colors.brand, backgroundColor: colors.surface},
  pwdRow: {
    flexDirection: 'row',
    alignItems: 'center',
    backgroundColor: colors.surface2,
    borderWidth: 1.5,
    borderColor: 'transparent',
    borderRadius: radii.control,
    marginBottom: 16,
  },
  pwdInput: {flex: 1, paddingHorizontal: 14, height: 48, fontSize: 15, color: colors.text},
  eye: {width: 46, height: 46, alignItems: 'center', justifyContent: 'center'},
  error: {color: colors.red, fontSize: 13, marginBottom: 12},
  submit: {
    backgroundColor: colors.brand,
    borderRadius: radii.control,
    height: 50,
    alignItems: 'center',
    justifyContent: 'center',
    marginTop: 6,
  },
  submitOff: {opacity: 0.4},
  submitText: {color: '#fff', fontSize: 16, fontWeight: typography.weight.bold},
});
