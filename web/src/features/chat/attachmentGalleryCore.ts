export function attachmentGalleryKey(item: {
  fileId?: string;
  hash?: string;
  downloadUrl?: string;
  url?: string;
  name?: string;
}) {
  return String(item.fileId || item.hash || item.downloadUrl || item.url || item.name || '').trim();
}
export function stepGalleryIndex(index: number, total: number, delta: number) {
  return Math.max(0, Math.min(Math.max(0, total - 1), index + delta));
}
