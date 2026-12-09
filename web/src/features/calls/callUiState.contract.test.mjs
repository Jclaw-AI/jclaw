import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import fs from 'node:fs';
import test from 'node:test';
import {
  CALL_UI_I18N_KEYS,
  END_MIN_VISIBLE_MS,
  FAIL_VISIBLE_MS,
  PEER_UNSTABLE_MS,
  RECONNECT_FAIL_MS,
  callElapsedMs,
  callUiView,
  formatCallDuration,
  fromLiveKitQuality,
  initialCallUiState,
  qualityBars,
  reduceCallUi,
} from './callUiState.ts';
const CALL_UI_STATE_SHA256 = 'c4ae21ce8dfabf22a872692d62a5ab1087fe93fce6ca867545106c905d40e073';
const run = (events, start = initialCallUiState(0)) =>
  events.reduce((state, [event, at]) => reduceCallUi(state, event, at), start);
const connectedAt1s = () =>
  run([
    [{type: 'dial'}, 0],
    [{type: 'accept'}, 10],
    [{type: 'connected'}, 1000],
  ]);
test('重连 20 秒未恢复 → failed(network)，可重拨，面板停留 6 秒', () => {
  let s = reduceCallUi(connectedAt1s(), {type: 'reconnecting'}, 5000);
  assert.equal(s.phase, 'reconnecting');
  assert.equal(callUiView(s).bannerKey, 'call.banner.reconnecting');
  assert.equal(callUiView(s).tone, 'pending');
  assert.equal(callUiView(s).pulse, true);
  s = reduceCallUi(s, {type: 'tick'}, 5000 + RECONNECT_FAIL_MS - 1);
  assert.equal(s.phase, 'reconnecting', '不到 20 秒不判失败');
  s = reduceCallUi(s, {type: 'tick'}, 5000 + RECONNECT_FAIL_MS);
  assert.equal(s.phase, 'failed');
  assert.equal(s.failReason, 'network');
  const view = callUiView(s);
  assert.equal(view.labelKey, 'call.fail.network');
  assert.equal(view.tone, 'danger');
  assert.equal(view.canRedial, true);
  assert.equal(view.dismissAfter, s.since + FAIL_VISIBLE_MS);
  assert.equal(RECONNECT_FAIL_MS, 20000);
});
test('重连期间恢复 → 回到 connected', () => {
  const s = run(
    [
      [{type: 'reconnecting'}, 5000],
      [{type: 'reconnected'}, 9000],
    ],
    connectedAt1s(),
  );
  assert.equal(s.phase, 'connected');
  assert.equal(callUiView(s).bannerKey, '');
  assert.equal(callUiView(s).tone, 'ok');
});
test('1:1 对方掉线 15 秒内是「对方网络不稳」，之后才是 ended(peer_hangup)', () => {
  let s = reduceCallUi(connectedAt1s(), {type: 'peer_left'}, 3000);
  assert.equal(s.phase, 'peer_unstable');
  assert.equal(callUiView(s).labelKey, 'call.state.peerUnstable');
  assert.equal(callUiView(s).bannerKey, 'call.banner.peerUnstable');
  s = reduceCallUi(s, {type: 'tick'}, 3000 + PEER_UNSTABLE_MS - 1);
  assert.equal(s.phase, 'peer_unstable', '15 秒内不算挂断');
  const back = reduceCallUi(s, {type: 'peer_joined'}, 3000 + PEER_UNSTABLE_MS - 1);
  assert.equal(back.phase, 'connected');
  s = reduceCallUi(s, {type: 'tick'}, 3000 + PEER_UNSTABLE_MS);
  assert.equal(s.phase, 'ended');
  assert.equal(s.endReason, 'peer_hangup');
  assert.equal(callUiView(s).labelKey, 'call.end.peer_hangup');
  assert.equal(callUiView(s).tone, 'muted');
  assert.equal(callUiView(s).dismissAfter, s.since + END_MIN_VISIBLE_MS);
  assert.equal(PEER_UNSTABLE_MS, 15000);
});
test('计时从首次接通算起，重连 / 对方不稳期间不清零', () => {
  let s = connectedAt1s();
  assert.equal(s.connectedAt, 1000);
  s = run(
    [
      [{type: 'reconnecting'}, 5000],
      [{type: 'tick'}, 6000],
      [{type: 'reconnected'}, 8000],
      [{type: 'peer_left'}, 9000],
      [{type: 'peer_joined'}, 12000],
      [{type: 'connected'}, 12500],
    ],
    s,
  );
  assert.equal(s.connectedAt, 1000);
  assert.equal(callElapsedMs(s, 63000), 62000);
  assert.equal(formatCallDuration(callElapsedMs(s, 63000)), '01:02');
  assert.equal(formatCallDuration(3725000), '1:02:05');
  for (const phase of ['reconnecting', 'peer_unstable']) {
    const live = reduceCallUi(
      connectedAt1s(),
      {type: phase === 'reconnecting' ? 'reconnecting' : 'peer_left'},
      2000,
    );
    assert.equal(callUiView(live).showTimer, true, `${phase} 时计时继续显示`);
  }
  assert.equal(callElapsedMs(run([[{type: 'dial'}, 0]]), 5000), 0);
});
test('busy_reason 映射到对应文案；忙线可重拨，停留 2.5 秒', () => {
  const busy = (reason) =>
    callUiView(
      run([
        [{type: 'dial'}, 0],
        [{type: 'end', reason: 'busy', busyReason: reason}, 10],
      ]),
    );
  assert.equal(busy('in_call').labelKey, 'call.state.busyInCall');
  assert.equal(busy('in_meeting').labelKey, 'call.state.busyInMeeting');
  assert.equal(busy('on_phone').labelKey, 'call.state.busyOnPhone');
  assert.equal(busy('IN_MEETING').labelKey, 'call.state.busyInMeeting');
  assert.equal(busy('').labelKey, 'call.state.busy');
  assert.equal(busy(undefined).labelKey, 'call.state.busy');
  assert.equal(busy('something_new').labelKey, 'call.state.busy');
  assert.equal(busy('in_call').canRedial, true);
  assert.equal(busy('in_call').dismissAfter, 10 + FAIL_VISIBLE_MS);
  assert.ok(END_MIN_VISIBLE_MS >= 2500);
});
test('信号格取双方较差的一方；任一方未知用另一方；都未知不显示', () => {
  assert.equal(qualityBars('excellent', 'poor'), 1);
  assert.equal(qualityBars('good', 'excellent'), 2);
  assert.equal(qualityBars('lost', 'excellent'), 0);
  assert.equal(qualityBars('unknown', 'good'), 2);
  assert.equal(qualityBars('excellent', 'unknown'), 3);
  assert.equal(qualityBars('unknown', 'unknown'), -1);
  const s = run([[{type: 'quality', self: 'excellent', peer: 'poor'}, 1500]], connectedAt1s());
  assert.equal(callUiView(s).bars, 1);
  assert.equal(callUiView(reduceCallUi(s, {type: 'quality', peer: 'good'}, 1600)).bars, 2);
  assert.equal(
    callUiView(
      run([
        [{type: 'dial'}, 0],
        [{type: 'quality', self: 'good'}, 1],
      ]),
    ).bars,
    -1,
  );
  assert.equal(fromLiveKitQuality('excellent'), 'excellent');
  assert.equal(fromLiveKitQuality('Poor'), 'poor');
  assert.equal(fromLiveKitQuality(undefined), 'unknown');
});
test('状态色调：呼叫 / 接通中琥珀呼吸，接通绿，失败红，结束灰', () => {
  assert.deepEqual(
    [callUiView(run([[{type: 'dial'}, 0]])).tone, callUiView(run([[{type: 'dial'}, 0]])).pulse],
    ['pending', true],
  );
  assert.equal(
    callUiView(
      run([
        [{type: 'incoming'}, 0],
        [{type: 'accept'}, 1],
      ]),
    ).tone,
    'pending',
  );
  assert.equal(callUiView(connectedAt1s()).tone, 'ok');
  assert.equal(callUiView(connectedAt1s()).pulse, false);
  assert.equal(
    callUiView(run([[{type: 'fail', reason: 'server'}, 2]], connectedAt1s())).tone,
    'danger',
  );
  assert.equal(
    callUiView(run([[{type: 'end', reason: 'hangup'}, 2]], connectedAt1s())).tone,
    'muted',
  );
  assert.equal(
    callUiView(
      run([
        [{type: 'dial'}, 0],
        [{type: 'fail', reason: 'permission'}, 1],
      ]),
    ).canRedial,
    false,
  );
  const ended = run([[{type: 'end', reason: 'hangup'}, 2]], connectedAt1s());
  assert.equal(reduceCallUi(ended, {type: 'fail', reason: 'network'}, 3), ended);
});
test('CALL_UI_I18N_KEYS 四语齐全', () => {
  assert.ok(CALL_UI_I18N_KEYS.length >= 20);
  for (const loc of ['zh-CN', 'ja-JP', 'en-US', 'zh-TW']) {
    const dict = JSON.parse(
      fs.readFileSync(new URL(`../../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    for (const key of CALL_UI_I18N_KEYS) {
      assert.ok(String(dict[key] || '').trim(), `${loc} 缺 ${key}`);
    }
  }
});
