export const FIRST_OPEN_FRESH_MS = 5000;
export type StreamConnectionInfo = {
  openCount: number;
  connectStartedAt: number;
  resumed: boolean;
  degraded: boolean;
};
export type CachedQueryState =
  | {
      status?: string;
      dataUpdatedAt?: number;
      isInvalidated?: boolean;
    }
  | undefined
  | null;
export function isFirstStreamConnection(conn: StreamConnectionInfo | undefined | null): boolean {
  return (
    !!conn && conn.openCount === 1 && !conn.resumed && !conn.degraded && conn.connectStartedAt > 0
  );
}
export function canSkipFirstOpenRefresh(
  state: CachedQueryState,
  conn: StreamConnectionInfo | undefined | null,
  now: number,
  maxAgeMs: number = FIRST_OPEN_FRESH_MS,
): boolean {
  if (!state || !conn || !isFirstStreamConnection(conn)) return false;
  if (state.status !== 'success' || state.isInvalidated) return false;
  const updatedAt = Number(state.dataUpdatedAt || 0);
  if (!updatedAt || updatedAt < conn.connectStartedAt) return false;
  return now - updatedAt <= maxAgeMs;
}
