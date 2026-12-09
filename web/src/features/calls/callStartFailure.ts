export const CALL_FAILURE_MIN_VISIBLE_MS = 2500;
export const CALL_FAILURE_VISIBLE_MS = Math.max(CALL_FAILURE_MIN_VISIBLE_MS, 6000);
export const CALL_NOTICE_VISIBLE_MS = 6000;
export type BusyNotice = {
  busy: boolean;
  messageKey: string;
  reason: string;
  skipped: string[];
};
export function busyMessageKey(reason: unknown): string {
  const r = String(reason || '')
    .trim()
    .toLowerCase();
  if (r === 'in_call' || r === 'on_phone') return 'call.busy';
  if (r === 'in_meeting') return 'call.busyInMeeting';
  return 'call.busyGeneric';
}
function usernameList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of value) {
    const raw =
      item && typeof item === 'object' ? (item as Record<string, unknown>).username : item;
    const name = String(raw ?? '').trim();
    const key = name.toLowerCase();
    if (!name || seen.has(key)) continue;
    seen.add(key);
    out.push(name);
  }
  return out;
}
export function readBusyNotice(payload: unknown): BusyNotice {
  const p = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
  const reason = String(p.busy_reason || '').trim();
  return {
    busy: p.busy === true,
    messageKey: busyMessageKey(reason),
    reason,
    skipped: usernameList(p.busy_participants),
  };
}
export function busySkippedNames(
  skipped: string[],
  displayName: (username: string) => string = (u) => u,
  max = 3,
): string {
  const names = skipped.map((u) => displayName(u) || u);
  if (names.length <= max) return names.join('、');
  return `${names.slice(0, max).join('、')} +${names.length - max}`;
}
export type CallStartFailure = {
  kind: 'busy' | 'network' | 'business';
  message: string;
  callSessionId: string;
  room: string;
  busy?: BusyNotice;
};
export function classifyCallStartFailure(input: {
  payload?: unknown;
  error?: unknown;
}): CallStartFailure {
  const err = (input.error && typeof input.error === 'object' ? input.error : {}) as Record<
    string,
    any
  >;
  const raw = input.payload ?? err.payload;
  const p = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
  const callSessionId = String(p.call_session_id || '').trim();
  const room = String(p.room || '').trim();
  const busy = readBusyNotice(p);
  if (busy.busy) return {kind: 'busy', message: '', callSessionId, room, busy};
  if (input.error !== undefined) {
    const status = Number(err.status);
    if (!(status > 0)) return {kind: 'network', message: '', callSessionId, room};
  }
  const message = String(
    (input.error !== undefined ? err.message : '') || p.error || p.message || '',
  ).trim();
  return {kind: 'business', message, callSessionId, room};
}
export type CallPresenceState = 'in_call' | 'in_meeting' | 'idle';
export const CALL_PRESENCE_HEARTBEAT_MS = 10000;
export function callPresenceState(inCall: boolean, inMeeting: boolean): CallPresenceState {
  if (inCall) return 'in_call';
  if (inMeeting) return 'in_meeting';
  return 'idle';
}
export function canAcceptRoutedCall(state: {
  inCall: boolean;
  hasCallContext: boolean;
  starting: boolean;
}): boolean {
  return !state.inCall && !state.hasCallContext && !state.starting;
}
