import {sha256} from '@noble/hashes/sha256';
import {buildHashByteRanges} from './incrementalSha256Core';
export {CHAT_ATTACHMENT_HASH_CHUNK_BYTES} from './incrementalSha256Core';
type HashProgress = {
  loaded: number;
  total: number;
};
type HashOptions = {
  signal?: AbortSignal;
  onProgress?: (progress: HashProgress) => void;
  workerUrl?: string;
};
function abortError() {
  return new DOMException('aborted', 'AbortError');
}
function throwIfAborted(signal?: AbortSignal) {
  if (signal?.aborted) throw abortError();
}
export async function hashBlobOnCurrentThread(
  blob: Blob,
  options: HashOptions = {},
): Promise<string> {
  const hasher = sha256.create();
  options.onProgress?.({loaded: 0, total: blob.size});
  for (const {start, end} of buildHashByteRanges(blob.size)) {
    throwIfAborted(options.signal);
    const chunk = await blob.slice(start, end).arrayBuffer();
    throwIfAborted(options.signal);
    hasher.update(new Uint8Array(chunk));
    options.onProgress?.({loaded: end, total: blob.size});
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
  }
  return hasher.digest().reduce((hex, value) => hex + value.toString(16).padStart(2, '0'), '');
}
async function hashBlobInWorker(blob: Blob, options: HashOptions): Promise<string> {
  const bundleUrl =
    typeof document === 'undefined'
      ? ''
      : Array.from(document.scripts)
          .map((script) => script.src)
          .find((src) => /\/bundle\.web\.js(?:\?|$)/.test(src)) || '';
  const workerUrl =
    options.workerUrl ||
    new URL('chat-attachment-hash.worker.js', bundleUrl || window.location.href).toString();
  const worker = new Worker(workerUrl);
  const ranges = buildHashByteRanges(blob.size);
  let rangeIndex = 0;
  let offset = 0;
  let settled = false;
  return new Promise<string>((resolve, reject) => {
    const cleanup = () => {
      options.signal?.removeEventListener('abort', abort);
      worker.terminate();
    };
    const finish = (callback: () => void) => {
      if (settled) return;
      settled = true;
      cleanup();
      callback();
    };
    const abort = () => finish(() => reject(abortError()));
    const sendNext = async () => {
      try {
        throwIfAborted(options.signal);
        if (rangeIndex >= ranges.length) {
          worker.postMessage({type: 'digest'});
          return;
        }
        const {start, end} = ranges[rangeIndex++];
        const chunk = await blob.slice(start, end).arrayBuffer();
        throwIfAborted(options.signal);
        offset = end;
        worker.postMessage({type: 'chunk', chunk}, [chunk]);
      } catch (error) {
        finish(() => reject(error));
      }
    };
    worker.onmessage = (event) => {
      if (event.data?.type === 'ready') {
        options.onProgress?.({loaded: 0, total: blob.size});
        void sendNext();
      } else if (event.data?.type === 'chunk') {
        options.onProgress?.({loaded: offset, total: blob.size});
        void sendNext();
      } else if (event.data?.type === 'digest') {
        finish(() => resolve(String(event.data.hash || '')));
      } else if (event.data?.type === 'error') {
        finish(() => reject(new Error(String(event.data.message || 'hash worker failed'))));
      }
    };
    worker.onerror = () => finish(() => reject(new Error('hash worker failed')));
    options.signal?.addEventListener('abort', abort, {once: true});
    if (options.signal?.aborted) abort();
  });
}
export async function hashBlobSha256(blob: Blob, options: HashOptions = {}): Promise<string> {
  throwIfAborted(options.signal);
  if (typeof window === 'undefined' || typeof Worker === 'undefined')
    return hashBlobOnCurrentThread(blob, options);
  try {
    return await hashBlobInWorker(blob, options);
  } catch (error) {
    if ((error as any)?.name === 'AbortError') throw error;
    return hashBlobOnCurrentThread(blob, options);
  }
}
