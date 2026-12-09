import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
const read = (relative) => readFileSync(new URL(relative, import.meta.url), 'utf8');
const coordinator = read('./appRealtime.ts');
const shell = read('../shell/DesktopShell.tsx');
const chatScreen = read('../features/chat/ChatScreen.tsx');
const alerts = read('../shared/messageAlerts.ts');
const more = read('./more.ts');
const presence = read('../shared/presence.ts');
const authProvider = read('../features/auth/AuthProvider.tsx');
test('chat and presence subscriptions stay mounted at the application shell', () => {
  assert.match(shell, /useAppRealtime\(!demo && !!me, me\)/);
  assert.match(coordinator, /subscribeDesktopEvent\('chat-message', onMessage\)/);
  assert.match(coordinator, /subscribeDesktopEvent\('presence.changed', onPresence\)/);
  assert.doesNotMatch(chatScreen, /subscribeDesktopEvent\('chat-message'/);
  assert.doesNotMatch(alerts, /subscribeDesktopEvent\('chat-message'/);
  assert.doesNotMatch(more, /subscribeDesktopEvent\('chat-message'/);
});
test('secondary consumers use the reduced application event without opening another stream listener', () => {
  assert.match(alerts, /subscribeAppChatMessage\(onMsg\)/);
  assert.match(coordinator, /publishAppChatMessage\(event\)/);
});
test('the open conversation is reported as the active realtime channel', () => {
  assert.match(chatScreen, /setActiveAppChatChannel\(cur\)/);
});
test('reconnect snapshots reapply realtime changes that raced startup fetches', () => {
  assert.match(coordinator, /latestChannelPatchRef/);
  assert.match(coordinator, /latestPresenceRef/);
  assert.match(coordinator, /fetchPresenceSnapshot[\s\S]*latestPresenceRef/);
  assert.match(coordinator, /queryFn: listChannels[\s\S]*latestChannelPatchRef/);
});
test('a replay gap performs bounded authoritative reconciliation', () => {
  assert.match(coordinator, /subscribeDesktopEvent\('ready', onReady\)/);
  assert.match(coordinator, /subscribeDesktopEvent\('replay-complete', onReplayComplete\)/);
  assert.match(coordinator, /reduceReplaySignal\(replayState, 'ready'/);
  assert.match(coordinator, /reduceReplaySignal\(replayState, 'replay-complete'/);
  assert.match(
    coordinator,
    /forceCurrentMessages \|\| numberField\(item\?\.last_post_at\) > latestCachedAt/,
  );
  assert.doesNotMatch(coordinator, /for \(const item of Array\.isArray\(data\?\.channels\)/);
});
test('content-free reconcile refreshes only channels and the current conversation', () => {
  assert.match(coordinator, /subscribeDesktopEvent\('chat-reconcile', onChatReconcile\)/);
  assert.match(coordinator, /catchUp\(true, false\)/);
});
