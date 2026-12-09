const INTERNAL_FINGERPRINTS = [
  /SQLSTATE\s*\d/i,
  /\bcolumn\b.*\bdoes not exist\b/i,
  /\brelation\b.*\bdoes not exist\b/i,
  /\bpq:\s/i,
  /\bsql:\s/i,
  /\bpanic\b/i,
  /\bgoroutine\b/i,
  /\bruntime error\b/i,
  /\bEOF\b/,
  /\bconnection refused\b/i,
  /\bcontext (deadline exceeded|canceled)\b/i,
  /\b(dial tcp|no such host)\b/i,
  /^\s*<(!doctype|html)/i,
  /^JClaw API \d+/i,
  /\[object Object\]/,
  /\bfailed\s*\(\d+\)/i,
  /^QR \d+/,
  /\bNetwork ?Error\b/i,
  /\btimeout of \d+ms exceeded\b/i,
  /\bRequest failed with status code \d+\b/i,
  /\b(Failed to fetch|fetch failed|Load failed)\b/i,
  /\b(TypeError|ReferenceError|SyntaxError)\b/,
  /\b(Cannot read propert|is not an object|is not a function)\b/i,
  /\bAbortError\b/,
  /\bwebsocket\b/i,
  /\bmultipart\b/i,
  /\btoken unavailable\b/i,
];
const CJK = /[぀-ヿ㐀-䶿一-鿿＀-￯]/;
export function isInternalErrorText(text: string): boolean {
  if (!text) return false;
  if (INTERNAL_FINGERPRINTS.some((re) => re.test(text))) return true;
  return !CJK.test(text);
}
export function friendlyError(err: unknown, t: (key: string) => string, scope?: string): string {
  const raw = String((err as any)?.message ?? err ?? '').trim();
  return safeErrorText(raw, t, scope);
}
export function safeErrorText(raw: string, t: (key: string) => string, scope?: string): string {
  const text = String(raw ?? '').trim();
  if (!text) return t('common.loadFailedRetry');
  if (isInternalErrorText(text) || text.length > 160) {
    if (typeof console !== 'undefined' && console.warn) {
      console.warn(`[workbench] request failed${scope ? ` scope=${scope}` : ''}: ${text}`);
    }
    return t('common.loadFailedRetry');
  }
  return text;
}
