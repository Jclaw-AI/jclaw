export type TransferProgress = {
  loaded: number;
  total: number;
  percent?: number;
  bytesPerSecond: number;
  etaSeconds?: number;
};
export type ChatAttachmentCacheIdentity = {
  userScope?: string;
  fileId?: string;
  channelId?: string;
  etag?: string;
  hash?: string;
  variant?: 'thumbnail' | 'preview';
  download?: boolean;
  url: string;
};
export const CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES = 50 * 1024 * 1024;
export function shouldAutoDownloadChatAttachment(sizeBytes: unknown): boolean {
  const size = Number(sizeBytes);
  return Number.isFinite(size) && size > 0 && size <= CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES;
}
export function shouldQueueChatAttachmentPrefetch(sizeBytes: unknown): boolean {
  const size = Number(sizeBytes);
  return !Number.isFinite(size) || size <= 0 || size <= CHAT_ATTACHMENT_AUTO_DOWNLOAD_MAX_BYTES;
}
export function chatAttachmentReadUrl(fileId?: string): string {
  const id = String(fileId || '').trim();
  return id ? `/api/chat/files/${encodeURIComponent(id)}` : '';
}
export function chatAttachmentThumbnailUrl(fileId?: string, explicitUrl?: string): string {
  const explicit = String(explicitUrl || '').trim();
  if (explicit) return explicit;
  const readUrl = chatAttachmentReadUrl(fileId);
  return readUrl ? `${readUrl}/thumbnail` : '';
}
export function formatTransferBytes(value: number): string {
  const bytes = Math.max(0, Number(value) || 0);
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(bytes < 10 * 1024 ** 2 ? 1 : 0)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
}
export function formatTransferSpeed(bytesPerSecond: number): string {
  return `${formatTransferBytes(bytesPerSecond)}/s`;
}
export function formatTransferEta(seconds?: number): string {
  if (!Number.isFinite(seconds) || Number(seconds) < 0) return '';
  const rounded = Math.max(0, Math.ceil(Number(seconds)));
  if (rounded < 60) return `${rounded}s`;
  const minutes = Math.floor(rounded / 60);
  const remain = rounded % 60;
  return remain ? `${minutes}m ${remain}s` : `${minutes}m`;
}
export function createTransferProgressSampler(startedAt = Date.now()) {
  let sampleAt = startedAt;
  let sampleLoaded = 0;
  let hasBaseline = false;
  let smoothedSpeed = 0;
  return (loadedValue: number, totalValue?: number, now = Date.now()): TransferProgress => {
    const loaded = Math.max(0, Number(loadedValue) || 0);
    const total = Math.max(0, Number(totalValue) || 0);
    if (!hasBaseline) {
      sampleAt = now;
      sampleLoaded = loaded;
      hasBaseline = true;
    }
    const sampleElapsedMs = Math.max(0, now - sampleAt);
    if (sampleElapsedMs >= 750) {
      const delta = Math.max(0, loaded - sampleLoaded);
      const windowSpeed = delta / (sampleElapsedMs / 1000);
      smoothedSpeed = smoothedSpeed > 0 ? smoothedSpeed * 0.7 + windowSpeed * 0.3 : windowSpeed;
      sampleAt = now;
      sampleLoaded = loaded;
    }
    const percent = total > 0 ? Math.min(100, Math.max(0, (loaded / total) * 100)) : undefined;
    const remaining = total > loaded ? total - loaded : 0;
    return {
      loaded,
      total,
      percent,
      bytesPerSecond: smoothedSpeed,
      etaSeconds: total > 0 && smoothedSpeed > 0 ? remaining / smoothedSpeed : undefined,
    };
  };
}
export function stableChatAttachmentCacheKey(identity: ChatAttachmentCacheIdentity): string {
  const scope =
    String(identity.userScope || 'anonymous')
      .trim()
      .toLocaleLowerCase() || 'anonymous';
  const id = String(identity.fileId || '').trim();
  const variant = identity.variant ? `:${identity.variant}` : ':original';
  if (id) return `${scope}:${id}${variant}`;
  const url = String(identity.url || '').trim();
  try {
    const parsed = new URL(url, 'https://jclaw.invalid');
    return `${scope}:${parsed.pathname}:${parsed.searchParams.get('variant') || ''}`;
  } catch {
    return `${scope}:${url}`;
  }
}
