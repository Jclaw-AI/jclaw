import assert from 'node:assert/strict';
import test from 'node:test';
import {jstDayKey, millisecondsUntilNextJstDay} from './dayClock.ts';
test('JST day key changes at Tokyo midnight', () => {
  assert.equal(jstDayKey(Date.parse('2026-07-27T14:59:59.999Z')), '2026-07-27');
  assert.equal(jstDayKey(Date.parse('2026-07-27T15:00:00.000Z')), '2026-07-28');
});
test('next-day timer targets the next Tokyo midnight with a safety buffer', () => {
  const beforeMidnight = Date.UTC(2026, 6, 27, 14, 59, 59, 500);
  assert.equal(millisecondsUntilNextJstDay(beforeMidnight), 1500);
  const midnight = Date.UTC(2026, 6, 27, 15, 0, 0, 0);
  assert.equal(millisecondsUntilNextJstDay(midnight), 24 * 60 * 60 * 1000 + 1000);
});
