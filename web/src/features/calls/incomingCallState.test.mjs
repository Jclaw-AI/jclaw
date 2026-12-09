import assert from 'node:assert/strict';
import test from 'node:test';
import {
  activeIncomingCalls,
  isIncomingCallGoneError,
  isIncomingCallTerminalEvent,
  nextIncomingExpiryDelay,
  removeIncomingCall,
} from './incomingCallState.ts';
test('expired / stale payloads mean the call is gone, not a network failure', () => {
  assert.equal(
    isIncomingCallGoneError({payload: {error: 'call expired or already ended', expired: true}}),
    true,
  );
  assert.equal(
    isIncomingCallGoneError({payload: {error: 'call expired or already ended', stale: true}}),
    true,
  );
  assert.equal(isIncomingCallGoneError({payload: {error: 'boom'}}), false);
  assert.equal(isIncomingCallGoneError(new TypeError('Failed to fetch')), false);
  assert.equal(isIncomingCallGoneError(undefined), false);
});
test('removes only the matching call from the incoming-calls cache', () => {
  const data = {
    calls: [
      {call_session_id: 'a', room: 'ra'},
      {call_session_id: 'b', room: 'rb'},
    ],
  };
  assert.deepEqual(
    removeIncomingCall(data, 'a').calls.map((c) => c.call_session_id),
    ['b'],
  );
  assert.deepEqual(
    removeIncomingCall(data, undefined, 'rb').calls.map((c) => c.call_session_id),
    ['a'],
  );
  assert.equal(removeIncomingCall(data, 'zzz'), data);
  assert.equal(removeIncomingCall(undefined, 'a'), undefined);
  assert.equal(removeIncomingCall(data), data);
});
test('local expiry hides calls whose expires_at has passed', () => {
  const now = Date.parse('2026-10-31T10:00:30+09:00');
  const calls = [
    {call_session_id: 'old', expires_at: '2026-10-31T01:00:00Z'},
    {call_session_id: 'live', expires_at: '2026-10-31T01:00:45Z'},
    {call_session_id: 'no-expiry'},
  ];
  assert.deepEqual(
    activeIncomingCalls(calls, now).map((c) => c.call_session_id),
    ['live', 'no-expiry'],
  );
  assert.deepEqual(
    activeIncomingCalls(calls, now, new Set(['live'])).map((c) => c.call_session_id),
    ['no-expiry'],
  );
  assert.equal(nextIncomingExpiryDelay(calls, now), 15000);
  assert.equal(nextIncomingExpiryDelay([{call_session_id: 'x'}], now), null);
});
test('terminal call control events close the incoming card', () => {
  for (const kind of ['call-ended', 'call-declined', 'call-cancel', 'call-missed'])
    assert.equal(isIncomingCallTerminalEvent(kind), true);
  for (const kind of ['incoming-call', 'call-answered', 'ready'])
    assert.equal(isIncomingCallTerminalEvent(kind), false);
});
import {callTerminalInvalidationKeys} from './incomingCallState.ts';
test('★终止事件要刷新通话卡片的权威状态、详情与该频道消息', () => {
  for (const kind of ['call-ended', 'call-declined', 'call-cancel', 'call-missed']) {
    assert.deepEqual(
      callTerminalInvalidationKeys({kind, call_session_id: 'cs1', channel_id: 'ch1'}),
      [
        ['chat-call-authoritative-status', 'cs1'],
        ['chat-call-record-detail', 'cs1'],
        ['chat-msgs', 'ch1'],
      ],
    );
  }
});
test('非终止事件/缺字段时不乱刷', () => {
  assert.deepEqual(
    callTerminalInvalidationKeys({
      kind: 'incoming-call',
      call_session_id: 'cs1',
      channel_id: 'ch1',
    }),
    [],
  );
  assert.deepEqual(
    callTerminalInvalidationKeys({
      kind: 'call-answered',
      call_session_id: 'cs1',
      channel_id: 'ch1',
    }),
    [],
  );
  assert.deepEqual(
    callTerminalInvalidationKeys({kind: 'call-declined', call_session_id: '', channel_id: 'ch1'}),
    [['chat-msgs', 'ch1']],
  );
  assert.deepEqual(callTerminalInvalidationKeys({kind: 'call-declined'}), []);
});
