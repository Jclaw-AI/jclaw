import assert from 'node:assert/strict';
import test from 'node:test';
import {reduceReplaySignal} from './replayReconcile.ts';
test('ready records replay state without reconciling before replay', () => {
  const result = reduceReplaySignal({replayGap: false}, 'ready', {replay_gap: true});
  assert.deepEqual(result, {
    state: {replayGap: true},
    reconcile: false,
    forceCurrentMessages: false,
  });
});
test('replay-complete reconciles once and carries replay-gap intent', () => {
  const result = reduceReplaySignal({replayGap: true}, 'replay-complete');
  assert.deepEqual(result, {
    state: {replayGap: false},
    reconcile: true,
    forceCurrentMessages: true,
  });
});
