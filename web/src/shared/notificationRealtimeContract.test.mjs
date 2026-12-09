import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
const alerts = readFileSync(new URL('./messageAlerts.ts', import.meta.url), 'utf8');
const notifications = readFileSync(new URL('../data/more.ts', import.meta.url), 'utf8');
const chat = readFileSync(new URL('../data/chat.ts', import.meta.url), 'utf8');
const appRealtime = readFileSync(new URL('../data/appRealtime.ts', import.meta.url), 'utf8');
const desktopEventStream = readFileSync(
  new URL('./desktopEventStream.ts', import.meta.url),
  'utf8',
);
test('global desktop event stream refreshes notification queries', () => {
  assert.match(desktopEventStream, /new EventSource\(streamURL\(\)/);
  assert.doesNotMatch(alerts, /new EventSource\(/);
  assert.doesNotMatch(chat, /new EventSource\(/);
  assert.match(appRealtime, /subscribeDesktopEvent\('chat-message', onMessage\)/);
  assert.match(
    alerts,
    /subscribeDesktopEvent\('notification-feed-updated', refreshNotifications\)/,
  );
  assert.match(alerts, /queryClient\.invalidateQueries\(\{queryKey: \['notifications'\]\}\)/);
  assert.match(alerts, /subscribeDesktopEvent\('open', onStreamOpen\)/);
  assert.match(
    alerts,
    /if \(!connection \|\| !isFirstStreamConnection\(connection\)\) \{\s*refreshNotifications\(\);/,
  );
  assert.match(
    alerts,
    /synthetic = JSON\.parse\(event\?\.data \|\| '\{\}'\)\?\.synthetic === true/,
  );
});
