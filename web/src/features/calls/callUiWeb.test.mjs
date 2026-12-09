import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {
  callStartOutcome,
  callToneColor,
  connectFailReason,
  groupAudioDevices,
  incomingTitleFrame,
  serverEndReason,
  signalBarsColor,
  worstCallQuality,
} from './callUiWeb.ts';
import {colors} from '../../theme/tokens.ts';
const read = (rel) => fs.readFileSync(new URL(rel, import.meta.url), 'utf8');
const callView = read('./CallView.tsx');
const shell = read('../../shell/DesktopShell.tsx');
const incoming = read('./IncomingCallWatcher.tsx');
test('色调只由状态决定，映射到主题 token', () => {
  assert.equal(callToneColor('ok'), colors.green);
  assert.equal(callToneColor('pending'), colors.orange);
  assert.equal(callToneColor('danger'), colors.red);
  assert.equal(callToneColor('muted'), colors.muted);
  assert.equal(signalBarsColor(0), colors.red);
  assert.equal(signalBarsColor(1), colors.orange);
  assert.equal(signalBarsColor(3), colors.green);
  assert.ok(colors.surfaceCall);
});
test('群通话远端质量取最差', () => {
  assert.equal(worstCallQuality(['excellent', 'poor', 'good']), 'poor');
  assert.equal(worstCallQuality(['unknown', 'good']), 'good');
  assert.equal(worstCallQuality([]), 'unknown');
});
test('服务端终态 → 结束原因；没接通过的「结束」是未接听', () => {
  assert.equal(serverEndReason({kind: 'call-declined'}, true), 'declined');
  assert.equal(serverEndReason({kind: 'call-ended', reason: 'cancelled'}, false), 'cancelled');
  assert.equal(serverEndReason({status: 'missed'}, true), 'no_answer');
  assert.equal(serverEndReason({kind: 'call-ended', reason: 'hangup'}, true), 'peer_hangup');
  assert.equal(serverEndReason({kind: 'call-ended'}, false), 'no_answer');
});
test('拨出失败 / 建连异常 → 状态模型事件', () => {
  assert.deepEqual(
    callStartOutcome({
      kind: 'busy',
      message: '',
      callSessionId: '',
      room: '',
      busy: {busy: true, messageKey: 'call.busy', reason: 'on_phone', skipped: []},
    }),
    {type: 'end', reason: 'busy', busyReason: 'on_phone'},
  );
  assert.deepEqual(callStartOutcome({kind: 'network', message: '', callSessionId: '', room: ''}), {
    type: 'fail',
    reason: 'network',
  });
  assert.deepEqual(
    callStartOutcome({kind: 'business', message: 'x', callSessionId: '', room: ''}),
    {type: 'fail', reason: 'server'},
  );
  assert.equal(connectFailReason(new Error('x'), 'sdk'), 'sdk_load');
  assert.equal(
    connectFailReason(Object.assign(new Error('x'), {name: 'NotAllowedError'}), 'connect'),
    'permission',
  );
  assert.equal(connectFailReason(new Error('x'), 'connect'), 'network');
});
test('音频设备分组：去重、去 communications 别名、无标签兜底', () => {
  const grouped = groupAudioDevices(
    [
      {kind: 'audioinput', deviceId: 'default', label: 'Default'},
      {kind: 'audioinput', deviceId: 'communications', label: 'Comm'},
      {kind: 'audioinput', deviceId: 'mic-1', label: ''},
      {kind: 'audioinput', deviceId: 'mic-1', label: 'dup'},
      {kind: 'audiooutput', deviceId: 'spk-1', label: 'Speaker'},
      {kind: 'videoinput', deviceId: 'cam', label: 'Cam'},
    ],
    (index) => `#${index}`,
  );
  assert.deepEqual(
    grouped.inputs.map((d) => [d.deviceId, d.label]),
    [
      ['default', 'Default'],
      ['mic-1', '#2'],
    ],
  );
  assert.deepEqual(
    grouped.outputs.map((d) => d.deviceId),
    ['spk-1'],
  );
});
test('后台来电标题闪烁交替', () => {
  assert.equal(incomingTitleFrame(0, 'F', 'O'), 'F');
  assert.equal(incomingTitleFrame(1, 'F', 'O'), 'O');
});
test('CallView：订阅重连 / 质量 / 参与者事件，断线不再显示「已挂断」', () => {
  for (const event of [
    'Reconnecting',
    'SignalReconnecting',
    'Reconnected',
    'ConnectionQualityChanged',
    'ParticipantDisconnected',
    'ParticipantConnected',
    'Disconnected',
  ]) {
    assert.match(callView, new RegExp(`LK\\.RoomEvent\\.${event}\\b`), event);
  }
  const disconnected = callView.slice(
    callView.indexOf('LK.RoomEvent.Disconnected'),
    callView.indexOf('LK.RoomEvent.TrackSubscribed'),
  );
  assert.doesNotMatch(disconnected, /call\.ended|call\.hungUp|playEndTone/);
  assert.match(disconnected, /dispatchUi\(\{type: 'reconnecting'\}\)/);
  assert.match(callView, /dispatchUi\(\{type: 'tick'\}\)/);
  assert.match(callView, /setInterval\([\s\S]{0,400}?\}, 1000\)/);
  assert.match(callView, /type: 'peer_left'/);
});
test('DesktopShell：失败面板由状态模型 outcome 驱动；断线反复重连而不是直接收起', () => {
  assert.match(shell, /outcome: callFailure\.outcome/);
  assert.match(shell, /void resumeLostCall\(callCtx\.current\)/);
  assert.match(shell, /m\.reason === 'reconnect-timeout'/);
  assert.match(shell, /hangup\(serverEndReason\(/);
});
