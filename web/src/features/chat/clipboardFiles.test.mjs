import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import {
  createRecentClipboardFileFilter,
  dragHasFiles,
  filesFromClipboardEvent,
  filesFromDropEvent,
} from './clipboardFiles.ts';
const chatScreenSource = fs.readFileSync(new URL('./ChatScreen.tsx', import.meta.url), 'utf8');
function fakeFile(name, size, type = 'application/octet-stream', lastModified = 1) {
  return {name, size, type, lastModified};
}
test('extracts copied files from clipboardData.files', () => {
  const image = fakeFile('screenshot.png', 1024, 'image/png');
  const pdf = fakeFile('spec.pdf', 2048, 'application/pdf');
  assert.deepEqual(filesFromClipboardEvent({clipboardData: {files: [image, pdf]}}), [image, pdf]);
});
test('extracts screenshot files from clipboardData.items', () => {
  const image = fakeFile('image.png', 512, 'image/png');
  assert.deepEqual(
    filesFromClipboardEvent({
      clipboardData: {
        items: [
          {kind: 'string', getAsFile: () => fakeFile('ignored.txt', 3, 'text/plain')},
          {kind: 'file', getAsFile: () => image},
        ],
      },
    }),
    [image],
  );
});
test('supports react-native-web nativeEvent clipboard data and deduplicates files', () => {
  const doc = fakeFile(
    'notes.docx',
    4096,
    'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    2,
  );
  assert.deepEqual(
    filesFromClipboardEvent({
      nativeEvent: {
        clipboardData: {
          files: [doc],
          items: [{kind: 'file', getAsFile: () => doc}],
        },
      },
    }),
    [doc],
  );
});
test('ignores empty or non-file clipboard items', () => {
  assert.deepEqual(
    filesFromClipboardEvent({
      clipboardData: {
        files: [],
        items: [
          {kind: 'string', getAsFile: () => null},
          {kind: 'file', getAsFile: () => null},
          {kind: 'file'},
        ],
      },
    }),
    [],
  );
});
test('chat file paste has exactly one upload entry point', () => {
  assert.equal((chatScreenSource.match(/addEventListener\('paste'/g) || []).length, 1);
  assert.doesNotMatch(chatScreenSource, /\{onPaste\}/);
});
test('deduplicates equivalent files delivered by consecutive paste events', () => {
  const filter = createRecentClipboardFileFilter(750);
  const first = fakeFile('screenshot.png', 1024, 'image/png', 9);
  const equivalent = fakeFile('screenshot.png', 1024, 'image/png', 9);
  assert.deepEqual(filter([first], 1000), [first]);
  assert.deepEqual(filter([equivalent], 1100), []);
  assert.deepEqual(filter([equivalent], 1800), [equivalent]);
});
test('does not collapse different files from the same paste', () => {
  const filter = createRecentClipboardFileFilter();
  const first = fakeFile('one.pdf', 100);
  const second = fakeFile('two.pdf', 100);
  assert.deepEqual(filter([first, second], 1000), [first, second]);
});
test('dragHasFiles 认 types 含 Files(dragover 阶段拿不到 files)', () => {
  assert.equal(dragHasFiles({dataTransfer: {types: ['Files'], files: []}}), true);
  assert.equal(dragHasFiles({nativeEvent: {dataTransfer: {types: ['Files'], files: []}}}), true);
});
test('dragHasFiles 对纯文本拖拽返回 false(不接管,否则会挡住正常的文字拖动)', () => {
  assert.equal(dragHasFiles({dataTransfer: {types: ['text/plain'], files: []}}), false);
  assert.equal(dragHasFiles({}), false);
});
test('dragHasFiles 退化认 files(某些浏览器 types 缺失)', () => {
  assert.equal(dragHasFiles({dataTransfer: {files: [fakeFile('a.pdf', 1)]}}), true);
});
test('filesFromDropEvent 取到全部拖入文件并去重', () => {
  const a = fakeFile('a.pdf', 10, 'application/pdf');
  const b = fakeFile('b.png', 20, 'image/png');
  assert.deepEqual(
    filesFromDropEvent({
      dataTransfer: {files: [a, b], items: [{kind: 'file', getAsFile: () => a}]},
    }),
    [a, b],
  );
});
test('filesFromDropEvent 无 dataTransfer 时返回空数组', () => {
  assert.deepEqual(filesFromDropEvent({}), []);
  assert.deepEqual(filesFromDropEvent(null), []);
});
