export const OPEN_RESOURCE_EVENT = 'jclaw:open-resource';
const RESOURCE_ID = /^[A-Za-z0-9_-]{1,120}$/;
export function resourceIdFromLink(url: string, origin: string = (globalThis as {location?: {origin?: string}}).location?.origin || ''): string {
  const match = String(url || '').match(
    /^(https?:\/\/[^/?#]+)\/(?:app|workbench-next)\/?\?(?:[^#]*&)?open_resource=([^&#]+)/,
  );
  if (!match || match[1].toLowerCase() !== String(origin || '').replace(/\/+$/, '').toLowerCase()) return '';
  let id = match[2];
  try {
    id = decodeURIComponent(id);
  } catch {
    return '';
  }
  return RESOURCE_ID.test(id) ? id : '';
}
export function openResourceInApp(id: string): void {
  if (typeof window === 'undefined' || !RESOURCE_ID.test(id)) return;
  const url = new URL(window.location.href);
  url.searchParams.set('open_resource', id);
  window.history.pushState({}, '', url.pathname + url.search + url.hash);
  window.dispatchEvent(new CustomEvent(OPEN_RESOURCE_EVENT, {detail: id}));
}
export function normalizeLooseTables(text: string): string {
  const lines = String(text || '').split('\n');
  const cells = (line: string | undefined) => {
    if (
      !line ||
      !line.includes('|') ||
      /^\s*([-*+]|\d+[.)])\s+/.test(line) ||
      /^\s*\|?\s*:?-{1,}/.test(line)
    )
      return 0;
    const parts = line
      .trim()
      .replace(/^\|/, '')
      .replace(/\|$/, '')
      .split('|')
      .map((part) => part.trim());
    return parts.length >= 2 && parts.every(Boolean) ? parts.length : 0;
  };
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const width = cells(lines[i]);
    let end = i;
    while (width && end < lines.length && cells(lines[end]) === width) end += 1;
    const alreadyTable = /^\s*\|?\s*:?-{1,}/.test(lines[i + 1] || '');
    if (width && end - i >= 2 && !alreadyTable) {
      out.push(lines[i], Array(width).fill('---').join(' | '), ...lines.slice(i + 1, end));
      i = end;
      continue;
    }
    out.push(lines[i]);
    i += 1;
  }
  return out.join('\n');
}
