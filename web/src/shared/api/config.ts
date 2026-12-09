export const DEFAULT_API_BASE = 'http://localhost:8080';
function initialApiBase(): string {
  try {
    const loc = (
      globalThis as {
        location?: {
          protocol: string;
          origin: string;
        };
      }
    ).location;
    if (loc && /^https?:$/.test(loc.protocol)) {
      return loc.origin;
    }
  } catch {}
  return DEFAULT_API_BASE;
}
let apiBase = initialApiBase();
export function getApiBase() {
  return apiBase.replace(/\/+$/, '');
}
export function setApiBase(value: string) {
  const next = String(value || '')
    .trim()
    .replace(/\/+$/, '');
  apiBase = next || DEFAULT_API_BASE;
}
export function apiUrl(pathname: string) {
  const normalizedPath = pathname.startsWith('/') ? pathname : `/${pathname}`;
  return `${getApiBase()}${normalizedPath}`;
}
