export type WebhookUrlError = 'empty' | 'not-https' | 'bad-url' | 'has-credentials' | null;
export function webhookUrlError(raw: string): WebhookUrlError {
  const value = (raw || '').trim();
  if (!value) return 'empty';
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    return 'bad-url';
  }
  if (parsed.protocol !== 'https:') return 'not-https';
  if (parsed.username || parsed.password) return 'has-credentials';
  if (!parsed.hostname) return 'bad-url';
  return null;
}
export function canSubmitWebhook(enabled: boolean, url: string): boolean {
  if (!enabled) return webhookUrlError(url) === null || webhookUrlError(url) === 'empty';
  return webhookUrlError(url) === null;
}
