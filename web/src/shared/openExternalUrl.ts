import {Linking} from 'react-native';
import {safeExternalUrl} from './externalLink';
export function openExternalUrl(raw: unknown): void {
  const url = safeExternalUrl(raw);
  if (url) Linking.openURL(url).catch(() => {});
}
