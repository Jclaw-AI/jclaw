export type JumpToLatestMetrics = {
  offset: number;
  contentHeight: number;
  viewportHeight: number;
};
export type JumpToLatestState = {
  far: boolean;
  near: boolean;
  pending: number;
};
export const JUMP_FAR_MIN_GAP = 200;
export const JUMP_FAR_VIEWPORT_RATIO = 0.75;
export function bottomGap(metrics: JumpToLatestMetrics): number {
  const offset = Math.max(0, Number(metrics.offset) || 0);
  const contentHeight = Math.max(0, Number(metrics.contentHeight) || 0);
  const viewportHeight = Math.max(0, Number(metrics.viewportHeight) || 0);
  return Math.max(0, contentHeight - offset - viewportHeight);
}
export function isFarFromBottom(metrics: JumpToLatestMetrics): boolean {
  const viewportHeight = Math.max(0, Number(metrics.viewportHeight) || 0);
  if (viewportHeight <= 0) return false;
  return bottomGap(metrics) >= Math.max(JUMP_FAR_MIN_GAP, viewportHeight * JUMP_FAR_VIEWPORT_RATIO);
}
export function countUnseenTail<
  T extends {
    id: string;
  },
>(items: ReadonlyArray<T>, lastSeenId: string, isOwn: (item: T) => boolean): number {
  if (!items.length || !lastSeenId) return 0;
  let index = -1;
  for (let i = items.length - 1; i >= 0; i -= 1) {
    if (items[i]?.id === lastSeenId) {
      index = i;
      break;
    }
  }
  if (index < 0) return 0;
  let count = 0;
  for (let i = index + 1; i < items.length; i += 1) {
    const item = items[i];
    if (item && !isOwn(item)) count += 1;
  }
  return count;
}
export function shouldShowJumpToLatest(state: JumpToLatestState): boolean {
  if (state.near) return false;
  return state.far || state.pending > 0;
}
export function formatJumpBadge(pending: number): string {
  const n = Math.max(0, Math.floor(Number(pending) || 0));
  return n > 99 ? '99+' : String(n);
}
