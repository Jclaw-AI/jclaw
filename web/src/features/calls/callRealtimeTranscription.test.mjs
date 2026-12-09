import assert from 'node:assert/strict';
import test from 'node:test';
import {
  callCaptionOffsetMs,
  callCaptionSequence,
  callCaptionTimelineMs,
  calculateAudioRms,
  downsampleFloat32ToInt16Pcm,
  formatCallOffset,
  parseCallTranscriptString,
  realtimeRetryDelayMs,
} from './callRealtimeTranscription.ts';
test('formats call-relative timestamps', () => {
  assert.equal(formatCallOffset(12999), '00:12');
  assert.equal(formatCallOffset(65000), '01:05');
  assert.equal(formatCallOffset(3661000), '01:01:01');
});
test('parses timestamped per-speaker transcript lines', () => {
  assert.deepEqual(
    parseCallTranscriptString(
      [
        '00:12 张三：上午先处理合同。',
        '00:15 李四：好的，我来确认客户。',
        'aki: legacy format',
      ].join('\n'),
    ),
    [
      {at: '00:12', speaker: '张三', text: '上午先处理合同。'},
      {at: '00:15', speaker: '李四', text: '好的，我来确认客户。'},
      {at: '', speaker: 'aki', text: 'legacy format'},
    ],
  );
});
test('downsamples browser audio to signed 16 kHz PCM', () => {
  const source = new Float32Array(48000).fill(0.5);
  const pcm = new Int16Array(downsampleFloat32ToInt16Pcm(source, 48000));
  assert.equal(pcm.length, 16000);
  assert.ok(pcm.every((sample) => sample === 16383));
  assert.equal(calculateAudioRms(source), 0.5);
});
test('uses the shared call offset and sequence for cross-speaker ordering', () => {
  const modern = {
    call_offset_ms: 12345,
    captured_at: '2026-08-22T10:00:01.123456789Z',
    start_ms: 999,
    sequence: 7,
  };
  assert.equal(callCaptionTimelineMs(modern), 12345);
  assert.equal(callCaptionOffsetMs(modern), 12345);
  assert.equal(callCaptionSequence(modern), 7);
});
test('falls back through captured_at and legacy start_ms', () => {
  assert.equal(
    callCaptionTimelineMs({captured_at: '2026-08-22T10:00:01.123456789Z', start_ms: 999}),
    Date.parse('2026-08-22T10:00:01.123456789Z'),
  );
  assert.equal(callCaptionTimelineMs({start_ms: 999}), 999);
  assert.equal(callCaptionOffsetMs({start_ms: 999}), 999);
  assert.equal(callCaptionTimelineMs({call_offset_ms: null, captured_at: '', start_ms: 999}), 999);
  assert.equal(callCaptionOffsetMs({call_offset_ms: '', start_ms: 999}), 999);
});
test('realtime reconnect backoff is bounded and exponential', () => {
  assert.deepEqual([0, 1, 2, 3, 8].map(realtimeRetryDelayMs), [500, 1000, 2000, 4000, 4000]);
});
import {
  audioContextNeedsResume,
  realtimeFrameAction,
  shouldRebindMicSource,
} from './callRealtimeTranscription.ts';
import {readFileSync} from 'node:fs';
const MAX = 512 * 1024;
test('★开麦+WS 通：安静帧也照发（服务端按样本数打 call_offset，丢帧会让字幕时间戳落后）', () => {
  assert.equal(
    realtimeFrameAction({wsOpen: true, micEnabled: true, bufferedAmount: 0, maxBufferedBytes: MAX}),
    'send-audio',
  );
});
test('关麦发全零帧，保持服务端音频时钟与墙钟对齐', () => {
  assert.equal(
    realtimeFrameAction({
      wsOpen: true,
      micEnabled: false,
      bufferedAmount: 0,
      maxBufferedBytes: MAX,
    }),
    'send-silence',
  );
});
test('WS 未开不发；背压超限关 WS 交给重连', () => {
  assert.equal(
    realtimeFrameAction({
      wsOpen: false,
      micEnabled: true,
      bufferedAmount: 0,
      maxBufferedBytes: MAX,
    }),
    'skip',
  );
  assert.equal(
    realtimeFrameAction({
      wsOpen: false,
      micEnabled: false,
      bufferedAmount: MAX * 2,
      maxBufferedBytes: MAX,
    }),
    'skip',
  );
  assert.equal(
    realtimeFrameAction({
      wsOpen: true,
      micEnabled: true,
      bufferedAmount: MAX + 1,
      maxBufferedBytes: MAX,
    }),
    'close',
  );
  assert.equal(
    realtimeFrameAction({
      wsOpen: true,
      micEnabled: true,
      bufferedAmount: MAX,
      maxBufferedBytes: MAX,
    }),
    'send-audio',
  );
});
test('麦克风轨换了/原轨 ended → 重建 source；新轨无效则不动', () => {
  const live = {readyState: 'live'};
  const other = {readyState: 'live'};
  const ended = {readyState: 'ended'};
  assert.equal(shouldRebindMicSource(live, live), false);
  assert.equal(shouldRebindMicSource(live, other), true);
  assert.equal(shouldRebindMicSource(ended, other), true);
  assert.equal(shouldRebindMicSource(ended, ended), false);
  assert.equal(shouldRebindMicSource(live, null), false);
  assert.equal(shouldRebindMicSource(null, live), true);
});
test('Safari 挂起/打断的 AudioContext 要 resume，closed/running 不动', () => {
  assert.equal(audioContextNeedsResume('suspended'), true);
  assert.equal(audioContextNeedsResume('interrupted'), true);
  assert.equal(audioContextNeedsResume('running'), false);
  assert.equal(audioContextNeedsResume('closed'), false);
});
