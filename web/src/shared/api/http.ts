import {splitApiError} from './apiErrorShape';
import {apiUrl} from './config';
import {Platform} from 'react-native';
import {t} from '../../i18n';
import {safeErrorText} from '../../data/friendlyError';
let sessionCookie = '';
const DEFAULT_FETCH_TIMEOUT_MS = 15000;
export class ApiError extends Error {
  status: number;
  payload: unknown;
  code: string;
  constructor(message: string, status: number, payload?: unknown, code = '') {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.payload = payload;
    this.code = code;
  }
}
type ReloginHandlerInput = {
  status: number;
  message: string;
  payload: unknown;
};
let reloginHandler: ((input: ReloginHandlerInput) => void) | null = null;
let sessionRenewalHandler: ((cookie: string) => void) | null = null;
export function setApiReloginHandler(handler: ((input: ReloginHandlerInput) => void) | null) {
  reloginHandler = handler;
}
export function setSessionRenewalHandler(handler: ((cookie: string) => void) | null) {
  sessionRenewalHandler = handler;
}
export function setSessionCookie(cookie: string) {
  sessionCookie = cookie;
}
export function getSessionCookie() {
  return sessionCookie;
}
export function clearSessionCookie() {
  sessionCookie = '';
}
export function sessionTokenFromCookie(cookie: string) {
  const pair =
    String(cookie || '')
      .trim()
      .split(';')[0] || '';
  const index = pair.indexOf('=');
  if (index < 0) return pair.trim();
  return pair.slice(index + 1).trim();
}
export function applySessionHeaders(headers: Headers, cookie = sessionCookie) {
  if (!cookie) return;
  if (Platform.OS !== 'ios') {
    headers.set('Cookie', cookie);
  }
  const token = sessionTokenFromCookie(cookie);
  if (token) headers.set('X-JClaw-Session', token);
}
export async function fetchWithTimeout(
  input: RequestInfo,
  init: RequestInit = {},
  timeoutMs = DEFAULT_FETCH_TIMEOUT_MS,
) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), timeoutMs);
  try {
    return await fetch(input, {
      ...init,
      signal: init.signal || controller.signal,
    });
  } catch (error: any) {
    if (error?.name === 'AbortError') {
      throw new Error(t('http.timeout'));
    }
    throw error;
  } finally {
    clearTimeout(timeout);
  }
}
export async function apiJson<T>(
  pathname: string,
  init: RequestInit = {},
  timeoutMs = DEFAULT_FETCH_TIMEOUT_MS,
): Promise<T> {
  const headers = new Headers(init.headers || {});
  applySessionHeaders(headers);
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  headers.set('Accept', 'application/json');
  const response = await fetchWithTimeout(
    apiUrl(pathname),
    {
      ...init,
      headers,
      credentials: 'include',
    },
    timeoutMs,
  );
  applyRenewedSessionFromHeaders(response.headers);
  const text = await response.text();
  let payload: any = null;
  if (text) {
    try {
      payload = JSON.parse(text);
    } catch {
      payload = text;
    }
  }
  if (response.status === 401 || payload?.need_relogin === true) {
    const split = splitApiError(payload);
    const message = String(
      split.message || (response.status === 401 ? t('http.sessionExpired') : t('http.needRelogin')),
    );
    reloginHandler?.({
      status: response.status,
      message,
      payload,
    });
    throw new ApiError(message, response.status, payload, split.code);
  }
  if (!response.ok || payload?.error) {
    const split = splitApiError(payload);
    const raw = split.message || `JClaw API ${response.status}`;
    const message = safeErrorText(raw, t, `api ${response.status} ${pathname}`);
    throw new ApiError(message, response.status, payload, split.code);
  }
  return payload as T;
}
export function jsonBody(value: unknown) {
  return JSON.stringify(value ?? {});
}
export function cookieHeaderFromResponse(headers: Headers) {
  const renewed = renewedSessionCookieFromHeaders(headers);
  const raw = headers.get('set-cookie') || '';
  if (!raw) return renewed;
  const cookies = raw
    .split(/,(?=\s*[A-Za-z0-9_]+=)/)
    .map((part) => part.trim().split(';')[0])
    .filter(Boolean);
  if (renewed) {
    return [renewed, ...cookies.filter((cookie) => !/^jclaw_admin=/i.test(cookie))].join('; ');
  }
  return cookies.join('; ');
}
export function renewedSessionCookieFromHeaders(headers: Headers) {
  return String(
    headers.get('x-jclaw-session-cookie') || headers.get('X-JClaw-Session-Cookie') || '',
  ).trim();
}
export function applyRenewedSessionFromHeaders(headers: Headers) {
  const renewed = renewedSessionCookieFromHeaders(headers);
  if (!renewed) return '';
  setSessionCookie(renewed);
  sessionRenewalHandler?.(renewed);
  return renewed;
}
