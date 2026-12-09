export const CHAT_RECALL_WINDOW_MS = 5 * 60 * 1000;
function normalizedUsername(value: unknown): string {
  return String(value || '')
    .trim()
    .toLowerCase();
}
export function isChatPostMine(
  post: {
    user_id?: unknown;
    username?: unknown;
  },
  myUid?: string,
  myUsername?: string,
): boolean {
  const userId = String(post?.user_id || '');
  if (myUid && userId === myUid) return true;
  const username = normalizedUsername(myUsername);
  return (
    !!username &&
    (normalizedUsername(post?.username) === username || normalizedUsername(userId) === username)
  );
}
export function isRecallWithinWindow(at?: number, now = Date.now()): boolean {
  const raw = Number(at) || 0;
  const timestamp = raw > 10000000000 ? raw : raw * 1000;
  if (timestamp <= 0) return false;
  const age = now - timestamp;
  return age >= 0 && age <= CHAT_RECALL_WINDOW_MS;
}
