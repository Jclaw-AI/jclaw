import assert from 'node:assert/strict';
import test from 'node:test';
import {mineRoute} from './mineNavigation.ts';
test('mine shortcuts resolve to personal business surfaces', () => {
  assert.deepEqual(mineRoute('tasks'), {nav: 'workdesk', personalPlan: true});
  assert.deepEqual(mineRoute('plan'), {nav: 'workdesk', personalPlan: true});
  assert.deepEqual(mineRoute('uploads'), {nav: 'library', libraryQuick: 'mine'});
});
test('feedback shortcut stays on the mine page and opens the feedback panel', () => {
  assert.deepEqual(mineRoute('feedback'), {nav: 'mine', feedback: true});
});
