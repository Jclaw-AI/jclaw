export type CallPhase =
  | 'idle'
  | 'dialing'
  | 'incoming'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'peer_unstable'
  | 'ended'
  | 'failed';
export type CallEndReason =
  'hangup' | 'peer_hangup' | 'declined' | 'no_answer' | 'busy' | 'cancelled';
export type CallFailReason = 'network' | 'server' | 'permission' | 'sdk_load' | 'unknown';
export type BusyReason = 'in_call' | 'in_meeting' | 'on_phone' | '';
export type CallQuality = 'excellent' | 'good' | 'poor' | 'lost' | 'unknown';
export type CallUiState = {
  phase: CallPhase;
  connectedAt: number;
  since: number;
  endReason?: CallEndReason;
  failReason?: CallFailReason;
  busyReason?: BusyReason;
  selfQuality: CallQuality;
  peerQuality: CallQuality;
};
export type CallUiEvent =
  | {
      type: 'dial';
    }
  | {
      type: 'incoming';
    }
  | {
      type: 'accept';
    }
  | {
      type: 'connected';
    }
  | {
      type: 'reconnecting';
    }
  | {
      type: 'reconnected';
    }
  | {
      type: 'peer_left';
    }
  | {
      type: 'peer_joined';
    }
  | {
      type: 'quality';
      self?: CallQuality;
      peer?: CallQuality;
    }
  | {
      type: 'end';
      reason: CallEndReason;
      busyReason?: string;
    }
  | {
      type: 'fail';
      reason: CallFailReason;
    }
  | {
      type: 'reset';
    }
  | {
      type: 'tick';
    };
export const RECONNECT_FAIL_MS = 20000;
export const PEER_UNSTABLE_MS = 15000;
export const END_MIN_VISIBLE_MS = 2500;
export const FAIL_VISIBLE_MS = 6000;
export function initialCallUiState(now: number): CallUiState {
  return {
    phase: 'idle',
    connectedAt: 0,
    since: now,
    selfQuality: 'unknown',
    peerQuality: 'unknown',
  };
}
function to(
  state: CallUiState,
  phase: CallPhase,
  now: number,
  patch: Partial<CallUiState> = {},
): CallUiState {
  return {...state, ...patch, phase, since: now};
}
export function normalizeBusyReason(value: unknown): BusyReason {
  const r = String(value ?? '')
    .trim()
    .toLowerCase();
  return r === 'in_call' || r === 'in_meeting' || r === 'on_phone' ? r : '';
}
function isLive(phase: CallPhase): boolean {
  return phase === 'connected' || phase === 'reconnecting' || phase === 'peer_unstable';
}
function isTerminal(phase: CallPhase): boolean {
  return phase === 'ended' || phase === 'failed';
}
export function reduceCallUi(state: CallUiState, event: CallUiEvent, now: number): CallUiState {
  switch (event.type) {
    case 'reset':
      return initialCallUiState(now);
    case 'dial':
      return to(initialCallUiState(now), 'dialing', now);
    case 'incoming':
      return isLive(state.phase) ? state : to(initialCallUiState(now), 'incoming', now);
    case 'accept':
      return state.phase === 'incoming' || state.phase === 'dialing'
        ? to(state, 'connecting', now)
        : state;
    case 'connected':
      if (isTerminal(state.phase)) return state;
      return to(state, 'connected', now, {connectedAt: state.connectedAt || now});
    case 'reconnecting':
      return isLive(state.phase) ? to(state, 'reconnecting', now) : state;
    case 'reconnected':
      return state.phase === 'reconnecting' ? to(state, 'connected', now) : state;
    case 'peer_left':
      return state.phase === 'connected' ? to(state, 'peer_unstable', now) : state;
    case 'peer_joined':
      return state.phase === 'peer_unstable' ? to(state, 'connected', now) : state;
    case 'quality':
      return {
        ...state,
        selfQuality: event.self ?? state.selfQuality,
        peerQuality: event.peer ?? state.peerQuality,
      };
    case 'end':
      if (isTerminal(state.phase)) return state;
      return to(state, 'ended', now, {
        endReason: event.reason,
        busyReason: event.reason === 'busy' ? normalizeBusyReason(event.busyReason) : undefined,
      });
    case 'fail':
      if (isTerminal(state.phase)) return state;
      return to(state, 'failed', now, {failReason: event.reason});
    case 'tick':
      if (state.phase === 'reconnecting' && now - state.since >= RECONNECT_FAIL_MS) {
        return to(state, 'failed', now, {failReason: 'network'});
      }
      if (state.phase === 'peer_unstable' && now - state.since >= PEER_UNSTABLE_MS) {
        return to(state, 'ended', now, {endReason: 'peer_hangup'});
      }
      return state;
  }
}
export type CallTone = 'ok' | 'pending' | 'danger' | 'muted';
export type CallUiView = {
  labelKey: string;
  tone: CallTone;
  pulse: boolean;
  showTimer: boolean;
  bannerKey: string;
  canRedial: boolean;
  dismissAfter: number;
  bars: number;
};
const QUALITY_RANK: Record<CallQuality, number> = {
  lost: 0,
  poor: 1,
  good: 2,
  excellent: 3,
  unknown: -1,
};
export function qualityBars(self: CallQuality, peer: CallQuality): number {
  const a = QUALITY_RANK[self] ?? -1;
  const b = QUALITY_RANK[peer] ?? -1;
  if (a < 0) return b;
  if (b < 0) return a;
  return Math.min(a, b);
}
export function busyLabelKey(reason: BusyReason | undefined): string {
  if (reason === 'in_meeting') return 'call.state.busyInMeeting';
  if (reason === 'on_phone') return 'call.state.busyOnPhone';
  if (reason === 'in_call') return 'call.state.busyInCall';
  return 'call.state.busy';
}
export function callUiView(state: CallUiState): CallUiView {
  const bars = isLive(state.phase) ? qualityBars(state.selfQuality, state.peerQuality) : -1;
  const base = {
    pulse: false,
    showTimer: false,
    bannerKey: '',
    canRedial: false,
    dismissAfter: 0,
    bars,
  };
  switch (state.phase) {
    case 'idle':
      return {...base, labelKey: '', tone: 'muted'};
    case 'dialing':
      return {...base, labelKey: 'call.state.dialing', tone: 'pending', pulse: true};
    case 'incoming':
      return {...base, labelKey: 'call.state.incoming', tone: 'pending', pulse: true};
    case 'connecting':
      return {...base, labelKey: 'call.state.connecting', tone: 'pending', pulse: true};
    case 'connected':
      return {...base, labelKey: 'call.state.connected', tone: 'ok', showTimer: true};
    case 'reconnecting':
      return {
        ...base,
        labelKey: 'call.state.reconnecting',
        tone: 'pending',
        pulse: true,
        showTimer: true,
        bannerKey: 'call.banner.reconnecting',
      };
    case 'peer_unstable':
      return {
        ...base,
        labelKey: 'call.state.peerUnstable',
        tone: 'pending',
        pulse: true,
        showTimer: true,
        bannerKey: 'call.banner.peerUnstable',
      };
    case 'ended': {
      const reason = state.endReason ?? 'hangup';
      const labelKey = reason === 'busy' ? busyLabelKey(state.busyReason) : `call.end.${reason}`;
      const canRedial = reason === 'busy' || reason === 'no_answer';
      return {
        ...base,
        labelKey,
        tone: 'muted',
        canRedial,
        dismissAfter: state.since + (canRedial ? FAIL_VISIBLE_MS : END_MIN_VISIBLE_MS),
      };
    }
    case 'failed':
      return {
        ...base,
        labelKey: `call.fail.${state.failReason ?? 'unknown'}`,
        tone: 'danger',
        canRedial: state.failReason !== 'permission',
        dismissAfter: state.since + FAIL_VISIBLE_MS,
      };
  }
}
export function formatCallDuration(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
}
export function callElapsedMs(state: CallUiState, now: number): number {
  return state.connectedAt > 0 ? now - state.connectedAt : 0;
}
export function fromLiveKitQuality(value: unknown): CallQuality {
  const v = String(value ?? '').toLowerCase();
  if (v === 'excellent' || v === 'good' || v === 'poor' || v === 'lost') return v;
  return 'unknown';
}
export const CALL_UI_I18N_KEYS: readonly string[] = [
  'call.state.dialing',
  'call.state.incoming',
  'call.state.connecting',
  'call.state.connected',
  'call.state.reconnecting',
  'call.state.peerUnstable',
  'call.state.busy',
  'call.state.busyInCall',
  'call.state.busyInMeeting',
  'call.state.busyOnPhone',
  'call.banner.reconnecting',
  'call.banner.peerUnstable',
  'call.end.hangup',
  'call.end.peer_hangup',
  'call.end.declined',
  'call.end.no_answer',
  'call.end.cancelled',
  'call.fail.network',
  'call.fail.server',
  'call.fail.permission',
  'call.fail.sdk_load',
  'call.fail.unknown',
];
