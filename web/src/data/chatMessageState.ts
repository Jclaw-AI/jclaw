export type RawChatPost = Record<string, any>;
export type ChatMessageCache = {
  posts: RawChatPost[];
  cursor: number;
  hasOlder?: boolean;
};
export type ChatMessagePage = {
  posts?: RawChatPost[];
  now?: number;
};
export const CHAT_CURSOR_OVERLAP_MS = 3000;
export const CHAT_HISTORY_PAGE_SIZE = 30;
export const CHAT_ATTACHMENT_INITIAL_PREFETCH_LIMIT = 12;
export function chatAttachmentSizeBytes(
  attachment: Record<string, any> | undefined,
): number | undefined {
  if (!attachment) return undefined;
  const candidates = [
    attachment.size_bytes,
    attachment.sizeBytes,
    attachment.file_size,
    attachment.fileSize,
    attachment.content_length,
    attachment.contentLength,
    attachment.size,
  ];
  for (const candidate of candidates) {
    const size = Number(candidate);
    if (Number.isFinite(size) && size > 0) return size;
  }
  return undefined;
}
export function attachmentPrefetchPostIds(
  previous: ChatMessageCache | undefined,
  merged: ChatMessageCache | undefined,
  realtimePostIds: readonly string[] = [],
): Set<string> {
  const eligible = new Set(realtimePostIds.map((id) => String(id || '').trim()).filter(Boolean));
  if (!previous?.posts?.length) {
    const recentAttachments = (merged?.posts || [])
      .filter((post) => Array.isArray(post?.attachments) && post.attachments.length > 0)
      .sort((a, b) => (Number(b?.create_at) || 0) - (Number(a?.create_at) || 0))
      .slice(0, CHAT_ATTACHMENT_INITIAL_PREFETCH_LIMIT);
    for (const post of recentAttachments) {
      const id = String(post?.id || '').trim();
      if (id) eligible.add(id);
    }
    return eligible;
  }
  const previousIds = new Set(
    previous.posts.map((post) => String(post?.id || '').trim()).filter(Boolean),
  );
  const previousLatestAt = previous.posts.reduce(
    (latest, post) => Math.max(latest, Number(post?.create_at) || 0),
    0,
  );
  for (const post of merged?.posts || []) {
    const id = String(post?.id || '').trim();
    const createdAt = Number(post?.create_at) || 0;
    if (id && !previousIds.has(id) && createdAt > previousLatestAt) eligible.add(id);
  }
  return eligible;
}
export const AGENTIC_PROGRESS_KIND = 'agentic_progress';
export const CHAT_AGENTIC_REFETCH_INTERVAL_MS = 1000;
export function chatPostKind(post: RawChatPost): string {
  return String(post?.props?.kind || '').trim();
}
export function chatPostVersionAt(post: RawChatPost): number {
  return Math.max(
    Number(post?.update_at) || 0,
    Number(post?.edit_at) || 0,
    Number(post?.create_at) || 0,
  );
}
export function isDeletedChatPost(post: RawChatPost): boolean {
  return (Number(post?.delete_at) || 0) > 0;
}
export function isEmptyAgenticProgressPost(post: RawChatPost): boolean {
  if (chatPostKind(post) !== AGENTIC_PROGRESS_KIND) return false;
  if (String(post?.message || '').trim()) return false;
  const hasFiles =
    (Array.isArray(post?.attachments) && post.attachments.length > 0) ||
    (Array.isArray(post?.file_ids) && post.file_ids.length > 0);
  return !hasFiles;
}
export function shouldDropChatPost(post: RawChatPost): boolean {
  return isDeletedChatPost(post) || isEmptyAgenticProgressPost(post);
}
const AGENTIC_PROGRESS_ACTIVE_MS = 10 * 60000;
export function hasAgenticProgressPost(cache?: ChatMessageCache, now = Date.now()): boolean {
  return (cache?.posts || []).some((post) => {
    if (chatPostKind(post) !== AGENTIC_PROGRESS_KIND) return false;
    const ts = Number(post?.update_at) || Number(post?.create_at) || 0;
    return ts > 0 && now - ts < AGENTIC_PROGRESS_ACTIVE_MS;
  });
}
export function createClientMessageId(): string {
  const cryptoApi = typeof globalThis !== 'undefined' ? globalThis.crypto : undefined;
  if (cryptoApi && typeof cryptoApi.randomUUID === 'function') return cryptoApi.randomUUID();
  return `jclaw-${Date.now()}-${Math.random().toString(36).slice(2, 12)}`;
}
export function clientMessageIdOf(post: RawChatPost): string {
  return String(post?.client_msg_id || post?.props?.jclaw_client_msg_id || '').trim();
}
function postsMatch(left: RawChatPost, right: RawChatPost): boolean {
  const leftID = String(left?.id || '').trim();
  const rightID = String(right?.id || '').trim();
  if (leftID && rightID && leftID === rightID) return true;
  const leftClientID = clientMessageIdOf(left);
  const rightClientID = clientMessageIdOf(right);
  return !!leftClientID && !!rightClientID && leftClientID === rightClientID;
}
function mergePostVersion(existing: RawChatPost, next: RawChatPost): RawChatPost {
  if (!next?.props?.jclaw_realtime_preview) return next;
  return {
    ...existing,
    ...next,
    props: {...(existing?.props || {}), ...(next?.props || {})},
  };
}
export function canonicalizeChatPosts(posts: RawChatPost[]): RawChatPost[] {
  const canonical: RawChatPost[] = [];
  for (const post of posts || []) {
    const matches: number[] = [];
    canonical.forEach((existing, index) => {
      if (postsMatch(existing, post)) matches.push(index);
    });
    if (!matches.length) {
      canonical.push(post);
      continue;
    }
    canonical[matches[0]] = mergePostVersion(canonical[matches[0]], post);
    for (let i = matches.length - 1; i >= 1; i -= 1) canonical.splice(matches[i], 1);
  }
  return canonical;
}
export function nextChatSince(cache?: ChatMessageCache): number | undefined {
  if (!cache?.cursor) return undefined;
  return Math.max(1, cache.cursor - CHAT_CURSOR_OVERLAP_MS);
}
export function chatMessagesSince(
  cache: ChatMessageCache | undefined,
  refreshLatestPage = false,
): number | undefined {
  return refreshLatestPage ? undefined : nextChatSince(cache);
}
export function oldestChatPostId(cache?: ChatMessageCache): string | undefined {
  const post = cache?.posts.find((item) => {
    const id = String(item?.id || '').trim();
    return id && !id.startsWith('pending:') && !item?.__optimistic;
  });
  return post ? String(post.id).trim() : undefined;
}
export function hasUnresolvedRealtimePreview(cache?: ChatMessageCache): boolean {
  return (cache?.posts || []).some((post) => post?.props?.jclaw_realtime_preview === true);
}
export function shouldInsertRealtimePost(info: {
  channelId?: string;
  postId?: string;
  hasFiles?: boolean;
}): boolean {
  return !!info.channelId && !!info.postId && !info.hasFiles;
}
export function mergeChatMessagePage(
  previous: ChatMessageCache | undefined,
  page: ChatMessagePage | undefined,
): ChatMessageCache {
  const existing = canonicalizeChatPosts([...(previous?.posts || []), ...(page?.posts || [])]);
  const posts = existing
    .filter((post) => !shouldDropChatPost(post))
    .map((post, index) => ({post, index}))
    .sort((a, b) => {
      const timeDiff = (Number(a.post?.create_at) || 0) - (Number(b.post?.create_at) || 0);
      return timeDiff || a.index - b.index;
    })
    .map((item) => item.post);
  const newestIncomingPost = (page?.posts || []).reduce(
    (max, post) => Math.max(max, chatPostVersionAt(post)),
    0,
  );
  return {
    posts,
    cursor: Math.max(previous?.cursor || 0, Number(page?.now) || 0, newestIncomingPost),
    hasOlder: previous?.hasOlder,
  };
}
export function mergeInitialChatMessagePage(
  previous: ChatMessageCache | undefined,
  page: ChatMessagePage | undefined,
  pageSize = CHAT_HISTORY_PAGE_SIZE,
): ChatMessageCache {
  const merged = mergeChatMessagePage(previous, page);
  return {
    ...merged,
    hasOlder: (page?.posts?.length || 0) >= pageSize && !!oldestChatPostId(merged),
  };
}
export function mergeOlderChatMessagePage(
  previous: ChatMessageCache,
  page: ChatMessagePage | undefined,
  pageSize = CHAT_HISTORY_PAGE_SIZE,
): ChatMessageCache {
  const merged = mergeChatMessagePage(previous, page);
  const added = merged.posts.length - previous.posts.length;
  return {
    ...merged,
    cursor: previous.cursor,
    hasOlder: (page?.posts?.length || 0) >= pageSize && added > 0,
  };
}
export function mergeChatMessagePageAfterRequest(
  requestStart: ChatMessageCache | undefined,
  current: ChatMessageCache | undefined,
  page: ChatMessagePage | undefined,
): ChatMessageCache {
  return mergeChatMessagePage(current || requestStart, page);
}
export function upsertOptimisticPost(
  cache: ChatMessageCache | undefined,
  post: RawChatPost,
): ChatMessageCache {
  const clientID = clientMessageIdOf(post);
  const posts = [...(cache?.posts || [])];
  const index = clientID ? posts.findIndex((item) => clientMessageIdOf(item) === clientID) : -1;
  if (index >= 0) posts[index] = {...posts[index], ...post};
  else posts.push(post);
  return mergeChatMessagePage({posts, cursor: cache?.cursor || 0}, undefined);
}
export function updateOptimisticPost(
  cache: ChatMessageCache | undefined,
  clientMessageID: string,
  patch: RawChatPost,
): ChatMessageCache | undefined {
  if (!cache) return cache;
  let changed = false;
  const posts = cache.posts.map((post) => {
    if (clientMessageIdOf(post) !== clientMessageID) return post;
    changed = true;
    return {...post, ...patch};
  });
  return changed ? mergeChatMessagePage({posts, cursor: cache.cursor}, undefined) : cache;
}
export function removePostFromChatMessageCache(
  cache: ChatMessageCache | undefined,
  postID: string,
): ChatMessageCache | undefined {
  const id = String(postID || '').trim();
  if (!cache || !id) return cache;
  const posts = cache.posts.filter((post) => String(post?.id || '') !== id);
  return posts.length === cache.posts.length ? cache : {...cache, posts};
}
