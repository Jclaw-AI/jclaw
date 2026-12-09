const MAX_LEN = 2048;
const DECODE_ROUNDS = 3;
function shapeOK(value: string): boolean {
  if (!value.startsWith('/')) return false;
  for (const ch of value) {
    const code = ch.codePointAt(0) || 0;
    if (ch === '\\' || code === 0xfffd || (code >= 0xd800 && code <= 0xdfff)) return false;
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f)) return false;
  }
  const cut = value.search(/[?#]/);
  return !(cut >= 0 ? value.slice(0, cut) : value).includes('//');
}
export function safeNextPath(raw: string): string {
  const next = String(raw || '').trim();
  if (!next || next.length > MAX_LEN) return '';
  if (!next.startsWith('/') || next.startsWith('//')) return '';
  let current = next;
  for (let round = 0; ; round += 1) {
    if (!shapeOK(current)) return '';
    let decoded: string;
    try {
      decoded = decodeURIComponent(current);
    } catch {
      return '';
    }
    if (decoded === current) break;
    if (round >= DECODE_ROUNDS) return '';
    current = decoded;
  }
  try {
    const parsed = new URL(next, 'http://jclaw.invalid');
    if (parsed.origin !== 'http://jclaw.invalid' || parsed.username || parsed.password) return '';
  } catch {
    return '';
  }
  if (/^\/(?:login(?:\.html)?|logout)(?:[/?#]|$)/.test(next)) return '';
  return next;
}
export function safeLoginNextPath(search: string): string {
  try {
    return safeNextPath(new URLSearchParams(search).get('next') || '');
  } catch {
    return '';
  }
}
