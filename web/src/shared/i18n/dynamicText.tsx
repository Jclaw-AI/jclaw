import React, {useEffect, useMemo, useState} from 'react';
import {Text, type TextProps} from 'react-native';
import type {Locale} from '../../i18n';
import {translateDynamicText} from '../api/endpoints';
import {dynamicTextLanguage} from './dynamicTextLanguage';
import {scheduleDynamicTranslation} from './dynamicTranslationQueue';
type State = {
  value: string;
  translated?: string;
  loading?: boolean;
};
const cache = new Map<string, string>();
const pending = new Map<string, Promise<string>>();
const TRANSLATION_ATTEMPTS = 2;
const RETRY_DELAY_MS = 750;
function localeLanguage(locale: Locale): 'zh' | 'ja' | 'en' {
  if (locale === 'ja-JP') return 'ja';
  if (locale === 'en-US') return 'en';
  return 'zh';
}
function shouldTranslate(value: string, locale: Locale): boolean {
  const text = value.trim();
  if (text.length < 2) return false;
  const source = dynamicTextLanguage(text);
  if (source === 'unknown') return false;
  return source !== localeLanguage(locale);
}
function stableKey(locale: Locale, value: string): string {
  return `${locale}:${value.trim()}`;
}
function wait(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
async function requestTranslation(text: string, locale: Locale): Promise<string> {
  let lastError: unknown = new Error('dynamic translation failed');
  for (let attempt = 0; attempt < TRANSLATION_ATTEMPTS; attempt += 1) {
    try {
      const res = await scheduleDynamicTranslation(() => translateDynamicText(text, locale));
      if (res?.ok === false) {
        throw new Error(String(res.warning || res.error || 'dynamic translation failed'));
      }
      const translated = String(res?.translated_text || '').trim();
      if (!translated) throw new Error('dynamic translation returned empty text');
      return translated;
    } catch (error) {
      lastError = error;
      if (attempt + 1 < TRANSLATION_ATTEMPTS) await wait(RETRY_DELAY_MS);
    }
  }
  throw lastError;
}
export function translateDynamicField(
  value: string | undefined | null,
  locale: Locale,
): Promise<string> {
  const text = String(value || '').trim();
  if (!shouldTranslate(text, locale)) return Promise.resolve(text);
  const key = stableKey(locale, text);
  const hit = cache.get(key);
  if (hit != null) return Promise.resolve(hit);
  const inFlight = pending.get(key);
  if (inFlight) return inFlight;
  const promise = requestTranslation(text, locale)
    .then((translated) => {
      cache.set(key, translated);
      return translated;
    })
    .catch(() => text)
    .finally(() => {
      pending.delete(key);
    });
  pending.set(key, promise);
  return promise;
}
export function useDynamicText(value: string | undefined | null, locale: Locale): string {
  const original = String(value || '');
  const key = useMemo(() => stableKey(locale, original), [locale, original]);
  const [state, setState] = useState<State>({value: original});
  useEffect(() => {
    let alive = true;
    const text = original.trim();
    if (!shouldTranslate(text, locale)) {
      setState({value: original});
      return () => {
        alive = false;
      };
    }
    const hit = cache.get(key);
    if (hit != null) {
      setState({value: original, translated: hit});
      return () => {
        alive = false;
      };
    }
    setState({value: original, loading: true});
    translateDynamicField(text, locale).then((translated) => {
      if (alive) setState({value: original, translated});
    });
    return () => {
      alive = false;
    };
  }, [key, locale, original]);
  return state.translated || state.value;
}
export function DynamicText({
  value,
  locale,
  children,
  ...props
}: TextProps & {
  value?: string | null;
  locale: Locale;
  children?: React.ReactNode;
}) {
  const translated = useDynamicText(value, locale);
  return <Text {...props}>{translated || children}</Text>;
}
export type DynamicTranslation = {
  text: string;
  status: 'same' | 'loading' | 'done' | 'failed';
  retry: () => void;
};
const strictPending = new Map<string, Promise<string>>();
function translateStrict(text: string, locale: Locale): Promise<string> {
  const key = stableKey(locale, text);
  const hit = cache.get(key);
  if (hit != null) return Promise.resolve(hit);
  const inFlight = strictPending.get(key);
  if (inFlight) return inFlight;
  const promise = requestTranslation(text, locale)
    .then((translated) => {
      cache.set(key, translated);
      return translated;
    })
    .finally(() => {
      strictPending.delete(key);
    });
  strictPending.set(key, promise);
  return promise;
}
export function useDynamicTranslation(
  value: string | undefined | null,
  locale: Locale,
): DynamicTranslation {
  const original = String(value || '');
  const [nonce, setNonce] = useState(0);
  const [state, setState] = useState<{
    text: string;
    status: DynamicTranslation['status'];
  }>({text: original, status: 'same'});
  useEffect(() => {
    let alive = true;
    const text = original.trim();
    if (!shouldTranslate(text, locale)) {
      setState({text: original, status: 'same'});
      return () => {
        alive = false;
      };
    }
    const hit = cache.get(stableKey(locale, text));
    if (hit != null) {
      setState({text: hit, status: 'done'});
      return () => {
        alive = false;
      };
    }
    setState({text: original, status: 'loading'});
    translateStrict(text, locale)
      .then((translated) => {
        if (alive) setState({text: translated, status: 'done'});
      })
      .catch(() => {
        if (alive) setState({text: original, status: 'failed'});
      });
    return () => {
      alive = false;
    };
  }, [original, locale, nonce]);
  return {...state, retry: () => setNonce((n) => n + 1)};
}
export function cachedDynamicTranslation(
  value: string | undefined | null,
  locale: Locale,
): string | undefined {
  const text = String(value || '').trim();
  return text ? cache.get(stableKey(locale, text)) : undefined;
}
