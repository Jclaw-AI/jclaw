export type AudioAttachmentLike = {
  kind?: unknown;
  mimeType?: unknown;
  mime_type?: unknown;
  extension?: unknown;
  name?: unknown;
  filename?: unknown;
  url?: unknown;
  downloadUrl?: unknown;
  download_url?: unknown;
};
const AUDIO_EXTENSIONS = ['m4a', 'aac', 'mp3', 'wav', 'ogg', 'amr', 'caf', 'opus', 'flac'] as const;
const AUDIO_EXTENSION_RE = new RegExp(`\\.(${AUDIO_EXTENSIONS.join('|')})(?:$|[?#\\s])`, 'i');
const RECORDED_VOICE_VIDEO_CONTAINER_RE =
  /(?:^|[\/\s])voice[-_]\d+s[-_]\d+\.(?:mp4|webm)(?:$|[?#\s])/i;
const AUDIO_MIME_BY_EXTENSION: Record<string, string> = {
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  ogg: 'audio/ogg',
  amr: 'audio/amr',
  caf: 'audio/x-caf',
  opus: 'audio/opus',
  flac: 'audio/flac',
};
function text(value: unknown): string {
  return String(value || '')
    .trim()
    .toLowerCase();
}
export function audioAttachmentExtension(attachment: AudioAttachmentLike): string {
  const declared = text(attachment.extension).replace(/^\./, '');
  if (declared && AUDIO_EXTENSIONS.includes(declared as (typeof AUDIO_EXTENSIONS)[number]))
    return declared;
  const candidates = [
    attachment.name,
    attachment.filename,
    attachment.url,
    attachment.downloadUrl,
    attachment.download_url,
  ]
    .map(text)
    .join(' ');
  return AUDIO_EXTENSION_RE.exec(candidates)?.[1]?.toLowerCase() || '';
}
export function isAudioAttachment(attachment: AudioAttachmentLike): boolean {
  const kind = text(attachment.kind);
  const mime = text(attachment.mimeType || attachment.mime_type);
  const candidates = [
    attachment.name,
    attachment.filename,
    attachment.url,
    attachment.downloadUrl,
    attachment.download_url,
  ]
    .map(text)
    .join(' ');
  return (
    kind === 'audio' ||
    mime.startsWith('audio/') ||
    !!audioAttachmentExtension(attachment) ||
    RECORDED_VOICE_VIDEO_CONTAINER_RE.test(candidates)
  );
}
export function audioAttachmentMimeType(
  attachment: AudioAttachmentLike,
  downloadedMime?: string,
): string {
  const downloaded = text(downloadedMime);
  if (downloaded.startsWith('audio/')) return downloaded;
  const declared = text(attachment.mimeType || attachment.mime_type);
  if (declared.startsWith('audio/')) return declared;
  const extension = audioAttachmentExtension(attachment);
  if (extension) return AUDIO_MIME_BY_EXTENSION[extension];
  const candidates = [
    attachment.name,
    attachment.filename,
    attachment.url,
    attachment.downloadUrl,
    attachment.download_url,
  ]
    .map(text)
    .join(' ');
  return /\.mp4(?:$|[?#\s])/.test(candidates) ? 'audio/mp4' : 'audio/webm';
}
