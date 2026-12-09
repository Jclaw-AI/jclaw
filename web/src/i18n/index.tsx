import React, {createContext, useCallback, useContext, useEffect, useMemo, useState} from 'react';
import JA_JP from './locales/ja-JP.json';
import {
  BASE_LOCALE,
  parseLocaleAssets,
  localeAssetUrl,
  needsFetch,
  resolveDict,
  isDict,
  type Dict as LocaleDict,
  type LocaleKey,
} from './localeRegistry';
declare const __LOCALE_ASSETS__: string;
const ASSETS = parseLocaleAssets(typeof __LOCALE_ASSETS__ === 'string' ? __LOCALE_ASSETS__ : '');
const LOADED: Partial<Record<LocaleKey, LocaleDict>> = {};
const WAITERS = new Set<() => void>();
const INFLIGHT = new Map<LocaleKey, Promise<void>>();
function currentScriptSrc(): string {
  if (typeof document === 'undefined') return '';
  const el = document.querySelector(
    'script[src*="bundle.web.js"], script[src*="agent.bundle.js"]',
  ) as HTMLScriptElement | null;
  return el?.src || '';
}
export function ensureLocaleDict(locale: LocaleKey): Promise<void> {
  if (!needsFetch(locale, LOADED, ASSETS)) return Promise.resolve();
  const existing = INFLIGHT.get(locale);
  if (existing) return existing;
  const url = localeAssetUrl(ASSETS[locale] || '', currentScriptSrc());
  const job = (async () => {
    try {
      const response = await fetch(url, {credentials: 'same-origin'});
      if (!response.ok) return;
      const data = await response.json();
      if (isDict(data)) {
        LOADED[locale] = data as LocaleDict;
        WAITERS.forEach((fn) => fn());
      }
    } catch {
    } finally {
      INFLIGHT.delete(locale);
    }
  })();
  INFLIGHT.set(locale, job);
  return job;
}
export type Locale = 'zh-CN' | 'zh-TW' | 'ja-JP' | 'en-US';
export const LOCALES: {
  key: Locale;
  label: string;
  native: string;
}[] = [
  {key: 'ja-JP', label: '日本語', native: '日本語'},
  {key: 'en-US', label: 'English', native: 'EN'},
  {key: 'zh-CN', label: '简体中文', native: '简体'},
  {key: 'zh-TW', label: '繁體中文', native: '繁體'},
];
const STORAGE_KEY = 'jclaw.workbench.locale';
function browserLocale(): Locale {
  const langs: readonly string[] =
    typeof navigator === 'undefined' ? [] : navigator.languages || [navigator.language || ''];
  for (const raw of langs) {
    const lang = String(raw || '').toLowerCase();
    if (lang.startsWith('ja')) return 'ja-JP';
    if (lang.startsWith('en')) return 'en-US';
    if (/^zh-(tw|hk|mo|hant)/.test(lang)) return 'zh-TW';
    if (lang.startsWith('zh')) return 'zh-CN';
  }
  return 'ja-JP';
}
const DEFAULT_LOCALE: Locale = browserLocale();
type Dict = Record<string, string>;
const FALLBACK: Dict = JA_JP;
function dictFor(locale: Locale): Dict {
  return resolveDict(locale as LocaleKey, LOADED, FALLBACK);
}
function readStored(): Locale {
  if (typeof localStorage === 'undefined') return DEFAULT_LOCALE;
  const v = localStorage.getItem(STORAGE_KEY) as Locale | null;
  return v && LOCALES.some((x) => x.key === v) ? v : DEFAULT_LOCALE;
}
type I18nState = {
  locale: Locale;
  setLocale: (l: Locale) => void;
  t: (key: string, vars?: Record<string, string | number>) => string;
};
const I18nContext = createContext<I18nState | null>(null);
export function I18nProvider({children}: {children: React.ReactNode}) {
  const [locale, setLocaleState] = useState<Locale>(readStored);
  const [dictVersion, bump] = useState(0);
  useEffect(() => {
    const onLoaded = () => bump((n) => n + 1);
    WAITERS.add(onLoaded);
    void ensureLocaleDict(locale as LocaleKey);
    return () => {
      WAITERS.delete(onLoaded);
    };
  }, [locale]);
  const setLocale = useCallback((l: Locale) => {
    void ensureLocaleDict(l as LocaleKey).finally(() => {
      setLocaleState(l);
      if (typeof localStorage !== 'undefined') localStorage.setItem(STORAGE_KEY, l);
    });
  }, []);
  useEffect(() => {
    if (typeof document !== 'undefined') document.documentElement.lang = locale;
  }, [locale]);
  const t = useCallback(
    (key: string, vars?: Record<string, string | number>) => {
      const dict = dictFor(locale);
      let s = dict[key] ?? FALLBACK[key] ?? key;
      if (vars) for (const k of Object.keys(vars)) s = s.split(`{${k}}`).join(String(vars[k]));
      return s;
    },
    [locale, dictVersion],
  );
  const value = useMemo(() => ({locale, setLocale, t}), [locale, setLocale, t]);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}
export function useI18n(): I18nState {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    return {
      locale: DEFAULT_LOCALE,
      setLocale: () => {},
      t: (k, vars) => {
        let s = FALLBACK[k] ?? k;
        if (vars) for (const kk of Object.keys(vars)) s = s.split(`{${kk}}`).join(String(vars[kk]));
        return s;
      },
    };
  }
  return ctx;
}
export function t(key: string, vars?: Record<string, string | number>): string {
  const dict = dictFor(readStored());
  let s = dict[key] ?? FALLBACK[key] ?? key;
  if (vars) for (const k of Object.keys(vars)) s = s.split(`{${k}}`).join(String(vars[k]));
  return s;
}
