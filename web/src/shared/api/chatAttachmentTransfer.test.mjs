import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import test from 'node:test';
import {
  CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES,
  chatAttachmentReadUrl,
  chatAttachmentThumbnailUrl,
  createTransferProgressSampler,
  formatTransferBytes,
  formatTransferEta,
  shouldAutoDownloadChatAttachment,
  shouldQueueChatAttachmentPrefetch,
  stableChatAttachmentCacheKey,
} from './chatAttachmentTransferCore.ts';
import {
  assembleOrderedBlobs,
  buildByteRanges,
  CHAT_MULTIPART_UPLOAD_MIN_BYTES,
  CHAT_TRANSFER_PARALLELISM,
  CHAT_TRANSFER_PART_BYTES,
  mapConcurrent,
  parseContentRangeTotal,
  retryTransferPart,
  shouldUseMultipartChatUpload,
} from './chatAttachmentTransferParallel.ts';
import {buildHashByteRanges, CHAT_ATTACHMENT_HASH_CHUNK_BYTES} from './incrementalSha256Core.ts';
test('large-file SHA-256 uses bounded slices instead of one whole-file allocation', () => {
  assert.deepEqual(buildHashByteRanges(CHAT_ATTACHMENT_HASH_CHUNK_BYTES * 2 + 37), [
    {start: 0, end: CHAT_ATTACHMENT_HASH_CHUNK_BYTES},
    {start: CHAT_ATTACHMENT_HASH_CHUNK_BYTES, end: CHAT_ATTACHMENT_HASH_CHUNK_BYTES * 2},
    {start: CHAT_ATTACHMENT_HASH_CHUNK_BYTES * 2, end: CHAT_ATTACHMENT_HASH_CHUNK_BYTES * 2 + 37},
  ]);
  assert.deepEqual(buildHashByteRanges(0), []);
});
test('incremental hasher exposes progress, cancellation, and worker transfer', async () => {
  const incremental = await readFile(new URL('./incrementalSha256.ts', import.meta.url), 'utf8');
  assert.match(incremental, /options\.onProgress\?\.\(\{loaded: 0, total: blob\.size\}\)/);
  assert.match(incremental, /throwIfAborted\(options\.signal\)/);
  assert.match(incremental, /worker\.postMessage\(\{type: 'chunk', chunk\}, \[chunk\]\)/);
  assert.match(incremental, /blob\.slice\(start, end\)\.arrayBuffer\(\)/);
  assert.doesNotMatch(incremental, /blob\.arrayBuffer\(\)/);
});
test('parallel transfer policy uses 20 MiB threshold and ordered 8 MiB ranges', () => {
  assert.equal(CHAT_MULTIPART_UPLOAD_MIN_BYTES, 20 * 1024 * 1024);
  assert.equal(CHAT_TRANSFER_PART_BYTES, 8 * 1024 * 1024);
  assert.equal(CHAT_TRANSFER_PARALLELISM, 3);
  assert.equal(shouldUseMultipartChatUpload(CHAT_MULTIPART_UPLOAD_MIN_BYTES - 1), false);
  assert.equal(shouldUseMultipartChatUpload(CHAT_MULTIPART_UPLOAD_MIN_BYTES), true);
  assert.deepEqual(buildByteRanges(20 * 1024 * 1024), [
    {index: 0, start: 0, end: 8 * 1024 * 1024 - 1, size: 8 * 1024 * 1024},
    {index: 1, start: 8 * 1024 * 1024, end: 16 * 1024 * 1024 - 1, size: 8 * 1024 * 1024},
    {index: 2, start: 16 * 1024 * 1024, end: 20 * 1024 * 1024 - 1, size: 4 * 1024 * 1024},
  ]);
  assert.equal(parseContentRangeTotal('bytes 0-0/20971520'), 20 * 1024 * 1024);
  assert.equal(parseContentRangeTotal('invalid'), 0);
});
test('parallel worker caps concurrency while preserving result order', async () => {
  let active = 0;
  let peak = 0;
  const result = await mapConcurrent([4, 3, 2, 1], 3, async (value) => {
    active += 1;
    peak = Math.max(peak, active);
    await new Promise((resolve) => setTimeout(resolve, value));
    active -= 1;
    return value * 10;
  });
  assert.deepEqual(result, [40, 30, 20, 10]);
  assert.equal(peak, 3);
  const blob = assembleOrderedBlobs(
    result.map((value) => new Blob([String(value)])),
    'text/plain',
  );
  assert.equal(await blob.text(), '40302010');
  assert.equal(blob.type, 'text/plain');
});
test('part retry succeeds transient errors and stops after configured attempts', async () => {
  let attempts = 0;
  const result = await retryTransferPart(
    async () => {
      attempts += 1;
      if (attempts < 3) throw new Error('transient');
      return 'ok';
    },
    {attempts: 3, delay: async () => undefined},
  );
  assert.equal(result, 'ok');
  assert.equal(attempts, 3);
  await assert.rejects(
    () =>
      retryTransferPart(
        async () => {
          throw new Error('persistent');
        },
        {
          attempts: 2,
          delay: async () => undefined,
        },
      ),
    /persistent/,
  );
});
test('auto-download policy includes files through 50 MiB only', () => {
  assert.equal(shouldAutoDownloadChatAttachment(1), true);
  assert.equal(shouldAutoDownloadChatAttachment(CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES), true);
  assert.equal(
    shouldAutoDownloadChatAttachment(CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES + 1),
    false,
  );
  assert.equal(shouldAutoDownloadChatAttachment(0), false);
  assert.equal(shouldAutoDownloadChatAttachment(undefined), false);
});
test('prefetch queues unknown sizes for a governed authorization probe', () => {
  assert.equal(shouldQueueChatAttachmentPrefetch(undefined), true);
  assert.equal(shouldQueueChatAttachmentPrefetch(0), true);
  assert.equal(shouldQueueChatAttachmentPrefetch(CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES), true);
  assert.equal(
    shouldQueueChatAttachmentPrefetch(CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES + 1),
    false,
  );
});
test('historical attachments without legacy URLs use the governed chat file route', () => {
  assert.equal(chatAttachmentReadUrl('fil_history'), '/api/chat/files/fil_history');
  assert.equal(chatAttachmentReadUrl('fil/a b'), '/api/chat/files/fil%2Fa%20b');
  assert.equal(chatAttachmentReadUrl(''), '');
});
test('video thumbnails derive the governed lightweight variant from immutable file ids', () => {
  assert.equal(chatAttachmentThumbnailUrl('fil_history'), '/api/chat/files/fil_history/thumbnail');
  assert.equal(chatAttachmentThumbnailUrl('legacy id'), '/api/chat/files/legacy%20id/thumbnail');
  assert.equal(
    chatAttachmentThumbnailUrl('fil_history', '/custom/poster.jpg'),
    '/custom/poster.jpg',
  );
  assert.equal(chatAttachmentThumbnailUrl(''), '');
});
test('transfer progress exposes percent, speed, and remaining time', () => {
  const sample = createTransferProgressSampler(1000);
  const baseline = sample(0, 4096, 1000);
  assert.equal(baseline.bytesPerSecond, 0);
  const first = sample(1024, 4096, 2000);
  assert.equal(first.percent, 25);
  assert.equal(first.bytesPerSecond, 1024);
  assert.equal(first.etaSeconds, 3);
  const second = sample(2048, 4096, 3000);
  assert.equal(second.percent, 50);
  assert.equal(Math.round(second.bytesPerSecond), 1024);
  assert.equal(Math.round(second.etaSeconds || 0), 2);
});
test('transfer progress does not present an initial buffer burst as network speed', () => {
  const sample = createTransferProgressSampler(1000);
  const buffered = sample(5 * 1024 * 1024, 30 * 1024 * 1024, 1100);
  assert.equal(buffered.bytesPerSecond, 0);
  assert.equal(buffered.etaSeconds, undefined);
  const tooSoon = sample(5.5 * 1024 * 1024, 30 * 1024 * 1024, 1700);
  assert.equal(tooSoon.bytesPerSecond, 0);
  const measured = sample(6 * 1024 * 1024, 30 * 1024 * 1024, 2100);
  assert.equal(Math.round(measured.bytesPerSecond), 1 * 1024 * 1024);
});
test('stable cache key ignores expiring download query strings', () => {
  const first = stableChatAttachmentCacheKey({
    userScope: 'ZhangSan',
    fileId: 'fil_123',
    hash: 'abc',
    url: 'https://oss/a?Expires=1',
  });
  const second = stableChatAttachmentCacheKey({
    userScope: 'zhangsan',
    fileId: 'fil_123',
    hash: 'new-server-hash',
    url: 'https://oss/a?Expires=999',
  });
  assert.equal(first, 'zhangsan:fil_123:original');
  assert.equal(second, first);
  assert.notEqual(
    first,
    stableChatAttachmentCacheKey({
      userScope: 'zhangsan',
      fileId: 'fil_123',
      variant: 'thumbnail',
      url: '/thumb',
    }),
  );
  assert.notEqual(
    first,
    stableChatAttachmentCacheKey({userScope: 'lisi', fileId: 'fil_123', url: '/file'}),
  );
});
test('human readable transfer details stay compact', () => {
  assert.equal(formatTransferBytes(0), '0 B');
  assert.equal(formatTransferBytes(1048576), '1.0 MB');
  assert.equal(formatTransferEta(65), '1m 5s');
});
