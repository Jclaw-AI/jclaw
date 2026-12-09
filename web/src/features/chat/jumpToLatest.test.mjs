import assert from 'node:assert/strict';
import test from 'node:test';
import {
  bottomGap,
  countUnseenTail,
  formatJumpBadge,
  isFarFromBottom,
  shouldShowJumpToLatest,
} from './jumpToLatest.ts';
const items = [
  {id: 'm1', me: false},
  {id: 'm2', me: true},
  {id: 'm3', me: false},
  {id: 'm4', me: false},
];
const isOwn = (item) => item.me;
test('far means more than ~one screen above the bottom', () => {
  assert.equal(isFarFromBottom({offset: 0, contentHeight: 600, viewportHeight: 600}), false);
  assert.equal(isFarFromBottom({offset: 0, contentHeight: 1000, viewportHeight: 600}), false);
  assert.equal(isFarFromBottom({offset: 0, contentHeight: 1100, viewportHeight: 600}), true);
  assert.equal(isFarFromBottom({offset: 2000, contentHeight: 2600, viewportHeight: 600}), false);
  assert.equal(bottomGap({offset: 100, contentHeight: 1000, viewportHeight: 600}), 300);
});
test('short viewports still need at least the minimum gap', () => {
  assert.equal(isFarFromBottom({offset: 0, contentHeight: 350, viewportHeight: 200}), false);
  assert.equal(isFarFromBottom({offset: 0, contentHeight: 420, viewportHeight: 200}), true);
});
test('unlaid-out viewport never counts as far', () => {
  assert.equal(isFarFromBottom({offset: 0, contentHeight: 5000, viewportHeight: 0}), false);
});
test("pending counts only other people's messages after the last seen one", () => {
  assert.equal(countUnseenTail(items, 'm1', isOwn), 2);
  assert.equal(countUnseenTail(items, 'm3', isOwn), 1);
  assert.equal(countUnseenTail(items, 'm4', isOwn), 0);
  assert.equal(countUnseenTail(items, '', isOwn), 0);
  assert.equal(countUnseenTail(items, 'gone', isOwn), 0);
  assert.equal(countUnseenTail([], 'm1', isOwn), 0);
});
test('button shows when far, or when new messages arrived while away from the bottom', () => {
  assert.equal(shouldShowJumpToLatest({far: false, near: true, pending: 0}), false);
  assert.equal(shouldShowJumpToLatest({far: true, near: false, pending: 0}), true);
  assert.equal(shouldShowJumpToLatest({far: false, near: false, pending: 2}), true);
  assert.equal(shouldShowJumpToLatest({far: false, near: false, pending: 0}), false);
  assert.equal(shouldShowJumpToLatest({far: false, near: true, pending: 3}), false);
});
test('badge caps at 99+', () => {
  assert.equal(formatJumpBadge(2), '2');
  assert.equal(formatJumpBadge(99), '99');
  assert.equal(formatJumpBadge(150), '99+');
  assert.equal(formatJumpBadge(-1), '0');
});
