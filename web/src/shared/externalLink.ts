const ALLOWED_PROTOCOLS = new Set(['http:', 'https:', 'mailto:', 'tel:']);
const HAS_SCHEME = /^[a-z][a-z0-9+.-]*:/i;
const BARE_HOST = /^[\w-]+(\.[\w-]+)+([/?#]\S*)?$/;
export function safeExternalUrl(raw: unknown): string {
  const value = String(raw ?? '').trim();
  if (!value) return '';
  if (value.startsWith('/') && !value.startsWith('//') && !value.startsWith('/\\')) return value;
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    return !HAS_SCHEME.test(value) && BARE_HOST.test(value) ? `https://${value}` : '';
  }
  return ALLOWED_PROTOCOLS.has(parsed.protocol) ? value : '';
}
