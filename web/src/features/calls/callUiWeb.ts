import {colors} from '../../theme/tokens.ts';
import type {
  CallEndReason,
  CallFailReason,
  CallQuality,
  CallTone,
  CallUiEvent,
} from './callUiState.ts';
import type {CallStartFailure} from './callStartFailure.ts';
export function callToneColor(tone: CallTone): string {
  if (tone === 'ok') return colors.green;
  if (tone === 'pending') return colors.orange;
  if (tone === 'danger') return colors.red;
  return colors.muted;
}
const QUALITY_ORDER: CallQuality[] = ['lost', 'poor', 'good', 'excellent'];
export function worstCallQuality(values: Iterable<CallQuality>): CallQuality {
  let worst = -1;
  for (const value of values) {
    const rank = QUALITY_ORDER.indexOf(value);
    if (rank >= 0 && (worst < 0 || rank < worst)) worst = rank;
  }
  return worst < 0 ? 'unknown' : QUALITY_ORDER[worst];
}
export function signalBarsColor(bars: number): string {
  if (bars <= 0) return colors.red;
  if (bars === 1) return colors.orange;
  return colors.green;
}
export function serverEndReason(
  input: {
    kind?: string;
    reason?: string;
    status?: string;
  },
  answered: boolean,
): CallEndReason {
  const text = `${input.kind || ''} ${input.reason || ''} ${input.status || ''}`.toLowerCase();
  if (/declin|reject/.test(text)) return 'declined';
  if (/busy/.test(text)) return 'busy';
  if (/cancel/.test(text)) return 'cancelled';
  if (/miss|no_answer|unanswer|timeout|expired/.test(text)) return 'no_answer';
  return answered ? 'peer_hangup' : 'no_answer';
}
export type CallOutcomeEvent = Extract<
  CallUiEvent,
  | {
      type: 'end';
    }
  | {
      type: 'fail';
    }
>;
export function callStartOutcome(failure: CallStartFailure): CallOutcomeEvent {
  if (failure.kind === 'busy')
    return {type: 'end', reason: 'busy', busyReason: failure.busy?.reason || ''};
  if (failure.kind === 'network') return {type: 'fail', reason: 'network'};
  return {type: 'fail', reason: 'server'};
}
export function connectFailReason(error: unknown, stage: 'sdk' | 'connect'): CallFailReason {
  if (stage === 'sdk') return 'sdk_load';
  const name = String(
    (
      error as {
        name?: unknown;
      } | null
    )?.name || '',
  );
  if (name === 'NotAllowedError' || name === 'SecurityError') return 'permission';
  return 'network';
}
export function incomingTitleFrame(
  tick: number,
  flashTitle: string,
  originalTitle: string,
): string {
  return tick % 2 === 0 ? flashTitle : originalTitle;
}
export type CallAudioDevice = {
  deviceId: string;
  label: string;
  kind: 'audioinput' | 'audiooutput';
};
export function groupAudioDevices(
  devices: {
    deviceId?: string;
    label?: string;
    kind?: string;
  }[],
  unnamed: (index: number) => string,
): {
  inputs: CallAudioDevice[];
  outputs: CallAudioDevice[];
} {
  const inputs: CallAudioDevice[] = [];
  const outputs: CallAudioDevice[] = [];
  for (const device of devices) {
    const kind = device.kind;
    if (kind !== 'audioinput' && kind !== 'audiooutput') continue;
    const deviceId = String(device.deviceId || '');
    if (!deviceId || deviceId === 'communications') continue;
    const list = kind === 'audioinput' ? inputs : outputs;
    if (list.some((item) => item.deviceId === deviceId)) continue;
    list.push({
      deviceId,
      kind,
      label: String(device.label || '').trim() || unnamed(list.length + 1),
    });
  }
  return {inputs, outputs};
}
