import assert from 'node:assert/strict';
import test from 'node:test';
import {mergeSentAttachments, toWireAttachments} from './chatOptimistic.ts';
const local = [
  {
    name: 'a.png',
    kind: 'image',
    url: '/u/a',
    thumbnailUrl: '/t/a',
    downloadUrl: '/d/a',
    mimeType: 'image/png',
  },
];
test('服务端没回 attachments 时保留本地乐观附件(核心回归)', () => {
  assert.deepEqual(mergeSentAttachments(undefined, local), toWireAttachments(local));
  assert.deepEqual(mergeSentAttachments(null, local), toWireAttachments(local));
});
test('服务端回了空数组也不能覆盖本地(等价于没回)', () => {
  assert.deepEqual(mergeSentAttachments([], local), toWireAttachments(local));
});
test('服务端回了附件就以服务端为准', () => {
  const fromServer = [{name: 'server.png', url: '/s/1'}];
  assert.deepEqual(mergeSentAttachments(fromServer, local), fromServer);
});
test('两边都没有则为 undefined(纯文字消息)', () => {
  assert.equal(mergeSentAttachments(undefined, undefined), undefined);
  assert.equal(mergeSentAttachments(undefined, []), undefined);
});
test('toWireAttachments 做 camelCase → snake_case 字段映射', () => {
  assert.deepEqual(toWireAttachments(local), [
    {
      name: 'a.png',
      kind: 'image',
      url: '/u/a',
      thumbnail_url: '/t/a',
      download_url: '/d/a',
      mime_type: 'image/png',
    },
  ]);
});
test('本地乐观附件保留 file_id 供上传缓存复用', () => {
  assert.deepEqual(
    toWireAttachments([
      {
        fileId: 'fil_local',
        name: 'report.pdf',
        kind: 'file',
        url: '/api/chat/files/fil_local',
      },
    ]),
    [
      {
        file_id: 'fil_local',
        name: 'report.pdf',
        kind: 'file',
        url: '/api/chat/files/fil_local',
        thumbnail_url: undefined,
        download_url: undefined,
        mime_type: undefined,
      },
    ],
  );
});
