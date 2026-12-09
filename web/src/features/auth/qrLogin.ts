import QRCode from 'qrcode';
import {apiUrl} from '../../shared/api/config';
import {
  applyRenewedSessionFromHeaders,
  cookieHeaderFromResponse,
  fetchWithTimeout,
  jsonBody,
  setSessionCookie,
} from '../../shared/api/http';
import {fetchSession, type SessionUser} from '../../shared/api/auth';
import {type QrChallengeStatus} from './qrLoginCore';
export {qrChallengeExpired, qrPollDelay} from './qrLoginCore';
export type {QrChallengeStatus} from './qrLoginCore';
export type QrChallenge = {
  challengeId: string;
  qrPayload: string;
  displayCode: string;
  status: QrChallengeStatus;
  expiresAt: string;
  approvedUser?: string;
};
function status(value: unknown): QrChallengeStatus {
  const normalized = String(value || 'PENDING').toUpperCase();
  return ['PENDING', 'SCANNED', 'APPROVED', 'CONSUMED', 'DENIED', 'CANCELLED', 'EXPIRED'].includes(
    normalized,
  )
    ? (normalized as QrChallengeStatus)
    : 'PENDING';
}
function adaptChallenge(payload: any, fallback?: Partial<QrChallenge>): QrChallenge {
  const approvedUser = payload?.approved_user;
  return {
    challengeId: String(payload?.challenge_id || fallback?.challengeId || ''),
    qrPayload: String(payload?.qr_payload || fallback?.qrPayload || ''),
    displayCode: String(payload?.display_code || fallback?.displayCode || ''),
    status: status(payload?.status || fallback?.status),
    expiresAt: String(payload?.expires_at || fallback?.expiresAt || ''),
    approvedUser:
      String(
        approvedUser?.display_name ||
          approvedUser?.username ||
          approvedUser ||
          fallback?.approvedUser ||
          '',
      ) || undefined,
  };
}
async function qrRequest(path: string, init?: RequestInit, timeout = 15000) {
  const response = await fetchWithTimeout(
    apiUrl(path),
    {
      credentials: 'include',
      headers: {
        Accept: 'application/json',
        ...(init?.body ? {'Content-Type': 'application/json'} : {}),
      },
      ...init,
    },
    timeout,
  );
  applyRenewedSessionFromHeaders(response.headers);
  const payload = await response.json().catch(() => ({}));
  return {response, payload};
}
export async function createQrChallenge(input: {deviceId: string; clientName: string}) {
  const {response, payload} = await qrRequest('/api/auth/qr/challenges', {
    method: 'POST',
    body: jsonBody({
      client_platform: 'web',
      device_id: input.deviceId,
      client_name: input.clientName,
    }),
  });
  if (!response.ok || payload?.error) throw new Error(payload?.error || `QR ${response.status}`);
  const challenge = adaptChallenge(payload);
  if (!challenge.challengeId || !challenge.qrPayload) throw new Error('Invalid QR challenge');
  return challenge;
}
export async function fetchQrChallengeStatus(challenge: QrChallenge) {
  const {response, payload} = await qrRequest(
    `/api/auth/qr/challenges/${encodeURIComponent(challenge.challengeId)}/status`,
  );
  if (response.status === 410) return {...challenge, status: 'EXPIRED' as const};
  if (!response.ok || payload?.error) throw new Error(payload?.error || `QR ${response.status}`);
  return adaptChallenge(payload, challenge);
}
export async function redeemQrChallenge(challengeId: string): Promise<{
  cookie: string;
  user: SessionUser;
}> {
  const {response, payload} = await qrRequest(
    `/api/auth/qr/challenges/${encodeURIComponent(challengeId)}/redeem`,
    {method: 'POST'},
  );
  if (!response.ok || payload?.error) {
    const error = new Error(payload?.error || `QR ${response.status}`) as Error & {
      status?: number;
    };
    error.status = response.status;
    throw error;
  }
  const cookie =
    String(payload?.session_cookie || payload?.sessionCookie || payload?.cookie || '').trim() ||
    cookieHeaderFromResponse(response.headers);
  if (cookie) setSessionCookie(cookie);
  const user = (await fetchSession()) || payload?.user;
  if (!user?.username) throw new Error('QR login did not create a session');
  return {cookie, user};
}
export async function cancelQrChallenge(challengeId: string) {
  if (!challengeId) return;
  await qrRequest(
    `/api/auth/qr/challenges/${encodeURIComponent(challengeId)}/cancel`,
    {method: 'POST'},
    5000,
  ).catch(() => undefined);
}
export function qrLoginDeviceId() {
  const key = 'jclaw.qr-login.device-id.v1';
  try {
    const existing = globalThis.localStorage?.getItem(key);
    if (existing) return existing;
    const created =
      globalThis.crypto?.randomUUID?.() ||
      `web-${Date.now()}-${Math.random().toString(36).slice(2)}`;
    globalThis.localStorage?.setItem(key, created);
    return created;
  } catch {
    return `web-${Date.now()}-${Math.random().toString(36).slice(2)}`;
  }
}
export async function qrPayloadDataUrl(payload: string) {
  return QRCode.toDataURL(payload, {
    errorCorrectionLevel: 'M',
    margin: 2,
    width: 264,
    color: {dark: '#101828', light: '#ffffff'},
  });
}
