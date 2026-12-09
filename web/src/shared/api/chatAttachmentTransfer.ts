import {apiUrl} from './config';
import {ApiError, apiJson, applyRenewedSessionFromHeaders, applySessionHeaders} from './http';
import {
  CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES,
  chatAttachmentReadUrl,
  createTransferProgressSampler,
  shouldQueueChatAttachmentPrefetch,
  stableChatAttachmentCacheKey,
  type ChatAttachmentCacheIdentity,
  type TransferProgress,
} from './chatAttachmentTransferCore';
import {
  assembleOrderedBlobs,
  buildByteRanges,
  CHAT_TRANSFER_PARALLELISM,
  CHAT_TRANSFER_PART_ATTEMPTS,
  CHAT_TRANSFER_PART_BYTES,
  createParallelProgress,
  mapConcurrent,
  parseContentRangeTotal,
  retryTransferPart,
  shouldUseMultipartChatUpload,
} from './chatAttachmentTransferParallel';
import {hashBlobSha256} from './incrementalSha256';
export {
  CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES,
  chatAttachmentReadUrl,
  chatAttachmentThumbnailUrl,
  createTransferProgressSampler,
  formatTransferBytes,
  formatTransferEta,
  formatTransferSpeed,
  shouldAutoDownloadChatAttachment,
  shouldQueueChatAttachmentPrefetch,
  stableChatAttachmentCacheKey,
} from './chatAttachmentTransferCore';
export {
  CHAT_MULTIPART_UPLOAD_MIN_BYTES,
  CHAT_TRANSFER_PARALLELISM,
  CHAT_TRANSFER_PART_BYTES,
} from './chatAttachmentTransferParallel';
export type {ChatAttachmentCacheIdentity, TransferProgress} from './chatAttachmentTransferCore';
export type ChatUploadResult = {
  file_ids?: string[];
  file_id?: string;
  error?: string;
  direct?: boolean;
};
export type ChatAttachmentPlaybackSource = {
  url: string;
  fallbackUrl: string;
  blob?: Blob;
  fromCache: boolean;
};
export type ChatAttachmentTransferPhase =
  | 'cache'
  | 'hashing'
  | 'authorizing'
  | 'uploading'
  | 'committing'
  | 'direct'
  | 'range'
  | 'retrying'
  | 'proxy';
const UPLOAD_TIMEOUT_MS = 10 * 60000;
const DOWNLOAD_TIMEOUT_MS = 10 * 60000;
const CHAT_ATTACHMENT_CACHE = 'jclaw-chat-attachments-v2';
const DIRECT_UPLOAD_PRESIGN_PATH = '/api/chat/files/presign-upload';
const MULTIPART_INITIATE_PATH = '/api/chat/files/multipart/initiate';
let activeCacheUserScope = '';
const AUTO_DOWNLOAD_CONCURRENCY = 1;
const autoDownloadQueue: Array<{
  key: string;
  identity: ChatAttachmentCacheIdentity;
  generation: number;
}> = [];
const queuedAutoDownloads = new Set<string>();
const completedAutoDownloads = new Set<string>();
const activeAutoDownloadControllers = new Map<string, AbortController>();
const preemptedAutoDownloads = new Set<string>();
let activeAutoDownloads = 0;
let autoDownloadGeneration = 0;
let foregroundTransfers = 0;
type TransferTelemetryInput = {
  direction: 'upload' | 'download';
  stage: string;
  transport: 'single' | 'multipart' | 'range' | 'proxy' | 'cache';
  status: 'start' | 'success' | 'error' | 'fallback';
  elapsedMs?: number;
  bytes?: number;
  parts?: number;
  hostClass?:
    | 'same-origin'
    | 'oss-accelerate'
    | 'oss-region'
    | 'api-proxy'
    | 'external'
    | 'cache'
    | 'unknown';
};
function classifyTransferHost(rawUrl: string): TransferTelemetryInput['hostClass'] {
  if (!rawUrl) return 'unknown';
  try {
    const origin = typeof window !== 'undefined' ? window.location.origin : 'https://jclaw.invalid';
    const target = new URL(rawUrl, origin);
    if (target.origin === origin) return 'same-origin';
    const hostname = target.hostname.toLocaleLowerCase();
    if (hostname.endsWith('.oss-accelerate.aliyuncs.com')) return 'oss-accelerate';
    if (hostname.includes('.oss-') && hostname.endsWith('.aliyuncs.com')) return 'oss-region';
    return 'external';
  } catch {
    return 'unknown';
  }
}
function transferHostClass(
  serverValue: unknown,
  rawUrl: string,
): TransferTelemetryInput['hostClass'] {
  switch (
    String(serverValue || '')
      .trim()
      .toLocaleLowerCase()
      .replace(/_/g, '-')
  ) {
    case 'oss-accelerated':
    case 'oss-accelerate':
      return 'oss-accelerate';
    case 'oss-regional':
    case 'oss-region':
      return 'oss-region';
    case 'api-proxy':
      return 'api-proxy';
    case 'cache':
    case 'local-cache':
      return 'cache';
    default:
      return classifyTransferHost(rawUrl);
  }
}
function emitTransferTelemetry(input: TransferTelemetryInput) {
  if (typeof window !== 'undefined' && typeof window.dispatchEvent === 'function') {
    window.dispatchEvent(
      new CustomEvent('jclaw:chat-attachment-transfer', {
        detail: {
          direction: input.direction,
          stage: input.stage,
          mode: input.transport,
          status: input.status,
          durationMs: Math.max(0, Number(input.elapsedMs) || 0),
          bytes: Math.max(0, Number(input.bytes) || 0),
          parts: Math.max(0, Number(input.parts) || 0),
          hostClass: input.hostClass || (input.transport === 'cache' ? 'cache' : 'unknown'),
        },
      }),
    );
  }
}
function beginForegroundTransfer() {
  foregroundTransfers += 1;
  if (foregroundTransfers === 1) {
    activeAutoDownloadControllers.forEach((controller, key) => {
      preemptedAutoDownloads.add(key);
      controller.abort();
    });
  }
  let ended = false;
  return () => {
    if (ended) return;
    ended = true;
    foregroundTransfers = Math.max(0, foregroundTransfers - 1);
    if (foregroundTransfers === 0) drainAutoDownloadQueue();
  };
}
export function setChatAttachmentCacheUserScope(username?: string) {
  const nextScope = String(username || '')
    .trim()
    .toLocaleLowerCase();
  if (nextScope === activeCacheUserScope) return;
  activeCacheUserScope = nextScope;
  autoDownloadGeneration += 1;
  autoDownloadQueue.splice(0);
  queuedAutoDownloads.clear();
  completedAutoDownloads.clear();
  preemptedAutoDownloads.clear();
  activeAutoDownloadControllers.forEach((controller) => controller.abort());
  activeAutoDownloadControllers.clear();
}
function scopedIdentity(identity: ChatAttachmentCacheIdentity): ChatAttachmentCacheIdentity {
  return {...identity, userScope: identity.userScope || activeCacheUserScope || 'anonymous'};
}
function setSessionXHRHeaders(xhr: XMLHttpRequest) {
  const headers = new Headers();
  applySessionHeaders(headers);
  headers.forEach((value, key) => {
    if (key.toLowerCase() !== 'cookie') xhr.setRequestHeader(key, value);
  });
}
function xhrUpload(
  method: 'POST' | 'PUT',
  url: string,
  body: Blob,
  headers: Record<string, string>,
  signal: AbortSignal | undefined,
  onProgress: ((progress: TransferProgress) => void) | undefined,
  withSession: boolean,
): Promise<{
  status: number;
  text: string;
  responseHeaders: string;
}> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const sample = createTransferProgressSampler();
    let timeout: ReturnType<typeof setTimeout> | undefined;
    const abort = () => xhr.abort();
    const cleanup = () => {
      if (timeout) clearTimeout(timeout);
      signal?.removeEventListener('abort', abort);
    };
    xhr.open(method, url, true);
    xhr.withCredentials = withSession;
    if (withSession) setSessionXHRHeaders(xhr);
    Object.entries(headers).forEach(([key, value]) => {
      if (value) xhr.setRequestHeader(key, value);
    });
    xhr.upload.onprogress = (event) => {
      onProgress?.(sample(event.loaded, event.lengthComputable ? event.total : body.size));
    };
    xhr.onload = () => {
      cleanup();
      resolve({
        status: xhr.status,
        text: xhr.responseText || '',
        responseHeaders: xhr.getAllResponseHeaders(),
      });
    };
    xhr.onerror = () => {
      cleanup();
      reject(new Error('network error'));
    };
    xhr.onabort = () => {
      cleanup();
      reject(new DOMException('aborted', 'AbortError'));
    };
    timeout = setTimeout(() => {
      xhr.abort();
      reject(new Error('upload timeout'));
    }, UPLOAD_TIMEOUT_MS);
    if (signal?.aborted) {
      xhr.abort();
      return;
    }
    signal?.addEventListener('abort', abort, {once: true});
    xhr.send(body);
  });
}
function parseJSON(text: string): any {
  try {
    return text ? JSON.parse(text) : {};
  } catch {
    return {};
  }
}
function directUploadUnavailable(error: unknown): boolean {
  return error instanceof ApiError && [404, 405, 501].includes(error.status);
}
type MultipartUploadSpec = {
  part_number: number;
  upload: {
    method?: string;
    url?: string;
    headers?: Record<string, string>;
    host_class?: string;
  };
};
type MultipartInitiateResponse = {
  file_id?: string;
  upload_id?: string;
  commit_token?: string;
  part_size_bytes?: number;
  max_concurrency?: number;
  host_class?: string;
  parts?: MultipartUploadSpec[];
};
async function abortMultipartUpload(
  channelId: string,
  fileId: string,
  uploadId: string,
  commitToken: string,
) {
  if (!fileId || !uploadId) return;
  await apiJson(
    `/api/chat/files/${encodeURIComponent(fileId)}/multipart/abort`,
    {
      method: 'POST',
      body: JSON.stringify({
        channel_id: channelId,
        upload_id: uploadId,
        commit_token: commitToken,
      }),
    },
    30000,
  ).catch(() => undefined);
}
async function refreshMultipartPart(
  channelId: string,
  fileId: string,
  uploadId: string,
  commitToken: string,
  partNumber: number,
  signal?: AbortSignal,
): Promise<MultipartUploadSpec> {
  return apiJson(`/api/chat/files/${encodeURIComponent(fileId)}/multipart/part`, {
    method: 'POST',
    body: JSON.stringify({
      channel_id: channelId,
      upload_id: uploadId,
      commit_token: commitToken,
      part_number: partNumber,
    }),
    signal,
  });
}
async function uploadMultipart(
  channelId: string,
  file: Blob,
  name: string,
  mime: string,
  hash: string,
  signal?: AbortSignal,
  onProgress?: (progress: TransferProgress) => void,
  onPhase?: (phase: ChatAttachmentTransferPhase) => void,
): Promise<ChatUploadResult> {
  const startedAt = Date.now();
  onPhase?.('authorizing');
  emitTransferTelemetry({
    direction: 'upload',
    stage: 'initiate',
    transport: 'multipart',
    status: 'start',
    bytes: file.size,
  });
  const initiated: MultipartInitiateResponse = await apiJson(
    MULTIPART_INITIATE_PATH,
    {
      method: 'POST',
      body: JSON.stringify({
        channel_id: channelId,
        filename: name,
        mime_type: mime || 'application/octet-stream',
        size_bytes: file.size,
        sha256: hash,
        part_size_bytes: CHAT_TRANSFER_PART_BYTES,
      }),
      signal,
    },
    UPLOAD_TIMEOUT_MS,
  );
  const fileId = String(initiated.file_id || '').trim();
  const uploadId = String(initiated.upload_id || '').trim();
  const commitToken = String(initiated.commit_token || '').trim();
  const partSize = Math.max(1, Number(initiated.part_size_bytes) || CHAT_TRANSFER_PART_BYTES);
  const ranges = buildByteRanges(file.size, partSize);
  const initialParts = new Map(
    (initiated.parts || []).map((part) => [Number(part.part_number), part]),
  );
  const firstPartUpload = initialParts.get(1)?.upload;
  const multipartHostClass = transferHostClass(
    initiated.host_class || firstPartUpload?.host_class,
    String(firstPartUpload?.url || ''),
  );
  if (!fileId || !uploadId || !commitToken || initialParts.size !== ranges.length) {
    await abortMultipartUpload(channelId, fileId, uploadId, commitToken);
    throw new Error('multipart initiate response is incomplete');
  }
  emitTransferTelemetry({
    direction: 'upload',
    stage: 'initiate',
    transport: 'multipart',
    status: 'success',
    elapsedMs: Date.now() - startedAt,
    bytes: file.size,
    parts: ranges.length,
    hostClass: multipartHostClass,
  });
  onPhase?.('uploading');
  const updateProgress = createParallelProgress(file.size, onProgress);
  const partsController = new AbortController();
  const abortParts = () => partsController.abort();
  let completeStarted = false;
  signal?.addEventListener('abort', abortParts, {once: true});
  try {
    const completedParts = await mapConcurrent(
      ranges,
      Math.min(
        CHAT_TRANSFER_PARALLELISM,
        Math.max(1, Number(initiated.max_concurrency) || CHAT_TRANSFER_PARALLELISM),
      ),
      async (range) =>
        retryTransferPart(
          async (attempt) => {
            updateProgress(range.index, 0);
            const spec =
              attempt === 1
                ? initialParts.get(range.index + 1)!
                : await refreshMultipartPart(
                    channelId,
                    fileId,
                    uploadId,
                    commitToken,
                    range.index + 1,
                    partsController.signal,
                  );
            const uploadUrl = String(spec?.upload?.url || '').trim();
            if (!uploadUrl) throw new Error(`multipart part ${range.index + 1} has no upload URL`);
            const method =
              String(spec.upload.method || 'PUT').toUpperCase() === 'POST' ? 'POST' : 'PUT';
            const result = await xhrUpload(
              method,
              uploadUrl,
              file.slice(range.start, range.end + 1),
              spec.upload.headers || {},
              partsController.signal,
              (progress) => updateProgress(range.index, progress.loaded),
              false,
            );
            if (result.status < 200 || result.status >= 300) {
              throw new ApiError(
                `OSS multipart part ${range.index + 1} failed: ${result.status}`,
                result.status,
                result.text,
              );
            }
            const etag =
              result.responseHeaders
                .match(/^etag:\s*(.+)$/im)?.[1]
                ?.trim()
                .replace(/^"|"$/g, '') || '';
            if (!etag) throw new Error(`OSS multipart part ${range.index + 1} did not expose ETag`);
            updateProgress(range.index, range.size);
            return {part_number: range.index + 1, etag};
          },
          {
            attempts: CHAT_TRANSFER_PART_ATTEMPTS,
            signal: partsController.signal,
            delay: (attempt) =>
              new Promise((resolve) => setTimeout(resolve, 300 * attempt * attempt)),
          },
        ),
    );
    emitTransferTelemetry({
      direction: 'upload',
      stage: 'parts',
      transport: 'multipart',
      status: 'success',
      elapsedMs: Date.now() - startedAt,
      bytes: file.size,
      parts: ranges.length,
      hostClass: multipartHostClass,
    });
    completeStarted = true;
    onPhase?.('committing');
    const completeBody = JSON.stringify({
      channel_id: channelId,
      upload_id: uploadId,
      commit_token: commitToken,
      sha256: hash,
      size_bytes: file.size,
      parts: completedParts,
    });
    const commit: any = await retryTransferPart(
      () =>
        apiJson(
          `/api/chat/files/${encodeURIComponent(fileId)}/multipart/complete`,
          {method: 'POST', body: completeBody},
          UPLOAD_TIMEOUT_MS,
        ),
      {
        attempts: CHAT_TRANSFER_PART_ATTEMPTS,
        delay: (attempt) => new Promise((resolve) => setTimeout(resolve, 500 * attempt * attempt)),
      },
    );
    const committedId = String(
      commit?.file_id || commit?.id || (commit?.file_ids || [])[0] || fileId,
    );
    emitTransferTelemetry({
      direction: 'upload',
      stage: 'complete',
      transport: 'multipart',
      status: 'success',
      elapsedMs: Date.now() - startedAt,
      bytes: file.size,
      parts: ranges.length,
      hostClass: multipartHostClass,
    });
    return {...commit, file_id: committedId, file_ids: [committedId], direct: true};
  } catch (error) {
    partsController.abort();
    if (!completeStarted) {
      await abortMultipartUpload(channelId, fileId, uploadId, commitToken);
    }
    emitTransferTelemetry({
      direction: 'upload',
      stage: 'transfer',
      transport: 'multipart',
      status: 'error',
      elapsedMs: Date.now() - startedAt,
      bytes: file.size,
      parts: ranges.length,
      hostClass: multipartHostClass,
    });
    throw error;
  } finally {
    signal?.removeEventListener('abort', abortParts);
  }
}
async function uploadDirect(
  channelId: string,
  file: Blob,
  name: string,
  mime: string,
  hash: string,
  signal?: AbortSignal,
  onProgress?: (progress: TransferProgress) => void,
  onPhase?: (phase: ChatAttachmentTransferPhase) => void,
): Promise<ChatUploadResult> {
  onPhase?.('authorizing');
  const presigned: any = await apiJson(DIRECT_UPLOAD_PRESIGN_PATH, {
    method: 'POST',
    body: JSON.stringify({
      channel_id: channelId,
      filename: name,
      mime_type: mime || 'application/octet-stream',
      size_bytes: file.size,
      sha256: hash,
    }),
    signal,
  });
  const fileId = String(
    presigned?.file_id || presigned?.id || presigned?.file?.file_id || '',
  ).trim();
  const upload = presigned?.upload || presigned?.presigned_upload || {};
  const uploadUrl = String(upload?.url || presigned?.upload_url || '').trim();
  if (!fileId || !uploadUrl) throw new Error('direct upload response is incomplete');
  const headers: Record<string, string> = {...(upload?.headers || presigned?.upload_headers || {})};
  if (!Object.keys(headers).some((key) => key.toLowerCase() === 'content-type')) {
    headers['Content-Type'] = mime || 'application/octet-stream';
  }
  const uploadMethod = String(upload?.method || 'PUT').toUpperCase() === 'POST' ? 'POST' : 'PUT';
  const bodyStartedAt = Date.now();
  const uploadHostClass = transferHostClass(upload?.host_class || presigned?.host_class, uploadUrl);
  emitTransferTelemetry({
    direction: 'upload',
    stage: 'body',
    transport: 'single',
    status: 'start',
    bytes: file.size,
    hostClass: uploadHostClass,
  });
  onPhase?.('uploading');
  const put = await xhrUpload(uploadMethod, uploadUrl, file, headers, signal, onProgress, false);
  if (put.status < 200 || put.status >= 300)
    throw new ApiError(`OSS upload ${put.status}`, put.status, put.text);
  emitTransferTelemetry({
    direction: 'upload',
    stage: 'body',
    transport: 'single',
    status: 'success',
    elapsedMs: Date.now() - bodyStartedAt,
    bytes: file.size,
    hostClass: uploadHostClass,
  });
  const etagMatch = put.responseHeaders.match(/^etag:\s*(.+)$/im);
  const commitPath = String(
    presigned?.commit_url || `/api/chat/files/${encodeURIComponent(fileId)}/commit`,
  );
  onPhase?.('committing');
  const commit: any = await apiJson(
    commitPath,
    {
      method: 'POST',
      body: JSON.stringify({
        channel_id: channelId,
        file_id: fileId,
        upload_token: presigned?.upload_token || presigned?.commit_token || undefined,
        commit_token: presigned?.commit_token || presigned?.upload_token || undefined,
        sha256: hash || undefined,
        etag: etagMatch?.[1]?.trim().replace(/^"|"$/g, '') || undefined,
        size_bytes: file.size,
      }),
      signal,
    },
    UPLOAD_TIMEOUT_MS,
  );
  const committedId = String(
    commit?.file_id || commit?.id || (commit?.file_ids || [])[0] || fileId,
  );
  return {...commit, file_id: committedId, file_ids: [committedId], direct: true};
}
async function uploadLegacy(
  channelId: string,
  file: Blob,
  name: string,
  mime: string,
  signal?: AbortSignal,
  onProgress?: (progress: TransferProgress) => void,
  onPhase?: (phase: ChatAttachmentTransferPhase) => void,
): Promise<ChatUploadResult> {
  const startedAt = Date.now();
  emitTransferTelemetry({
    direction: 'upload',
    stage: 'body',
    transport: 'proxy',
    status: 'start',
    bytes: file.size,
    hostClass: 'api-proxy',
  });
  onPhase?.('uploading');
  const response = await xhrUpload(
    'POST',
    apiUrl(`/api/chat/upload?channel_id=${encodeURIComponent(channelId)}`),
    file,
    {'Content-Type': mime || 'application/octet-stream', 'x-file-name': encodeURIComponent(name)},
    signal,
    onProgress,
    true,
  );
  const payload = parseJSON(response.text);
  if (response.status < 200 || response.status >= 300 || payload?.error) {
    throw new ApiError(
      String(payload?.error || `JClaw API ${response.status}`),
      response.status,
      payload,
    );
  }
  emitTransferTelemetry({
    direction: 'upload',
    stage: 'body',
    transport: 'proxy',
    status: 'success',
    elapsedMs: Date.now() - startedAt,
    bytes: file.size,
    hostClass: 'api-proxy',
  });
  return payload;
}
export async function uploadChatAttachmentWithProgress(
  channelId: string,
  file: Blob,
  name: string,
  mime: string,
  options: {
    signal?: AbortSignal;
    onProgress?: (progress: TransferProgress) => void;
    onPhase?: (phase: ChatAttachmentTransferPhase) => void;
  } = {},
): Promise<ChatUploadResult> {
  const endForeground = beginForegroundTransfer();
  const startedAt = Date.now();
  const userScope = activeCacheUserScope || 'anonymous';
  try {
    options.onPhase?.('hashing');
    const hashProgress = createTransferProgressSampler();
    const hash = await hashBlobSha256(file, {
      signal: options.signal,
      onProgress: (progress) => options.onProgress?.(hashProgress(progress.loaded, progress.total)),
    });
    if (!/^[a-f0-9]{64}$/.test(hash)) throw new Error('SHA-256 is unavailable');
    options.onProgress?.({loaded: 0, total: file.size, percent: 0, bytesPerSecond: 0});
    let result: ChatUploadResult;
    let resultTransport: 'single' | 'multipart' | 'proxy';
    const wantsMultipart = shouldUseMultipartChatUpload(file.size);
    try {
      result = wantsMultipart
        ? await uploadMultipart(
            channelId,
            file,
            name,
            mime,
            hash,
            options.signal,
            options.onProgress,
            options.onPhase,
          )
        : await uploadDirect(
            channelId,
            file,
            name,
            mime,
            hash,
            options.signal,
            options.onProgress,
            options.onPhase,
          );
      resultTransport = wantsMultipart ? 'multipart' : 'single';
    } catch (error) {
      if (!directUploadUnavailable(error) || options.signal?.aborted) throw error;
      emitTransferTelemetry({
        direction: 'upload',
        stage: 'compatibility',
        transport: 'single',
        status: 'fallback',
        elapsedMs: Date.now() - startedAt,
        bytes: file.size,
      });
      if (wantsMultipart) {
        try {
          result = await uploadDirect(
            channelId,
            file,
            name,
            mime,
            hash,
            options.signal,
            options.onProgress,
            options.onPhase,
          );
          resultTransport = 'single';
        } catch (directError) {
          if (!directUploadUnavailable(directError) || options.signal?.aborted) throw directError;
          result = await uploadLegacy(
            channelId,
            file,
            name,
            mime,
            options.signal,
            options.onProgress,
            options.onPhase,
          );
          resultTransport = 'proxy';
        }
      } else {
        result = await uploadLegacy(
          channelId,
          file,
          name,
          mime,
          options.signal,
          options.onProgress,
          options.onPhase,
        );
        resultTransport = 'proxy';
      }
    }
    const fileId = String(result.file_id || result.file_ids?.[0] || '').trim();
    if (fileId) {
      await seedChatAttachmentCache(
        {userScope, fileId, channelId, url: chatAttachmentReadUrl(fileId)},
        file,
        mime,
      ).catch(() => undefined);
    }
    emitTransferTelemetry({
      direction: 'upload',
      stage: 'overall',
      transport: resultTransport,
      status: 'success',
      elapsedMs: Date.now() - startedAt,
      bytes: file.size,
    });
    return result;
  } finally {
    endForeground();
  }
}
function cacheRequest(key: string): Request {
  const origin = typeof window !== 'undefined' ? window.location.origin : 'https://jclaw.invalid';
  return new Request(`${origin}/__jclaw_chat_attachment_cache__/${encodeURIComponent(key)}`);
}
async function cachedChatAttachment(
  identity: ChatAttachmentCacheIdentity,
): Promise<Blob | undefined> {
  if (typeof caches === 'undefined') return undefined;
  const key = stableChatAttachmentCacheKey(scopedIdentity(identity));
  if (!key) return undefined;
  try {
    const cache = await caches.open(CHAT_ATTACHMENT_CACHE);
    const response = await cache.match(cacheRequest(key));
    return response ? await response.blob() : undefined;
  } catch {
    return undefined;
  }
}
async function authorizeChatAttachment(
  identity: ChatAttachmentCacheIdentity,
  signal?: AbortSignal,
): Promise<{
  url: string;
  fallbackUrl: string;
  headers: Record<string, string>;
  total: number;
  contentType: string;
  hostClass: TransferTelemetryInput['hostClass'];
  fallbackHostClass: TransferTelemetryInput['hostClass'];
  rangeParallelRecommended?: boolean;
  resumeSupported?: boolean;
  streamingRecommended?: boolean;
}> {
  let url = identity.url;
  let fallbackUrl = '';
  let headers: Record<string, string> = {};
  let total = 0;
  let contentType = '';
  let hostClass = classifyTransferHost(url);
  let fallbackHostClass: TransferTelemetryInput['hostClass'] = 'api-proxy';
  let rangeParallelRecommended: boolean | undefined;
  let resumeSupported: boolean | undefined;
  let streamingRecommended: boolean | undefined;
  if (!identity.fileId || !identity.channelId)
    return {
      url,
      fallbackUrl,
      headers,
      total,
      contentType,
      hostClass,
      fallbackHostClass,
      rangeParallelRecommended,
      resumeSupported,
      streamingRecommended,
    };
  const query = new URLSearchParams({
    channel_id: identity.channelId,
    download: identity.download ? '1' : '0',
  });
  if (identity.variant) query.set('variant', identity.variant);
  try {
    const authorized: any = await apiJson(
      `/api/chat/files/${encodeURIComponent(identity.fileId)}/authorize?${query}`,
      {signal},
    );
    url = String(authorized?.download?.url || authorized?.fallback?.url || identity.url);
    fallbackUrl = String(authorized?.fallback?.url || '');
    headers = authorized?.download?.headers || {};
    contentType = String(
      authorized?.download?.content_type || authorized?.file?.content_type || '',
    );
    hostClass = transferHostClass(authorized?.download?.host_class, url);
    fallbackHostClass = transferHostClass(authorized?.fallback?.host_class, fallbackUrl);
    rangeParallelRecommended =
      typeof authorized?.download?.range_parallel_recommended === 'boolean'
        ? authorized.download.range_parallel_recommended
        : undefined;
    resumeSupported =
      typeof authorized?.download?.resume_supported === 'boolean'
        ? authorized.download.resume_supported
        : undefined;
    streamingRecommended =
      typeof authorized?.download?.streaming_recommended === 'boolean'
        ? authorized.download.streaming_recommended
        : undefined;
    total = Math.max(
      0,
      Number(authorized?.download?.content_length) || 0,
      Number(authorized?.file?.size_bytes) || 0,
    );
  } catch (error) {
    if (!directUploadUnavailable(error)) throw error;
  }
  return {
    url,
    fallbackUrl,
    headers,
    total,
    contentType,
    hostClass,
    fallbackHostClass,
    rangeParallelRecommended,
    resumeSupported,
    streamingRecommended,
  };
}
export async function resolveChatAttachmentPlayback(
  identity: ChatAttachmentCacheIdentity,
  signal?: AbortSignal,
): Promise<ChatAttachmentPlaybackSource> {
  const startedAt = Date.now();
  const blob = await cachedChatAttachment(identity);
  if (blob) {
    emitTransferTelemetry({
      direction: 'download',
      stage: 'playback',
      transport: 'cache',
      status: 'success',
      elapsedMs: Date.now() - startedAt,
      bytes: blob.size,
      hostClass: 'cache',
    });
    return {url: '', fallbackUrl: '', blob, fromCache: true};
  }
  const authorized = await authorizeChatAttachment(identity, signal);
  if (authorized.streamingRecommended === false) {
    const downloaded = await downloadChatAttachment(identity, {signal, media: true});
    emitTransferTelemetry({
      direction: 'download',
      stage: 'playback-non-streaming',
      transport: downloaded.fromCache ? 'cache' : 'single',
      status: 'fallback',
      elapsedMs: Date.now() - startedAt,
      bytes: downloaded.blob.size,
      hostClass: downloaded.fromCache ? 'cache' : authorized.hostClass,
    });
    return {url: '', fallbackUrl: '', blob: downloaded.blob, fromCache: downloaded.fromCache};
  }
  const needsHeaders = Object.keys(authorized.headers).some((key) => !!authorized.headers[key]);
  const playbackUrl =
    needsHeaders && authorized.fallbackUrl ? authorized.fallbackUrl : authorized.url;
  emitTransferTelemetry({
    direction: 'download',
    stage: 'playback',
    transport: needsHeaders && authorized.fallbackUrl ? 'proxy' : 'single',
    status: 'success',
    elapsedMs: Date.now() - startedAt,
    bytes: authorized.total,
    hostClass:
      needsHeaders && authorized.fallbackUrl ? authorized.fallbackHostClass : authorized.hostClass,
  });
  return {
    url: playbackUrl,
    fallbackUrl: needsHeaders ? '' : authorized.fallbackUrl,
    fromCache: false,
  };
}
export function reportChatAttachmentPlaybackFallback(url: string, bytes = 0) {
  emitTransferTelemetry({
    direction: 'download',
    stage: 'playback',
    transport: 'proxy',
    status: 'fallback',
    bytes,
    hostClass: url ? 'api-proxy' : 'unknown',
  });
}
export async function seedChatAttachmentCache(
  identity: ChatAttachmentCacheIdentity,
  blob: Blob,
  contentType = '',
): Promise<boolean> {
  if (typeof caches === 'undefined' || !blob) return false;
  const key = stableChatAttachmentCacheKey(scopedIdentity(identity));
  if (!key) return false;
  const cache = await caches.open(CHAT_ATTACHMENT_CACHE);
  await cache.put(
    cacheRequest(key),
    new Response(blob, {
      headers: {
        'Content-Type': contentType || blob.type || 'application/octet-stream',
        'Content-Length': String(blob.size),
      },
    }),
  );
  return true;
}
export async function downloadChatAttachment(
  identity: ChatAttachmentCacheIdentity,
  options: {
    signal?: AbortSignal;
    onProgress?: (progress: TransferProgress) => void;
    onPhase?: (phase: ChatAttachmentTransferPhase) => void;
    maxBytes?: number;
    priority?: 'foreground' | 'background';
    media?: boolean;
  } = {},
): Promise<{
  blob: Blob;
  fromCache: boolean;
  contentType: string;
}> {
  const key = stableChatAttachmentCacheKey(scopedIdentity(identity));
  const canCache = typeof caches !== 'undefined' && !!key;
  let cache: Cache | null = null;
  if (canCache) {
    try {
      cache = await caches.open(CHAT_ATTACHMENT_CACHE);
    } catch {
      cache = null;
    }
  }
  const request = canCache ? cacheRequest(key) : null;
  let cached: Response | undefined;
  if (cache && request) {
    try {
      cached = await cache.match(request);
    } catch {
      cached = undefined;
    }
  }
  if (cached) {
    options.onPhase?.('cache');
    const blob = await cached.blob();
    options.onProgress?.({
      loaded: blob.size,
      total: blob.size,
      percent: 100,
      bytesPerSecond: 0,
      etaSeconds: 0,
    });
    emitTransferTelemetry({
      direction: 'download',
      stage: 'overall',
      transport: 'cache',
      status: 'success',
      bytes: blob.size,
    });
    return {blob, fromCache: true, contentType: blob.type};
  }
  const endForeground =
    options.priority === 'background' ? () => undefined : beginForegroundTransfer();
  const startedAt = Date.now();
  const controller = new AbortController();
  const abort = () => controller.abort();
  const timeout = setTimeout(abort, DOWNLOAD_TIMEOUT_MS);
  options.signal?.addEventListener('abort', abort, {once: true});
  try {
    options.onPhase?.('authorizing');
    const authorized = await authorizeChatAttachment(identity, controller.signal);
    const downloadUrl = authorized.url;
    const fallbackUrl = authorized.fallbackUrl;
    const directHeaders = authorized.headers;
    const authorizedTotal = authorized.total;
    const downloadHostClass = authorized.hostClass;
    const maxBytes =
      Number.isFinite(options.maxBytes) && Number(options.maxBytes) > 0
        ? Number(options.maxBytes)
        : 0;
    if (maxBytes && authorizedTotal > maxBytes) {
      throw new RangeError(`attachment exceeds download limit (${authorizedTotal} > ${maxBytes})`);
    }
    if (options.signal?.aborted) throw new DOMException('aborted', 'AbortError');
    const sameOrigin = (targetUrl: string) =>
      typeof window === 'undefined' ||
      (() => {
        try {
          return new URL(targetUrl, window.location.origin).origin === window.location.origin;
        } catch {
          return true;
        }
      })();
    const requestDownload = async (
      targetUrl: string,
      initialHeaders: Record<string, string>,
      extraHeaders: Record<string, string> = {},
      signal: AbortSignal = controller.signal,
    ) => {
      const headers = new Headers(initialHeaders);
      Object.entries(extraHeaders).forEach(([key, value]) => headers.set(key, value));
      const isSameOrigin = sameOrigin(targetUrl);
      if (isSameOrigin) applySessionHeaders(headers);
      const response = await fetch(targetUrl, {
        headers,
        credentials: isSameOrigin ? 'include' : 'omit',
        signal,
      });
      if (isSameOrigin) applyRenewedSessionFromHeaders(response.headers);
      if (!response.ok)
        throw new ApiError(`download failed: HTTP ${response.status}`, response.status);
      return response;
    };
    const canTryParallelRange =
      !options.media &&
      authorized.rangeParallelRecommended !== false &&
      authorized.resumeSupported !== false &&
      authorizedTotal > CHAT_TRANSFER_PART_BYTES &&
      !sameOrigin(downloadUrl);
    if (canTryParallelRange) {
      options.onPhase?.('range');
      const rangeController = new AbortController();
      const abortRanges = () => rangeController.abort();
      controller.signal.addEventListener('abort', abortRanges, {once: true});
      try {
        const probe = await requestDownload(
          downloadUrl,
          directHeaders,
          {Range: 'bytes=0-0'},
          rangeController.signal,
        );
        const probeTotal =
          parseContentRangeTotal(probe.headers.get('content-range')) || authorizedTotal;
        const contentType =
          probe.headers.get('content-type') || authorized.contentType || 'application/octet-stream';
        await probe.body?.cancel().catch(() => undefined);
        if (probe.status === 206 && probeTotal > CHAT_TRANSFER_PART_BYTES) {
          if (maxBytes && probeTotal > maxBytes)
            throw new RangeError(`attachment exceeds download limit (${probeTotal} > ${maxBytes})`);
          const ranges = buildByteRanges(probeTotal, CHAT_TRANSFER_PART_BYTES);
          const updateProgress = createParallelProgress(probeTotal, options.onProgress);
          emitTransferTelemetry({
            direction: 'download',
            stage: 'ranges',
            transport: 'range',
            status: 'start',
            bytes: probeTotal,
            parts: ranges.length,
            hostClass: downloadHostClass,
          });
          let proxyRangeParts = 0;
          const readRange = async (response: Response, range: (typeof ranges)[number]) => {
            if (response.status !== 206)
              throw new ApiError(
                `range download returned HTTP ${response.status}`,
                response.status,
              );
            const reader = response.body?.getReader();
            if (!reader) {
              const part = await response.blob();
              if (part.size !== range.size)
                throw new Error(`range ${range.index + 1} size mismatch`);
              updateProgress(range.index, range.size);
              return part;
            }
            const chunks: BlobPart[] = [];
            let loaded = 0;
            while (true) {
              const {done, value} = await reader.read();
              if (done) break;
              if (value) {
                loaded += value.byteLength;
                if (loaded > range.size) {
                  await reader.cancel().catch(() => undefined);
                  throw new Error(`range ${range.index + 1} exceeded requested size`);
                }
                chunks.push(new Uint8Array(value).buffer as ArrayBuffer);
                updateProgress(range.index, loaded);
              }
            }
            if (loaded !== range.size) throw new Error(`range ${range.index + 1} size mismatch`);
            return new Blob(chunks);
          };
          const parts = await mapConcurrent(ranges, CHAT_TRANSFER_PARALLELISM, async (range) => {
            updateProgress(range.index, 0);
            try {
              return await retryTransferPart(
                async () =>
                  readRange(
                    await requestDownload(
                      downloadUrl,
                      directHeaders,
                      {Range: `bytes=${range.start}-${range.end}`},
                      rangeController.signal,
                    ),
                    range,
                  ),
                {
                  attempts: CHAT_TRANSFER_PART_ATTEMPTS,
                  signal: rangeController.signal,
                  delay: (attempt) => {
                    options.onPhase?.('retrying');
                    return new Promise((resolve) => setTimeout(resolve, 300 * attempt * attempt));
                  },
                },
              );
            } catch (error) {
              if (!fallbackUrl || fallbackUrl === downloadUrl || rangeController.signal.aborted)
                throw error;
              options.onPhase?.('proxy');
              const part = await readRange(
                await requestDownload(
                  fallbackUrl,
                  {},
                  {Range: `bytes=${range.start}-${range.end}`},
                  rangeController.signal,
                ),
                range,
              );
              proxyRangeParts += 1;
              return part;
            }
          });
          const blob = assembleOrderedBlobs(parts, contentType);
          options.onProgress?.({
            loaded: blob.size,
            total: blob.size,
            percent: 100,
            bytesPerSecond: 0,
            etaSeconds: 0,
          });
          if (cache && request) {
            try {
              await cache.put(
                request,
                new Response(blob, {headers: {'Content-Type': contentType}}),
              );
            } catch {}
          }
          emitTransferTelemetry({
            direction: 'download',
            stage: 'overall',
            transport: 'range',
            status: 'success',
            elapsedMs: Date.now() - startedAt,
            bytes: blob.size,
            parts: ranges.length,
            hostClass: downloadHostClass,
          });
          if (proxyRangeParts > 0) {
            emitTransferTelemetry({
              direction: 'download',
              stage: 'range-parts',
              transport: 'proxy',
              status: 'fallback',
              elapsedMs: Date.now() - startedAt,
              bytes: blob.size,
              parts: proxyRangeParts,
              hostClass: authorized.fallbackHostClass,
            });
          }
          return {blob, fromCache: false, contentType};
        }
      } catch (error) {
        if (controller.signal.aborted || options.signal?.aborted || error instanceof RangeError)
          throw error;
        rangeController.abort();
        options.onPhase?.('retrying');
        emitTransferTelemetry({
          direction: 'download',
          stage: 'ranges',
          transport: 'range',
          status: 'fallback',
          elapsedMs: Date.now() - startedAt,
          bytes: authorizedTotal,
          hostClass: downloadHostClass,
        });
      } finally {
        controller.signal.removeEventListener('abort', abortRanges);
      }
    }
    let response: Response;
    let transport: 'single' | 'proxy' = 'single';
    try {
      options.onPhase?.('direct');
      response = await requestDownload(downloadUrl, directHeaders);
    } catch (error) {
      if (
        options.signal?.aborted ||
        controller.signal.aborted ||
        !fallbackUrl ||
        fallbackUrl === downloadUrl
      )
        throw error;
      response = await requestDownload(fallbackUrl, {});
      transport = 'proxy';
      options.onPhase?.('proxy');
      emitTransferTelemetry({
        direction: 'download',
        stage: 'compatibility',
        transport: 'proxy',
        status: 'fallback',
        elapsedMs: Date.now() - startedAt,
        bytes: authorizedTotal,
        hostClass: authorized.fallbackHostClass,
      });
    }
    const total = Math.max(0, Number(response.headers.get('content-length')) || authorizedTotal);
    if (maxBytes && total > maxBytes) {
      controller.abort();
      throw new RangeError(`attachment exceeds download limit (${total} > ${maxBytes})`);
    }
    const contentType =
      response.headers.get('content-type') || authorized.contentType || 'application/octet-stream';
    const reader = response.body?.getReader();
    if (!reader) {
      const blob = await response.blob();
      if (maxBytes && blob.size > maxBytes) {
        throw new RangeError(`attachment exceeds download limit (${blob.size} > ${maxBytes})`);
      }
      options.onProgress?.({
        loaded: blob.size,
        total: blob.size,
        percent: 100,
        bytesPerSecond: 0,
        etaSeconds: 0,
      });
      if (cache && request) {
        try {
          await cache.put(request, new Response(blob, {headers: {'Content-Type': contentType}}));
        } catch {}
      }
      emitTransferTelemetry({
        direction: 'download',
        stage: 'overall',
        transport,
        status: 'success',
        elapsedMs: Date.now() - startedAt,
        bytes: blob.size,
        hostClass: transport === 'proxy' ? authorized.fallbackHostClass : downloadHostClass,
      });
      return {blob, fromCache: false, contentType};
    }
    const chunks: BlobPart[] = [];
    const sample = createTransferProgressSampler();
    let loaded = 0;
    while (true) {
      const {done, value} = await reader.read();
      if (done) break;
      if (value) {
        loaded += value.byteLength;
        if (maxBytes && loaded > maxBytes) {
          controller.abort();
          await reader.cancel().catch(() => undefined);
          throw new RangeError(`attachment exceeds download limit (${loaded} > ${maxBytes})`);
        }
        chunks.push(new Uint8Array(value).buffer as ArrayBuffer);
        options.onProgress?.(sample(loaded, total));
      }
    }
    const blob = new Blob(chunks, {type: contentType});
    options.onProgress?.({...sample(blob.size, total || blob.size), percent: 100, etaSeconds: 0});
    if (cache && request) {
      try {
        await cache.put(request, new Response(blob, {headers: {'Content-Type': contentType}}));
      } catch {}
    }
    emitTransferTelemetry({
      direction: 'download',
      stage: 'overall',
      transport,
      status: 'success',
      elapsedMs: Date.now() - startedAt,
      bytes: blob.size,
      hostClass: transport === 'proxy' ? authorized.fallbackHostClass : downloadHostClass,
    });
    return {blob, fromCache: false, contentType};
  } finally {
    clearTimeout(timeout);
    options.signal?.removeEventListener('abort', abort);
    endForeground();
  }
}
function drainAutoDownloadQueue() {
  while (
    foregroundTransfers === 0 &&
    activeAutoDownloads < AUTO_DOWNLOAD_CONCURRENCY &&
    autoDownloadQueue.length
  ) {
    const item = autoDownloadQueue.shift()!;
    activeAutoDownloads += 1;
    const controller = new AbortController();
    let finished = false;
    activeAutoDownloadControllers.set(item.key, controller);
    downloadChatAttachment(item.identity, {
      signal: controller.signal,
      maxBytes: CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES,
      priority: 'background',
    })
      .then(() => {
        finished = true;
        if (item.generation === autoDownloadGeneration) completedAutoDownloads.add(item.key);
      })
      .catch(() => undefined)
      .finally(() => {
        const preempted =
          preemptedAutoDownloads.delete(item.key) && item.generation === autoDownloadGeneration;
        if (activeAutoDownloadControllers.get(item.key) === controller) {
          activeAutoDownloadControllers.delete(item.key);
        }
        activeAutoDownloads -= 1;
        if (preempted && !finished) {
          autoDownloadQueue.unshift(item);
        } else {
          queuedAutoDownloads.delete(item.key);
        }
        drainAutoDownloadQueue();
      });
  }
}
export function prefetchChatAttachment(
  identity: ChatAttachmentCacheIdentity,
  sizeBytes: unknown,
): boolean {
  if (!shouldQueueChatAttachmentPrefetch(sizeBytes)) return false;
  const scoped = scopedIdentity(identity);
  const key = stableChatAttachmentCacheKey(scoped);
  if (!key || queuedAutoDownloads.has(key) || completedAutoDownloads.has(key)) return false;
  queuedAutoDownloads.add(key);
  autoDownloadQueue.push({key, identity: scoped, generation: autoDownloadGeneration});
  drainAutoDownloadQueue();
  return true;
}
