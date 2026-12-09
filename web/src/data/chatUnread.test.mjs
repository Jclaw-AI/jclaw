import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import test from 'node:test';
import {
  beginChannelRead,
  resolveChannelReadTarget,
  settleChannelRead,
  shouldStartChannelRead,
} from './channelRead.ts';
import {nextRealtimeUnreadCount, visibleChannelUnreadTotal} from './chatUnread.ts';
test('visible total excludes unresolved direct-message channels and normalizes counts', () => {
  assert.equal(
    visibleChannelUnreadTotal([
      {type: 'D', unread: 9},
      {type: 'D', unread: -2, peerUsername: 'lisi'},
      {type: 'G', unread: 1.9},
    ]),
    1,
  );
});
test('distinct realtime posts created in the same millisecond each increment unread', () => {
  assert.equal(
    nextRealtimeUnreadCount({
      previousUnread: 3,
      previousLastPostAt: 1000,
      previousLastViewedAt: 900,
      incomingLastPostAt: 1000,
      shouldMarkRead: false,
      distinctRealtimeEvent: true,
    }),
    4,
  );
  assert.equal(
    nextRealtimeUnreadCount({
      previousUnread: 3,
      previousLastPostAt: 1000,
      previousLastViewedAt: 900,
      incomingLastPostAt: 1000,
      shouldMarkRead: false,
      distinctRealtimeEvent: false,
    }),
    3,
  );
});
test('ordinary direct messages keep their own read target and version changes with new data', () => {
  const first = resolveChannelReadTarget({id: 'dm-1', unread: 1, time: 100});
  const next = resolveChannelReadTarget({id: 'dm-1', unread: 1, time: 200});
  assert.equal(first?.channelId, 'dm-1');
  assert.notEqual(first?.signature, next?.signature);
  assert.equal(resolveChannelReadTarget({id: 'dm-1', unread: 0, time: 200}), undefined);
});
test('read reconciliation records only success and permits retry after failure', () => {
  const signature = 'dm-1:1:100';
  let state = {};
  assert.equal(shouldStartChannelRead(state, signature), true);
  state = beginChannelRead(state, signature);
  assert.equal(shouldStartChannelRead(state, signature), false);
  state = settleChannelRead(state, signature, false);
  assert.equal(state.succeeded, undefined);
  assert.equal(shouldStartChannelRead(state, signature), true);
  state = beginChannelRead(state, signature);
  state = settleChannelRead(state, signature, true);
  assert.equal(state.succeeded, signature);
  assert.equal(shouldStartChannelRead(state, signature), false);
  assert.equal(shouldStartChannelRead(state, 'dm-1:2:200'), true);
});
test('desktop and chat surfaces use visible totals and the channel read target', async () => {
  const [chatScreen, shell, chatData] = await Promise.all([
    readFile(new URL('../features/chat/ChatScreen.tsx', import.meta.url), 'utf8'),
    readFile(new URL('../shell/DesktopShell.tsx', import.meta.url), 'utf8'),
    readFile(new URL('./chat.ts', import.meta.url), 'utf8'),
  ]);
  assert.match(shell, /useChat\(!demo, me\)/);
  assert.match(chatScreen, /resolveChannelReadTarget\(curCh\)/);
  assert.match(chatScreen, /settleChannelRead\(readStateRef\.current, signature, true\)/);
  assert.match(chatScreen, /settleChannelRead\(readStateRef\.current, signature, false\)/);
  assert.doesNotMatch(chatScreen, /markedRef\.current = cur/);
  assert.match(chatData, /totalUnread: visibleChannelUnreadTotal\(mapped\)/);
  assert.match(chatData, /retry: 2/);
});
