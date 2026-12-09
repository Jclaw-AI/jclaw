import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
const callView = fs.readFileSync(new URL('./CallView.tsx', import.meta.url), 'utf8');
test('all web LiveKit connections require TURN relay transport', () => {
  assert.match(callView, /const LIVEKIT_CONNECT_OPTIONS = \{[\s\S]*?iceTransportPolicy: 'relay'/);
  assert.match(
    callView,
    /room\.connect\(url, token, \{rtcConfig:\{iceTransportPolicy:'relay'\}\}\)/,
  );
  assert.match(callView, /room\.connect\(url, token, LIVEKIT_CONNECT_OPTIONS\)/);
});
