import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {jstDayKey, jstDayRangeMillis, jstStartOfTodayMillis} from './chatSearchJst.ts';
import {resolveSearchFocus} from './searchFocus.ts';
const root = {id: 'bjjgacwax3gdfruz4wigkw87bw'};
const reply = {id: 'e8oizygnzjbuddgyq541iunbcw', rootId: root.id};
const target = {id: 'n7mbc44pntftdqk7b1hkwrctqc', rootId: root.id};
const plain = {id: 'jn6tumfb4bbidysc1yey7xuhjc'};
test('search focus resolves main-list rows, hidden thread replies and missing posts', () => {
  const posts = [plain, root, reply, target];
  const main = new Set([plain.id, root.id]);
  assert.deepEqual(resolveSearchFocus(posts, main, plain.id), {status: 'main', anchorId: plain.id});
  assert.deepEqual(resolveSearchFocus(posts, main, target.id), {
    status: 'thread',
    anchorId: root.id,
    threadRootId: root.id,
  });
  assert.deepEqual(resolveSearchFocus([plain], new Set([plain.id]), target.id), {
    status: 'load',
    loadId: target.id,
  });
  assert.deepEqual(resolveSearchFocus([plain, target], new Set([plain.id]), target.id), {
    status: 'load',
    loadId: root.id,
  });
});
test('ChatScreen highlights the rendered anchor', () => {
  const source = fs.readFileSync(new URL('./ChatScreen.tsx', import.meta.url), 'utf8');
  assert.match(source, /resolveSearchFocus\(posts, mainPostIds, searchTarget\.postId\)/);
  assert.match(
    source,
    /style=\{searchAnchorId === p\.id \? styles\.searchTargetMessage : undefined\}/,
  );
  assert.match(source, /nativeID=\{`chat-msg-\$\{p\.id\}`\}/);
  assert.match(source, /const offset = measureMessageOffset\(anchorId\);/);
});
test('JST company day is independent of the browser time zone', () => {
  const range = jstDayRangeMillis('2026-08-13');
  assert.equal(range.from, Date.parse('2026-08-13T00:00:00+09:00'));
  assert.equal(range.to, Date.parse('2026-08-14T00:00:00+09:00') - 1);
  assert.equal(jstDayRangeMillis(''), null);
  assert.equal(jstDayKey(Date.parse('2026-08-13T23:30:00+08:00')), '2026-08-14');
  assert.equal(
    jstStartOfTodayMillis(Date.parse('2026-08-13T08:30:00+08:00')),
    Date.parse('2026-08-13T00:00:00+09:00'),
  );
});
