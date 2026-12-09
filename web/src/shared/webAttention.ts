const TITLE_PREFIX = /^\(\d+\+?\)\s/;
export function unreadLabel(count: number): string {
  const n = Math.max(0, Math.floor(Number(count) || 0));
  return n > 99 ? '99+' : String(n);
}
export function titleWithUnread(title: string, count: number): string {
  const base = String(title || '').replace(TITLE_PREFIX, '');
  const n = Math.max(0, Math.floor(Number(count) || 0));
  return n > 0 ? `(${unreadLabel(n)}) ${base}` : base;
}
type FocusEnv = {
  hidden?: boolean;
  hasFocus?: () => boolean;
};
export function pageFocused(env: FocusEnv): boolean {
  if (env.hidden) return false;
  if (typeof env.hasFocus !== 'function') return true;
  try {
    return env.hasFocus();
  } catch {
    return true;
  }
}
export function currentPageFocused(): boolean {
  if (typeof document === 'undefined') return true;
  return pageFocused({hidden: document.hidden, hasFocus: () => document.hasFocus()});
}
type BadgeNavigator = {
  setAppBadge?: (n?: number) => Promise<void>;
  clearAppBadge?: () => Promise<void>;
};
export function applyAppBadge(count: number, nav: BadgeNavigator | undefined): void {
  if (!nav || typeof nav.setAppBadge !== 'function') return;
  const n = Math.max(0, Math.floor(Number(count) || 0));
  try {
    const p =
      n > 0
        ? nav.setAppBadge(n)
        : typeof nav.clearAppBadge === 'function'
          ? nav.clearAppBadge()
          : nav.setAppBadge(0);
    p?.catch?.(() => {});
  } catch {}
}
export function applyWebUnread(count: number): void {
  if (typeof navigator !== 'undefined')
    applyAppBadge(count, navigator as unknown as BadgeNavigator);
  if (typeof document !== 'undefined') {
    const next = titleWithUnread(document.title, count);
    if (next !== document.title) document.title = next;
  }
}
export function shouldOfferNotifyPrompt(env: {
  inDesktopShell: boolean;
  permission: string | undefined;
  notifyFlag: string | null;
  promptDismissed: boolean;
}): boolean {
  if (env.inDesktopShell) return false;
  if (env.permission !== 'default') return false;
  if (env.notifyFlag === 'off') return false;
  return !env.promptDismissed;
}
