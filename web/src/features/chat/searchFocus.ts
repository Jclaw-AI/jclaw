export type SearchFocusPost = {
  id: string;
  rootId?: string;
};
export type SearchFocusResolution =
  | {
      status: 'load';
      loadId: string;
    }
  | {
      status: 'main';
      anchorId: string;
    }
  | {
      status: 'thread';
      anchorId: string;
      threadRootId: string;
    };
export function resolveSearchFocus(
  posts: SearchFocusPost[],
  mainPostIds: ReadonlySet<string>,
  targetId: string,
): SearchFocusResolution {
  if (mainPostIds.has(targetId)) return {status: 'main', anchorId: targetId};
  const target = posts.find((post) => post.id === targetId);
  if (!target) return {status: 'load', loadId: targetId};
  const rootId = target.rootId || '';
  if (rootId && mainPostIds.has(rootId))
    return {status: 'thread', anchorId: rootId, threadRootId: rootId};
  if (rootId && !posts.some((post) => post.id === rootId)) return {status: 'load', loadId: rootId};
  return {status: 'main', anchorId: targetId};
}
