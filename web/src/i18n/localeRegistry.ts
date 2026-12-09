export type LocaleKey = 'zh-CN' | 'zh-TW' | 'ja-JP' | 'en-US';
export type Dict = Record<string, string>;
export const BASE_LOCALE: LocaleKey = 'ja-JP';
export function parseLocaleAssets(raw: unknown): Partial<Record<LocaleKey, string>> {
  if (typeof raw !== 'string' || !raw) return {};
  try {
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object') return {};
    const out: Partial<Record<LocaleKey, string>> = {};
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof v === 'string' && /^[A-Za-z0-9._-]+\.json$/.test(v)) out[k as LocaleKey] = v;
    }
    return out;
  } catch {
    return {};
  }
}
export function localeAssetUrl(fileName: string, scriptSrc?: string): string {
  if (!fileName || !/^[A-Za-z0-9._-]+$/.test(fileName)) return '';
  const src = (scriptSrc || '').split('?')[0];
  const slash = src.lastIndexOf('/');
  return slash >= 0 ? src.slice(0, slash + 1) + fileName : fileName;
}
export function needsFetch(
  locale: LocaleKey,
  loaded: Partial<Record<LocaleKey, Dict>>,
  assets: Partial<Record<LocaleKey, string>>,
): boolean {
  if (locale === BASE_LOCALE) return false;
  if (loaded[locale]) return false;
  return !!assets[locale];
}
export function resolveDict(
  locale: LocaleKey,
  loaded: Partial<Record<LocaleKey, Dict>>,
  base: Dict,
): Dict {
  return loaded[locale] || base;
}
export function isDict(value: unknown): value is Dict {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const entries = Object.entries(value as Record<string, unknown>).slice(0, 5);
  return (
    entries.length > 0 && entries.every(([k, v]) => typeof k === 'string' && typeof v === 'string')
  );
}
