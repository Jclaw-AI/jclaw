import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {
  busyMessageKey,
  busySkippedNames,
  CALL_FAILURE_MIN_VISIBLE_MS,
  CALL_FAILURE_VISIBLE_MS,
  CALL_PRESENCE_HEARTBEAT_MS,
  callPresenceState,
  canAcceptRoutedCall,
  classifyCallStartFailure,
  readBusyNotice,
} from './callStartFailure.ts';
const read = (rel) => fs.readFileSync(new URL(rel, import.meta.url), 'utf8');
const shell = read('../../shell/DesktopShell.tsx');
const callView = read('./CallView.tsx');
test('busy_reason 映射到约定的主叫提示', () => {
  assert.equal(busyMessageKey('in_call'), 'call.busy');
  assert.equal(busyMessageKey('on_phone'), 'call.busy');
  assert.equal(busyMessageKey('in_meeting'), 'call.busyInMeeting');
  assert.equal(busyMessageKey('IN_MEETING'), 'call.busyInMeeting');
  assert.equal(busyMessageKey(''), 'call.busyGeneric');
  assert.equal(busyMessageKey(undefined), 'call.busyGeneric');
  assert.equal(busyMessageKey('something_new'), 'call.busyGeneric');
});
test('忙线响应字段缺失一律容忍(backend#1806 可能未部署)', () => {
  assert.deepEqual(readBusyNotice({ok: false, busy: true}), {
    busy: true,
    messageKey: 'call.busyGeneric',
    reason: '',
    skipped: [],
  });
  assert.deepEqual(readBusyNotice(null), {
    busy: false,
    messageKey: 'call.busyGeneric',
    reason: '',
    skipped: [],
  });
  const group = readBusyNotice({
    ok: true,
    token: 't',
    busy_participants: ['bob', 'Bob', '', {username: 'carol'}, null],
  });
  assert.equal(group.busy, false);
  assert.deepEqual(group.skipped, ['bob', 'carol']);
  assert.equal(
    readBusyNotice({ok: false, busy: true, busy_reason: 'in_meeting'}).messageKey,
    'call.busyInMeeting',
  );
});
test('群呼跳过成员折成简短名单', () => {
  assert.equal(busySkippedNames(['a', 'b']), 'a、b');
  assert.equal(
    busySkippedNames(['a', 'b', 'c', 'd', 'e'], (u) => u.toUpperCase()),
    'A、B、C +2',
  );
});
test('拨出失败分类：展示原因 + 决定是否 /end 补偿', () => {
  const busy = classifyCallStartFailure({
    payload: {ok: false, busy: true, busy_reason: 'on_phone'},
  });
  assert.equal(busy.kind, 'busy');
  assert.equal(busy.busy.messageKey, 'call.busy');
  assert.equal(classifyCallStartFailure({error: new TypeError('Failed to fetch')}).kind, 'network');
  assert.equal(
    classifyCallStartFailure({error: new Error('リクエストがタイムアウトしました')}).kind,
    'network',
  );
  const apiError = Object.assign(new Error('通话服务暂不可用'), {
    status: 503,
    payload: {error: 'x', call_session_id: 'cs-1', room: 'jclaw-r'},
  });
  const business = classifyCallStartFailure({error: apiError});
  assert.equal(business.kind, 'business');
  assert.equal(business.message, '通话服务暂不可用');
  assert.equal(business.callSessionId, 'cs-1');
  assert.equal(business.room, 'jclaw-r');
  const noToken = classifyCallStartFailure({
    payload: {ok: false, error: 'LiveKit 未配置', call_session_id: 'cs-2'},
  });
  assert.equal(noToken.kind, 'business');
  assert.equal(noToken.message, 'LiveKit 未配置');
  assert.equal(noToken.callSessionId, 'cs-2');
  const busy409 = Object.assign(new Error('接收人当前正忙'), {
    status: 409,
    payload: {busy: true, busy_reason: 'in_meeting'},
  });
  assert.equal(classifyCallStartFailure({error: busy409}).kind, 'busy');
});
test('失败面板至少停 2.5s；presence 心跳快于 20s 有效期；通话优先于会议', () => {
  assert.ok(CALL_FAILURE_MIN_VISIBLE_MS >= 2500);
  assert.ok(CALL_FAILURE_VISIBLE_MS >= CALL_FAILURE_MIN_VISIBLE_MS);
  assert.ok(CALL_PRESENCE_HEARTBEAT_MS <= 10000);
  assert.equal(callPresenceState(true, true), 'in_call');
  assert.equal(callPresenceState(false, true), 'in_meeting');
  assert.equal(callPresenceState(false, false), 'idle');
});
test('来电深链在通话中/拨号中绝不替换当前通话', () => {
  assert.equal(canAcceptRoutedCall({inCall: false, hasCallContext: false, starting: false}), true);
  assert.equal(canAcceptRoutedCall({inCall: true, hasCallContext: true, starting: false}), false);
  assert.equal(canAcceptRoutedCall({inCall: false, hasCallContext: true, starting: false}), false);
  assert.equal(canAcceptRoutedCall({inCall: false, hasCallContext: false, starting: true}), false);
});
test('LiveKit SDK 只从同目录的 livekit-client.js 加载，不走 CDN', () => {
  assert.match(callView, /LIVEKIT_CLIENT_ASSET = 'livekit-client\.js'/);
  assert.doesNotMatch(callView, /jsdelivr|unpkg|\/vendor\//);
});
test('新文案四语齐全', () => {
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(read(`../../i18n/locales/${loc}.json`));
    for (const key of [
      'call.busy',
      'call.busyInMeeting',
      'call.busyGeneric',
      'call.busySkipped',
      'call.redial',
      'call.startFailed',
      'call.networkError',
      'call.connectFailedMsg',
    ]) {
      assert.ok(String(dict[key] || '').trim(), `${loc} ${key}`);
    }
  }
});
