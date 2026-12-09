export function calculateAudioRms(input: Float32Array): number {
  if (!input.length) return 0;
  let sum = 0;
  for (const sample of input) sum += sample * sample;
  return Math.sqrt(sum / input.length);
}
export const REALTIME_TOKEN_TIMEOUT_MS = 5000;
export const REALTIME_SOCKET_TIMEOUT_MS = 5000;
export const REALTIME_MAX_ATTEMPTS = 3;
export function realtimeRetryDelayMs(attempt: number): number {
  return Math.min(4000, 500 * 2 ** Math.max(0, Math.floor(attempt)));
}
function finiteTimestamp(value: unknown): number | undefined {
  if (value === null || value === undefined || typeof value === 'boolean') return undefined;
  if (typeof value === 'string' && !value.trim()) return undefined;
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : undefined;
}
function utcTimestamp(value: unknown): number | undefined {
  const parsed = Date.parse(String(value || ''));
  return Number.isFinite(parsed) ? parsed : undefined;
}
export function callCaptionTimelineMs(message: Record<string, unknown>): number {
  return (
    finiteTimestamp(message.call_offset_ms) ??
    utcTimestamp(message.captured_at) ??
    finiteTimestamp(message.start_ms) ??
    0
  );
}
export function callCaptionOffsetMs(message: Record<string, unknown>): number {
  return finiteTimestamp(message.call_offset_ms) ?? finiteTimestamp(message.start_ms) ?? 0;
}
export function callCaptionSequence(message: Record<string, unknown>): number {
  return finiteTimestamp(message.sequence) ?? 0;
}
export function downsampleFloat32ToInt16Pcm(
  input: Float32Array,
  inputSampleRate: number,
  outputSampleRate = 16000,
): ArrayBuffer {
  const sourceRate = Number(inputSampleRate || outputSampleRate);
  if (!input.length || !sourceRate) return new ArrayBuffer(0);
  const ratio = sourceRate / outputSampleRate;
  const output = new Int16Array(Math.max(1, Math.floor(input.length / ratio)));
  let offset = 0;
  for (let i = 0; i < output.length; i += 1) {
    const nextOffset = Math.min(input.length, Math.round((i + 1) * ratio));
    let sum = 0;
    let count = 0;
    for (; offset < nextOffset; offset += 1) {
      sum += input[offset];
      count += 1;
    }
    const sample = Math.max(-1, Math.min(1, count ? sum / count : 0));
    output[i] = sample < 0 ? sample * 0x8000 : sample * 0x7fff;
  }
  return output.buffer;
}
export function formatCallOffset(startMs: number): string {
  const totalSeconds = Math.max(0, Math.floor(Number(startMs || 0) / 1000));
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const mmss = `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`;
  return hours > 0 ? `${String(hours).padStart(2, '0')}:${mmss}` : mmss;
}
export type ParsedCallTranscriptLine = {
  speaker: string;
  at: string;
  text: string;
};
export function parseCallTranscriptString(raw: string): ParsedCallTranscriptLine[] {
  return raw
    .split(/\n+/)
    .map((line) => {
      const text = line.trim();
      if (!text) return null;
      const match = /^(?:(\d{2}:\d{2}(?::\d{2})?)\s+)?([^:：]{1,40})[:：]\s*(.+)$/.exec(text);
      return match
        ? {speaker: match[2].trim(), at: match[1] || '', text: match[3].trim()}
        : {speaker: '', at: '', text};
    })
    .filter((line): line is ParsedCallTranscriptLine => line !== null);
}
export type RealtimeFrameAction = 'skip' | 'send-audio' | 'send-silence' | 'close';
export function realtimeFrameAction(input: {
  wsOpen: boolean;
  micEnabled: boolean;
  bufferedAmount: number;
  maxBufferedBytes: number;
}): RealtimeFrameAction {
  if (!input.wsOpen) return 'skip';
  if (input.bufferedAmount > input.maxBufferedBytes) return 'close';
  return input.micEnabled ? 'send-audio' : 'send-silence';
}
export function shouldRebindMicSource(
  current:
    | {
        readyState?: string;
      }
    | null
    | undefined,
  next:
    | {
        readyState?: string;
      }
    | null
    | undefined,
): boolean {
  if (!next || next.readyState === 'ended') return false;
  return !current || current !== next || current.readyState === 'ended';
}
export function audioContextNeedsResume(state: string | undefined): boolean {
  return state === 'suspended' || state === 'interrupted';
}
