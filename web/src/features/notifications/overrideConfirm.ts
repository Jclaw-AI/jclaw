import {Platform} from 'react-native';
import {overrideApproversFromText} from './notifModel';
export async function confirmApprovalOverride(opts: {
  t: (key: string, params?: Record<string, string | number>) => string;
  nameOf?: (username: string) => string;
  overrideOf?: string[];
  serverText?: string;
}): Promise<boolean> {
  const {t, nameOf} = opts;
  const users =
    opts.overrideOf && opts.overrideOf.length
      ? opts.overrideOf
      : overrideApproversFromText(opts.serverText || '');
  const who = users
    .map((u) => (nameOf ? nameOf(u) : u))
    .filter(Boolean)
    .join(', ');
  const message = who ? t('approval.overrideConfirm', {who}) : t('approval.overrideConfirmGeneric');
  const title = t('approval.overrideConfirmTitle');
  const g = globalThis as {
    confirm?: (m: string) => boolean;
  };
  if (Platform.OS === 'web' && typeof g.confirm === 'function')
    return g.confirm(`${title}\n\n${message}`);
  const {Alert} = await import('react-native');
  return new Promise((resolve) =>
    Alert.alert(
      title,
      message,
      [
        {text: t('common.cancel'), style: 'cancel', onPress: () => resolve(false)},
        {text: t('approval.overrideConfirmOk'), onPress: () => resolve(true)},
      ],
      {cancelable: true, onDismiss: () => resolve(false)},
    ),
  );
}
