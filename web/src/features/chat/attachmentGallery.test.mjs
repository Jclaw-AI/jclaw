import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import test from 'node:test';
import {attachmentGalleryKey, stepGalleryIndex} from './attachmentGalleryCore.ts';
test('uses stable identities and clamps keyboard navigation bounds', () => {
  const items = [{fileId: 'one'}, {fileId: 'two'}];
  assert.equal(attachmentGalleryKey(items[1]), 'two');
  assert.equal(stepGalleryIndex(0, items.length, -1), 0);
  assert.equal(stepGalleryIndex(0, items.length, 1), 1);
  assert.equal(stepGalleryIndex(1, items.length, 1), 1);
});
