export type IncomingCallsData =
  | {
      calls?: Record<string, unknown>[];
    }
  | undefined;
export function isIncomingCallGoneError(error: unknown): boolean {
  const payload = (
    error as
      | {
          payload?: unknown;
        }
      | null
      | undefined
  )?.payload;
  if (!payload || typeof payload !== 'object') return false;
  const body = payload as Record<string, unknown>;
  return body.expired === true || body.stale === true;
}
function sameCall(raw: Record<string, unknown>, callSessionId?: string, room?: string) {
  const session = String(raw?.call_session_id || '');
  const sameRoom = !!room && String(raw?.room || '') === room;
  if (callSessionId) return session ? session === callSessionId : sameRoom;
  return sameRoom;
}
export function removeIncomingCall(
  data: IncomingCallsData,
  callSessionId?: string,
  room?: string,
): IncomingCallsData {
  if (!data || !Array.isArray(data.calls) || (!callSessionId && !room)) return data;
  const calls = data.calls.filter((raw) => !sameCall(raw, callSessionId, room));
  return calls.length === data.calls.length ? data : {...data, calls};
}
export function incomingCallKey(raw: Record<string, unknown> | undefined) {
  return raw ? String(raw.call_session_id || raw.room || '') : '';
}
function expiresAtMs(raw: Record<string, unknown>) {
  const value = raw?.expires_at ?? raw?.expiresAt;
  if (!value) return Number.NaN;
  return Date.parse(String(value));
}
export function activeIncomingCalls(
  calls: Record<string, unknown>[],
  nowMs: number,
  locallyClosed?: ReadonlySet<string>,
) {
  return calls.filter((raw) => {
    const key = incomingCallKey(raw);
    if (key && locallyClosed?.has(key)) return false;
    const expires = expiresAtMs(raw);
    return !(Number.isFinite(expires) && expires <= nowMs);
  });
}
export function nextIncomingExpiryDelay(
  calls: Record<string, unknown>[],
  nowMs: number,
): number | null {
  let next: number | null = null;
  for (const raw of calls) {
    const expires = expiresAtMs(raw);
    if (!Number.isFinite(expires) || expires <= nowMs) continue;
    const delay = expires - nowMs;
    if (next === null || delay < next) next = delay;
  }
  return next;
}
export function isIncomingCallTerminalEvent(kind: string) {
  return (
    kind === 'call-ended' ||
    kind === 'call-declined' ||
    kind === 'call-cancel' ||
    kind === 'call-missed'
  );
}
export function callTerminalInvalidationKeys(event: {
  kind: string;
  call_session_id?: string;
  channel_id?: string;
}): unknown[][] {
  if (!isIncomingCallTerminalEvent(event.kind)) return [];
  const keys: unknown[][] = [];
  const sessionId = String(event.call_session_id || '').trim();
  const channelId = String(event.channel_id || '').trim();
  if (sessionId) {
    keys.push(['chat-call-authoritative-status', sessionId]);
    keys.push(['chat-call-record-detail', sessionId]);
  }
  if (channelId) keys.push(['chat-msgs', channelId]);
  return keys;
}
