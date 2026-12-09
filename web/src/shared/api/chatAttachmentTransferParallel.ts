import type {TransferProgress} from './chatAttachmentTransferCore';
export const CHAT_MULTIPART_UPLOAD_MIN_BYTES = 20 * 1024 * 1024;
export const CHAT_TRANSFER_PART_BYTES = 8 * 1024 * 1024;
export const CHAT_TRANSFER_PARALLELISM = 3;
export const CHAT_TRANSFER_PART_ATTEMPTS = 3;
export type ByteRange = {
  index: number;
  start: number;
  end: number;
  size: number;
};
export function shouldUseMultipartChatUpload(sizeBytes: unknown): boolean {
  const size = Number(sizeBytes);
  return Number.isFinite(size) && size >= CHAT_MULTIPART_UPLOAD_MIN_BYTES;
}
export function buildByteRanges(total: number, partSize = CHAT_TRANSFER_PART_BYTES): ByteRange[] {
  const safeTotal = Math.max(0, Math.floor(Number(total) || 0));
  const safePartSize = Math.max(1, Math.floor(Number(partSize) || CHAT_TRANSFER_PART_BYTES));
  const ranges: ByteRange[] = [];
  for (let start = 0, index = 0; start < safeTotal; start += safePartSize, index += 1) {
    const end = Math.min(safeTotal - 1, start + safePartSize - 1);
    ranges.push({index, start, end, size: end - start + 1});
  }
  return ranges;
}
export async function mapConcurrent<T, R>(
  items: readonly T[],
  concurrency: number,
  worker: (item: T, index: number) => Promise<R>,
): Promise<R[]> {
  const results = new Array<R>(items.length);
  let cursor = 0;
  const count = Math.min(items.length, Math.max(1, Math.floor(concurrency) || 1));
  await Promise.all(
    Array.from({length: count}, async () => {
      while (cursor < items.length) {
        const index = cursor;
        cursor += 1;
        results[index] = await worker(items[index], index);
      }
    }),
  );
  return results;
}
export async function retryTransferPart<T>(
  operation: (attempt: number) => Promise<T>,
  options: {
    attempts?: number;
    signal?: AbortSignal;
    delay?: (attempt: number) => Promise<void>;
  } = {},
): Promise<T> {
  const attempts = Math.max(1, Math.floor(options.attempts || CHAT_TRANSFER_PART_ATTEMPTS));
  let lastError: unknown;
  for (let attempt = 1; attempt <= attempts; attempt += 1) {
    if (options.signal?.aborted) throw new DOMException('aborted', 'AbortError');
    try {
      return await operation(attempt);
    } catch (error) {
      lastError = error;
      if (options.signal?.aborted || (error as any)?.name === 'AbortError' || attempt >= attempts)
        throw error;
      if (options.delay) await options.delay(attempt);
    }
  }
  throw lastError;
}
export function createParallelProgress(
  total: number,
  onProgress?: (progress: TransferProgress) => void,
) {
  const loadedByPart = new Map<number, number>();
  const startedAt = Date.now();
  let lastLoaded = 0;
  let lastAt = startedAt;
  let smoothedSpeed = 0;
  return (partIndex: number, loaded: number) => {
    loadedByPart.set(partIndex, Math.max(0, loaded));
    const aggregate = Array.from(loadedByPart.values()).reduce((sum, value) => sum + value, 0);
    const now = Date.now();
    const elapsed = Math.max(1, now - lastAt);
    if (elapsed >= 500) {
      const current = (Math.max(0, aggregate - lastLoaded) * 1000) / elapsed;
      smoothedSpeed = smoothedSpeed > 0 ? smoothedSpeed * 0.65 + current * 0.35 : current;
      lastLoaded = aggregate;
      lastAt = now;
    }
    const safeTotal = Math.max(0, total);
    const percent = safeTotal > 0 ? Math.min(100, (aggregate / safeTotal) * 100) : undefined;
    onProgress?.({
      loaded: aggregate,
      total: safeTotal,
      percent,
      bytesPerSecond: smoothedSpeed,
      etaSeconds:
        smoothedSpeed > 0 && safeTotal > aggregate
          ? (safeTotal - aggregate) / smoothedSpeed
          : undefined,
    });
  };
}
export function parseContentRangeTotal(value: string | null): number {
  const match = /^bytes\s+\d+-\d+\/(\d+)$/i.exec(String(value || '').trim());
  return match ? Math.max(0, Number(match[1]) || 0) : 0;
}
export function assembleOrderedBlobs(parts: readonly Blob[], contentType: string): Blob {
  return new Blob(Array.from(parts), {type: contentType || 'application/octet-stream'});
}
