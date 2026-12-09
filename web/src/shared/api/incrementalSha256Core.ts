export const CHAT_ATTACHMENT_HASH_CHUNK_BYTES = 4 * 1024 * 1024;
export function buildHashByteRanges(
  totalBytes: number,
  chunkBytes = CHAT_ATTACHMENT_HASH_CHUNK_BYTES,
) {
  const total = Math.max(0, Math.floor(Number(totalBytes) || 0));
  const chunk = Math.max(1, Math.floor(Number(chunkBytes) || CHAT_ATTACHMENT_HASH_CHUNK_BYTES));
  const ranges: Array<{
    start: number;
    end: number;
  }> = [];
  for (let start = 0; start < total; start += chunk)
    ranges.push({start, end: Math.min(total, start + chunk)});
  return ranges;
}
