import assert from 'node:assert/strict';
import test from 'node:test';
import {
  getReadableActiveChatChannel,
  presenceStateForActivity,
  publishAppChatMessage,
  setActiveAppChatChannel,
  subscribeAppChatMessage,
} from './appRealtimeBus.ts';
test('publishes one application chat event to independent consumers', () => {
  const received = [];
  const offState = subscribeAppChatMessage((event) => received.push(`state:${event.data}`));
  const offNotice = subscribeAppChatMessage((event) => received.push(`notice:${event.data}`));
  publishAppChatMessage({data: 'p1'});
  assert.deepEqual(received, ['state:p1', 'notice:p1']);
  offState();
  offNotice();
});
test('a hidden tab never treats its selected conversation as read', () => {
  setActiveAppChatChannel('channel-1');
  assert.equal(getReadableActiveChatChannel(false), 'channel-1');
  assert.equal(getReadableActiveChatChannel(true), '');
  setActiveAppChatChannel();
});
test('presence changes only after five minutes of actual inactivity', () => {
  const start = 1000;
  assert.equal(presenceStateForActivity(start, start + 299999, 300000), 'online');
  assert.equal(presenceStateForActivity(start, start + 300000, 300000), 'away');
});
