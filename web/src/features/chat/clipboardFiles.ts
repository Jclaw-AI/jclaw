type ClipboardFileSource = {
  files?: ArrayLike<File> | Iterable<File> | null;
  items?: ArrayLike<DataTransferItem> | Iterable<DataTransferItem> | null;
};
function toArray<T>(value: ArrayLike<T> | Iterable<T> | null | undefined): T[] {
  if (!value) return [];
  return Array.from(value as ArrayLike<T> | Iterable<T>);
}
function clipboardDataFromEvent(event: unknown): ClipboardFileSource | null {
  const raw = event as any;
  return (
    raw?.clipboardData ||
    raw?.nativeEvent?.clipboardData ||
    raw?.originalEvent?.clipboardData ||
    null
  );
}
function fileKey(file: File): string {
  const raw = file as any;
  return [
    raw.name || '',
    raw.type || '',
    typeof raw.size === 'number' ? raw.size : '',
    typeof raw.lastModified === 'number' ? raw.lastModified : '',
  ].join('\u0000');
}
export function createRecentClipboardFileFilter(windowMs = 750) {
  const recent = new Map<string, number>();
  return (files: File[], now = Date.now()): File[] => {
    for (const [key, seenAt] of recent) {
      if (now - seenAt > windowMs) recent.delete(key);
    }
    return files.filter((file) => {
      const key = fileKey(file);
      const seenAt = recent.get(key);
      if (seenAt !== undefined && now - seenAt <= windowMs) return false;
      recent.set(key, now);
      return true;
    });
  };
}
export const filterRecentClipboardFiles = createRecentClipboardFileFilter();
export function filesFromClipboardEvent(event: unknown): File[] {
  const data = clipboardDataFromEvent(event);
  if (!data) return [];
  const seen = new Set<string>();
  const files: File[] = [];
  const add = (candidate: unknown) => {
    if (!candidate || typeof candidate !== 'object') return;
    const file = candidate as File;
    if (typeof (file as any).size !== 'number') return;
    const key = fileKey(file);
    if (seen.has(key)) return;
    seen.add(key);
    files.push(file);
  };
  for (const file of toArray(data.files)) add(file);
  for (const item of toArray(data.items)) {
    const raw = item as any;
    if (raw?.kind && raw.kind !== 'file') continue;
    if (typeof raw?.getAsFile !== 'function') continue;
    add(raw.getAsFile());
  }
  return files;
}
export function dragHasFiles(event: unknown): boolean {
  const dt = dataTransferFromEvent(event);
  if (!dt) return false;
  if (toArray((dt as any).types).includes('Files')) return true;
  return toArray((dt as any).files).length > 0;
}
export function filesFromDropEvent(event: unknown): File[] {
  const dt = dataTransferFromEvent(event);
  if (!dt) return [];
  return filesFromClipboardEvent({clipboardData: dt});
}
function dataTransferFromEvent(event: unknown): ClipboardFileSource | null {
  const raw = event as any;
  return (
    raw?.dataTransfer || raw?.nativeEvent?.dataTransfer || raw?.originalEvent?.dataTransfer || null
  );
}
