import assert from 'node:assert/strict';
import test from 'node:test';
import {localToday} from './meModel.ts';
test('localToday 按本地时区给 YYYY-MM-DD', () => {
  assert.equal(localToday(new Date(2026, 8, 5, 23, 59)), '2026-09-05');
});
