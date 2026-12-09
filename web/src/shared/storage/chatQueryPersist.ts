import type {QueryClient} from '@tanstack/react-query';
import {canonicalizeChatPosts} from '../../data/chatMessageState.ts';
type LegacyPersistStorage = {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
  key(index: number): string | null;
  readonly length: number;
};
type PersistedEntry = {
  queryKey: unknown[];
  data: unknown;
  updatedAt: number;
};
type PersistedMessageEntry = PersistedEntry & {
  channelId: string;
  latestAt: number;
};
type PersistedChatCache = {
  v: number;
  savedAt: number;
  username: string;
  scope: string;
  channels?: PersistedEntry;
  colleagues?: PersistedEntry;
  messages: PersistedMessageEntry[];
};
export const CHAT_QUERY_CACHE_VERSION = 3;
const CACHE_KEY_PREFIX = 'jclaw.chat-query-cache.v2';
const CACHE_DATABASE_NAME = 'jclaw-chat-cache';
const CACHE_DATABASE_STORE = 'snapshots';
const MAX_AGE_MS = 30 * 24 * 60 * 60 * 1000;
const SAVE_DEBOUNCE_MS = 1200;
const SAVE_MIN_INTERVAL_MS = 8000;
const MAX_CHANNELS = 80;
const MAX_MESSAGE_CHANNELS = 60;
const MAX_POSTS_PER_CHANNEL = 180;
const MAX_TOTAL_POSTS = 3000;
const MAX_STORAGE_CHARS = 4200000;
function normalizedUsername(value: unknown): string {
  return String(value || '')
    .trim()
    .toLowerCase();
}
function getLegacyStorage(): LegacyPersistStorage | null {
  try {
    const storage = (
      globalThis as unknown as {
        localStorage?: LegacyPersistStorage;
      }
    ).localStorage;
    if (!storage) return null;
    const testKey = `${CACHE_KEY_PREFIX}:probe`;
    storage.setItem(testKey, '1');
    storage.removeItem(testKey);
    return storage;
  } catch {
    return null;
  }
}
let databasePromise: Promise<IDBDatabase | null> | null = null;
function getCacheDatabase(): Promise<IDBDatabase | null> {
  if (databasePromise) return databasePromise;
  databasePromise = new Promise((resolve) => {
    const factory = (
      globalThis as unknown as {
        indexedDB?: IDBFactory;
      }
    ).indexedDB;
    if (!factory) {
      resolve(null);
      return;
    }
    try {
      const request = factory.open(CACHE_DATABASE_NAME, 1);
      request.onupgradeneeded = () => {
        const database = request.result;
        if (!database.objectStoreNames.contains(CACHE_DATABASE_STORE)) {
          database.createObjectStore(CACHE_DATABASE_STORE);
        }
      };
      request.onsuccess = () => resolve(request.result);
      request.onerror = () => resolve(null);
      request.onblocked = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
  return databasePromise;
}
async function indexedDBGet(key: string): Promise<string | null> {
  const database = await getCacheDatabase();
  if (!database) return null;
  return new Promise((resolve) => {
    try {
      const request = database
        .transaction(CACHE_DATABASE_STORE, 'readonly')
        .objectStore(CACHE_DATABASE_STORE)
        .get(key);
      request.onsuccess = () => resolve(typeof request.result === 'string' ? request.result : null);
      request.onerror = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
}
async function indexedDBSet(key: string, value: string): Promise<boolean> {
  const database = await getCacheDatabase();
  if (!database) return false;
  return new Promise((resolve) => {
    try {
      const transaction = database.transaction(CACHE_DATABASE_STORE, 'readwrite');
      transaction.objectStore(CACHE_DATABASE_STORE).put(value, key);
      transaction.oncomplete = () => resolve(true);
      transaction.onerror = () => resolve(false);
      transaction.onabort = () => resolve(false);
    } catch {
      resolve(false);
    }
  });
}
async function indexedDBRemove(key: string): Promise<void> {
  const database = await getCacheDatabase();
  if (!database) return;
  await new Promise<void>((resolve) => {
    try {
      const transaction = database.transaction(CACHE_DATABASE_STORE, 'readwrite');
      transaction.objectStore(CACHE_DATABASE_STORE).delete(key);
      transaction.oncomplete = () => resolve();
      transaction.onerror = () => resolve();
      transaction.onabort = () => resolve();
    } catch {
      resolve();
    }
  });
}
async function indexedDBKeys(): Promise<string[]> {
  const database = await getCacheDatabase();
  if (!database) return [];
  return new Promise((resolve) => {
    try {
      const request = database
        .transaction(CACHE_DATABASE_STORE, 'readonly')
        .objectStore(CACHE_DATABASE_STORE)
        .getAllKeys();
      request.onsuccess = () =>
        resolve(request.result.map((key) => String(key || '')).filter(Boolean));
      request.onerror = () => resolve([]);
    } catch {
      resolve([]);
    }
  });
}
async function persistedGetItem(key: string): Promise<string | null> {
  const indexedValue = await indexedDBGet(key);
  if (indexedValue) return indexedValue;
  const legacyStorage = getLegacyStorage();
  const legacyValue = legacyStorage?.getItem(key) || null;
  if (!legacyValue) return null;
  if (await indexedDBSet(key, legacyValue)) legacyStorage?.removeItem(key);
  return legacyValue;
}
async function persistedSetItem(key: string, value: string): Promise<void> {
  const legacyStorage = getLegacyStorage();
  if (await indexedDBSet(key, value)) {
    legacyStorage?.removeItem(key);
    return;
  }
  legacyStorage?.setItem(key, value);
}
async function persistedRemoveItem(key: string): Promise<void> {
  await indexedDBRemove(key);
  getLegacyStorage()?.removeItem(key);
}
async function persistedKeys(): Promise<string[]> {
  const keys = new Set(await indexedDBKeys());
  const legacyStorage = getLegacyStorage();
  if (legacyStorage) {
    for (let index = 0; index < legacyStorage.length; index += 1) {
      const key = legacyStorage.key(index);
      if (key) keys.add(key);
    }
  }
  return [...keys];
}
function scopeKey(): string {
  try {
    const loc = (
      globalThis as unknown as {
        location?: {
          origin?: string;
        };
      }
    ).location;
    return loc?.origin || 'native';
  } catch {
    return 'native';
  }
}
function hashPart(value: string): string {
  let hash = 5381;
  for (let i = 0; i < value.length; i += 1) hash = ((hash << 5) + hash) ^ value.charCodeAt(i);
  return (hash >>> 0).toString(36);
}
function storageKey(username: string): string {
  return `${CACHE_KEY_PREFIX}:${hashPart(scopeKey())}:${hashPart(normalizedUsername(username))}`;
}
function queryHead(queryKey: unknown): string {
  return Array.isArray(queryKey) ? String(queryKey[0] || '') : '';
}
function isChatMessagesQueryKey(queryKey: unknown): queryKey is ['chat-msgs', string] {
  return (
    Array.isArray(queryKey) &&
    queryKey[0] === 'chat-msgs' &&
    typeof queryKey[1] === 'string' &&
    !!queryKey[1]
  );
}
export function isPersistableChatQueryKey(queryKey: unknown): boolean {
  const head = queryHead(queryKey);
  return head === 'chat-channels' || head === 'colleagues' || isChatMessagesQueryKey(queryKey);
}
function jsonClone<T>(value: T): T | undefined {
  if (value == null) return undefined;
  try {
    return JSON.parse(JSON.stringify(value)) as T;
  } catch {
    return undefined;
  }
}
function numberField(value: unknown): number {
  const next = Number(value || 0);
  return Number.isFinite(next) ? next : 0;
}
function postTimestamp(post: unknown): number {
  const p = post as Record<string, unknown>;
  return numberField(p?.create_at) || numberField(p?.createAt);
}
function latestPostAt(data: unknown): number {
  const posts: unknown[] = Array.isArray(
    (
      data as {
        posts?: unknown[];
      }
    )?.posts,
  )
    ? (
        data as {
          posts: unknown[];
        }
      ).posts
    : [];
  return posts.reduce<number>((max, post) => Math.max(max, postTimestamp(post)), 0);
}
function stripVolatilePost(post: unknown): unknown | null {
  const source = post as Record<string, unknown>;
  if (source?.__optimistic && source?.__delivery !== 'sent') return null;
  const cloned = jsonClone(source);
  if (!cloned) return null;
  delete (cloned as Record<string, unknown>).__retry;
  delete (cloned as Record<string, unknown>).__delivery;
  delete (cloned as Record<string, unknown>).__optimistic;
  return cloned;
}
export function trimChatMessageCacheForStorage(
  data: unknown,
  maxPosts = MAX_POSTS_PER_CHANNEL,
): unknown | undefined {
  const source = data as {
    posts?: unknown[];
    cursor?: unknown;
    hasOlder?: unknown;
  };
  if (!source || typeof source !== 'object' || !Array.isArray(source.posts)) return jsonClone(data);
  const posts = source.posts
    .slice(-maxPosts)
    .map(stripVolatilePost)
    .filter((post): post is unknown => !!post);
  const cloned = jsonClone(source) as Record<string, unknown> | undefined;
  if (!cloned) return undefined;
  cloned.posts = canonicalizeChatPosts(posts as Record<string, unknown>[]);
  cloned.cursor = numberField(source.cursor);
  if (source.posts.length > maxPosts) cloned.hasOlder = true;
  return cloned;
}
function trimChannelsDataForStorage(
  data: unknown,
  maxChannels = MAX_CHANNELS,
): unknown | undefined {
  const cloned = jsonClone(data) as Record<string, unknown> | undefined;
  if (!cloned) return undefined;
  const channels = cloned?.channels;
  if (!Array.isArray(channels) || channels.length <= maxChannels) return cloned;
  const keep = new Set(
    [...channels]
      .sort((a, b) => numberField(b?.last_post_at) - numberField(a?.last_post_at))
      .slice(0, maxChannels)
      .map((channel) => String(channel?.id || channel?.channel_id || ''))
      .filter(Boolean),
  );
  cloned.channels = channels.filter((channel) =>
    keep.has(String(channel?.id || channel?.channel_id || '')),
  );
  return cloned;
}
function buildEntry(
  query: any,
  data: unknown,
  queryKey = query.queryKey,
): PersistedEntry | undefined {
  if (data == null) return undefined;
  return {
    queryKey: Array.isArray(queryKey) ? queryKey : [],
    data,
    updatedAt: numberField(query?.state?.dataUpdatedAt) || Date.now(),
  };
}
function compactSnapshot(snapshot: PersistedChatCache, attempt: number): PersistedChatCache {
  const postsLimit = attempt === 0 ? 100 : attempt === 1 ? 60 : 30;
  const messageLimit = attempt === 0 ? 40 : attempt === 1 ? 24 : 12;
  return {
    ...snapshot,
    channels: snapshot.channels
      ? {...snapshot.channels, data: trimChannelsDataForStorage(snapshot.channels.data, 50)}
      : undefined,
    messages: snapshot.messages.slice(0, messageLimit).flatMap((message) => {
      const data = trimChatMessageCacheForStorage(message.data, postsLimit);
      const posts = (
        data as {
          posts?: unknown[];
        }
      )?.posts;
      return Array.isArray(posts) && posts.length ? [{...message, data}] : [];
    }),
  };
}
export function buildChatQueryCacheSnapshot(
  client: QueryClient,
  username: string,
): PersistedChatCache | null {
  const user = normalizedUsername(username);
  if (!user) return null;
  const queries = client.getQueryCache().findAll() as any[];
  let channels: PersistedEntry | undefined;
  let colleagues: PersistedEntry | undefined;
  const messages: PersistedMessageEntry[] = [];
  queries.forEach((query) => {
    if (query?.state?.status !== 'success' || !isPersistableChatQueryKey(query?.queryKey)) return;
    if (queryHead(query.queryKey) === 'chat-channels') {
      channels = buildEntry(query, trimChannelsDataForStorage(query.state.data), ['chat-channels']);
      return;
    }
    if (queryHead(query.queryKey) === 'colleagues') {
      colleagues = buildEntry(query, jsonClone(query.state.data), ['colleagues']);
      return;
    }
    if (!isChatMessagesQueryKey(query.queryKey)) return;
    const data = trimChatMessageCacheForStorage(query.state.data);
    const posts = (
      data as {
        posts?: unknown[];
      }
    )?.posts;
    if (!Array.isArray(posts) || !posts.length) return;
    messages.push({
      ...buildEntry(query, data, query.queryKey)!,
      channelId: query.queryKey[1],
      latestAt: latestPostAt(data),
    });
  });
  messages.sort((a, b) => Math.max(b.latestAt, b.updatedAt) - Math.max(a.latestAt, a.updatedAt));
  let totalPosts = 0;
  const trimmedMessages = messages.slice(0, MAX_MESSAGE_CHANNELS).flatMap((message) => {
    const data = message.data as {
      posts?: unknown[];
    };
    const posts = Array.isArray(data.posts) ? data.posts : [];
    if (!posts.length || totalPosts >= MAX_TOTAL_POSTS) return [];
    const remaining = MAX_TOTAL_POSTS - totalPosts;
    const nextPosts = posts.slice(-remaining);
    totalPosts += nextPosts.length;
    return [{...message, data: {...data, posts: nextPosts}}];
  });
  if (!channels && !colleagues && !trimmedMessages.length) return null;
  return {
    v: CHAT_QUERY_CACHE_VERSION,
    savedAt: Date.now(),
    username: user,
    scope: scopeKey(),
    channels,
    colleagues,
    messages: trimmedMessages,
  };
}
async function writeSnapshot(key: string, snapshot: PersistedChatCache): Promise<boolean> {
  let next = snapshot;
  for (let attempt = 0; attempt < 4; attempt += 1) {
    try {
      const raw = JSON.stringify(next);
      if (raw.length > MAX_STORAGE_CHARS) {
        next = compactSnapshot(next, attempt);
        continue;
      }
      await persistedSetItem(key, raw);
      return true;
    } catch {
      next = compactSnapshot(next, attempt);
    }
  }
  return false;
}
async function readSnapshot(username: string): Promise<PersistedChatCache | null> {
  const key = storageKey(username);
  const raw = await persistedGetItem(key);
  if (!raw) return null;
  try {
    const saved = JSON.parse(raw) as PersistedChatCache;
    if (
      saved?.v !== CHAT_QUERY_CACHE_VERSION ||
      saved.username !== normalizedUsername(username) ||
      Date.now() - numberField(saved.savedAt) > MAX_AGE_MS
    ) {
      await persistedRemoveItem(key);
      return null;
    }
    return saved;
  } catch {
    await persistedRemoveItem(key);
    return null;
  }
}
export async function restoreChatQueryCache(
  client: QueryClient,
  username: string,
): Promise<boolean> {
  const snapshot = await readSnapshot(username);
  if (!snapshot) return false;
  const setData = client.setQueryData.bind(client) as unknown as (
    queryKey: unknown[],
    updater: unknown,
    options?: {
      updatedAt?: number;
    },
  ) => void;
  const restoreEntry = (entry?: PersistedEntry) => {
    if (!entry?.queryKey?.length || entry.data == null) return;
    const data = isChatMessagesQueryKey(entry.queryKey)
      ? trimChatMessageCacheForStorage(entry.data)
      : entry.data;
    if (data == null) return;
    setData(entry.queryKey, data, {updatedAt: entry.updatedAt || snapshot.savedAt});
  };
  restoreEntry(snapshot.channels);
  restoreEntry(snapshot.colleagues);
  snapshot.messages.forEach(restoreEntry);
  client.invalidateQueries({queryKey: ['chat-channels']});
  client.invalidateQueries({queryKey: ['colleagues']});
  client.invalidateQueries({queryKey: ['chat-msgs']});
  return true;
}
export async function clearChatQueryCacheStorage(username?: string): Promise<void> {
  if (username) {
    await persistedRemoveItem(storageKey(username));
    return;
  }
  const keys = (await persistedKeys()).filter((key) => key.startsWith(CACHE_KEY_PREFIX));
  await Promise.all(keys.map(persistedRemoveItem));
}
export function attachChatQueryPersist(client: QueryClient, username: string): () => void {
  const user = normalizedUsername(username);
  if (!user) return () => undefined;
  const key = storageKey(user);
  let timer: ReturnType<typeof setTimeout> | null = null;
  let lastFlushAt = 0;
  let disposed = false;
  const flush = () => {
    if (timer) {
      clearTimeout(timer);
      timer = null;
    }
    if (disposed) return;
    lastFlushAt = Date.now();
    const snapshot = buildChatQueryCacheSnapshot(client, user);
    if (!snapshot) return;
    writeSnapshot(key, snapshot).catch(() => undefined);
  };
  const schedule = () => {
    if (timer || disposed) return;
    const wait = Math.max(SAVE_DEBOUNCE_MS, SAVE_MIN_INTERVAL_MS - (Date.now() - lastFlushAt));
    timer = setTimeout(flush, wait);
  };
  const unsubscribe = client.getQueryCache().subscribe((event) => {
    if (isPersistableChatQueryKey(event?.query?.queryKey)) schedule();
  });
  const onPageHide = () => flush();
  const onVisibility = () => {
    const doc = (
      globalThis as unknown as {
        document?: {
          visibilityState?: string;
        };
      }
    ).document;
    if (doc?.visibilityState === 'hidden') flush();
  };
  const win = globalThis as unknown as {
    addEventListener?: (name: string, listener: () => void) => void;
    removeEventListener?: (name: string, listener: () => void) => void;
    document?: {
      addEventListener?: (name: string, listener: () => void) => void;
      removeEventListener?: (name: string, listener: () => void) => void;
    };
  };
  win.addEventListener?.('pagehide', onPageHide);
  win.document?.addEventListener?.('visibilitychange', onVisibility);
  return () => {
    flush();
    disposed = true;
    unsubscribe();
    win.removeEventListener?.('pagehide', onPageHide);
    win.document?.removeEventListener?.('visibilitychange', onVisibility);
  };
}
