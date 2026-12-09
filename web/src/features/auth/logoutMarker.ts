const LOGOUT_MARKER_KEY = 'jclaw.explicitlyLoggedOut';
function storage(): Storage | null {
  try {
    return globalThis.localStorage || null;
  } catch {
    return null;
  }
}
export function markExplicitLogout() {
  try {
    storage()?.setItem(LOGOUT_MARKER_KEY, '1');
  } catch {}
}
export function clearExplicitLogout() {
  try {
    storage()?.removeItem(LOGOUT_MARKER_KEY);
  } catch {}
}
export function hasExplicitLogoutMarker() {
  try {
    return storage()?.getItem(LOGOUT_MARKER_KEY) === '1';
  } catch {
    return false;
  }
}
