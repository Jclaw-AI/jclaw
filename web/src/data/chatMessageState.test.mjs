import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {
  chatPostVersionAt,
  attachmentPrefetchPostIds,
  chatAttachmentSizeBytes,
  hasAgenticProgressPost,
  isEmptyAgenticProgressPost,
  mergeInitialChatMessagePage,
  hasUnresolvedRealtimePreview,
  mergeChatMessagePage,
  mergeOlderChatMessagePage,
  mergeChatMessagePageAfterRequest,
  chatMessagesSince,
  nextChatSince,
  oldestChatPostId,
  removePostFromChatMessageCache,
  shouldInsertRealtimePost,
  updateOptimisticPost,
  upsertOptimisticPost,
} from './chatMessageState.ts';
import {fitChatImageSize} from '../shared/chat/imageSize.ts';
import {
  CHAT_QUERY_CACHE_VERSION,
  isPersistableChatQueryKey,
  restoreChatQueryCache,
  trimChatMessageCacheForStorage,
} from '../shared/storage/chatQueryPersist.ts';
import {CHAT_RECALL_WINDOW_MS, isRecallWithinWindow} from '../shared/chat/messagePolicy.ts';
test('rejects the previous chat identity cache schema before hydrating queries', async (t) => {
  const previousStorage = globalThis.localStorage;
  const removedKeys = [];
  const staleSnapshot = JSON.stringify({
    v: CHAT_QUERY_CACHE_VERSION - 1,
    savedAt: Date.now(),
    username: 'alice',
    scope: 'native',
    channels: {
      queryKey: ['chat-channels'],
      data: {channels: [{id: 'opaque', type: 'D', name: 'uid-a__uid-b'}]},
      updatedAt: Date.now(),
    },
    colleagues: {
      queryKey: ['colleagues'],
      data: {members: [{username: 'canary-platform'}]},
      updatedAt: Date.now(),
    },
    messages: [],
  });
  const storage = {
    getItem: (key) => (key.endsWith(':probe') ? null : staleSnapshot),
    setItem: () => undefined,
    removeItem: (key) => removedKeys.push(key),
    key: () => null,
    length: 1,
  };
  Object.defineProperty(globalThis, 'localStorage', {value: storage, configurable: true});
  t.after(() => {
    if (previousStorage === undefined) delete globalThis.localStorage;
    else
      Object.defineProperty(globalThis, 'localStorage', {
        value: previousStorage,
        configurable: true,
      });
  });
  const queryData = new Map();
  const client = {
    setQueryData: (queryKey, value) => queryData.set(JSON.stringify(queryKey), value),
    getQueryData: (queryKey) => queryData.get(JSON.stringify(queryKey)),
    invalidateQueries: () => undefined,
  };
  assert.equal(await restoreChatQueryCache(client, 'alice'), false);
  assert.equal(client.getQueryData(['chat-channels']), undefined);
  assert.equal(client.getQueryData(['colleagues']), undefined);
  assert.equal(
    removedKeys.some((key) => !key.endsWith(':probe')),
    true,
  );
});
test('merges incremental pages, de-duplicates posts, and advances the cursor', () => {
  const initial = mergeChatMessagePage(undefined, {
    posts: [
      {id: 'p2', create_at: 200, message: 'two'},
      {id: 'p1', create_at: 100, message: 'one'},
    ],
    now: 250,
  });
  const next = mergeChatMessagePage(initial, {
    posts: [
      {id: 'p2', create_at: 200, message: 'two updated'},
      {id: 'p3', create_at: 300, message: 'three'},
    ],
    now: 350,
  });
  assert.deepEqual(
    next.posts.map((post) => post.id),
    ['p1', 'p2', 'p3'],
  );
  assert.equal(next.posts[1].message, 'two updated');
  assert.equal(next.cursor, 350);
  assert.equal(nextChatSince(next), 1);
});
test('attachment prefetch catches up a bounded recent attachment window and offline deltas', () => {
  const initialHistory = {
    posts: [
      {id: 'old-1', create_at: 100, attachments: [{file_id: 'one'}]},
      {id: 'old-2', create_at: 200, attachments: [{file_id: 'two'}]},
    ],
    cursor: 200,
  };
  assert.deepEqual([...attachmentPrefetchPostIds(undefined, initialHistory)], ['old-2', 'old-1']);
  const afterReconnect = {
    posts: [...initialHistory.posts, {id: 'offline-new', create_at: 300}],
    cursor: 300,
  };
  assert.deepEqual([...attachmentPrefetchPostIds(initialHistory, afterReconnect)], ['offline-new']);
});
test('normalizes attachment byte sizes from legacy and current payload fields', () => {
  assert.equal(chatAttachmentSizeBytes({size_bytes: '1024'}), 1024);
  assert.equal(chatAttachmentSizeBytes({fileSize: 2048}), 2048);
  assert.equal(chatAttachmentSizeBytes({content_length: 4096}), 4096);
  assert.equal(chatAttachmentSizeBytes({size: 8192}), 8192);
  assert.equal(chatAttachmentSizeBytes({size_bytes: 0}), undefined);
});
test('explicit realtime post remains eligible after its preview entered cache', () => {
  const withPreview = {
    posts: [{id: 'realtime-1', create_at: 300, props: {jclaw_realtime_preview: true}}],
    cursor: 300,
  };
  assert.deepEqual(
    [...attachmentPrefetchPostIds(withPreview, withPreview, ['realtime-1'])],
    ['realtime-1'],
  );
});
test('detects realtime preview posts that require an authoritative history refresh', () => {
  assert.equal(
    hasUnresolvedRealtimePreview({
      cursor: 200,
      posts: [{id: 'file-post', props: {jclaw_realtime_preview: true}}],
    }),
    true,
  );
  assert.equal(
    hasUnresolvedRealtimePreview({
      cursor: 200,
      posts: [{id: 'full-post', attachments: [{kind: 'image'}]}],
    }),
    false,
  );
});
test('does not insert attachment notification previews as chat message bodies', () => {
  assert.equal(
    shouldInsertRealtimePost({
      channelId: 'channel-1',
      postId: 'image-post',
      hasFiles: true,
    }),
    false,
  );
  assert.equal(
    shouldInsertRealtimePost({
      channelId: 'channel-1',
      postId: 'text-post',
      hasFiles: false,
    }),
    true,
  );
});
test('fits chat images inside WeChat-style bounds without changing their aspect ratio', () => {
  assert.deepEqual(fitChatImageSize(1200, 800), {width: 220, height: 147});
  assert.deepEqual(fitChatImageSize(800, 1200), {width: 173, height: 260});
  assert.deepEqual(fitChatImageSize(50, 50), {width: 120, height: 120});
  assert.deepEqual(fitChatImageSize(0, 0), {width: 180, height: 180});
});
test('prepends older history without advancing the incremental cursor', () => {
  const initial = mergeInitialChatMessagePage(undefined, {
    posts: Array.from({length: 30}, (_, index) => ({
      id: `recent-${index + 1}`,
      create_at: 1000 + index,
    })),
    now: 5000,
  });
  const withPending = upsertOptimisticPost(initial, {
    id: 'pending:client-new',
    client_msg_id: 'client-new',
    create_at: 9000,
    __optimistic: true,
  });
  const older = mergeOlderChatMessagePage(withPending, {
    posts: [
      {id: 'old-1', create_at: 100},
      {id: 'old-2', create_at: 200},
    ],
    now: 8000,
  });
  assert.equal(initial.hasOlder, true);
  assert.equal(oldestChatPostId(withPending), 'recent-1');
  assert.deepEqual(
    older.posts.slice(0, 2).map((post) => post.id),
    ['old-1', 'old-2'],
  );
  assert.equal(older.cursor, 5000);
  assert.equal(older.hasOlder, false);
});
test('reconciles an optimistic post by client message id without a duplicate bubble', () => {
  const pending = upsertOptimisticPost(undefined, {
    id: 'pending:client-1',
    client_msg_id: 'client-1',
    create_at: 100,
    message: 'hello',
    __delivery: 'pending',
  });
  const confirmed = mergeChatMessagePage(pending, {
    posts: [
      {
        id: 'post-1',
        client_msg_id: 'client-1',
        create_at: 110,
        message: 'hello',
      },
    ],
    now: 120,
  });
  assert.equal(confirmed.posts.length, 1);
  assert.equal(confirmed.posts[0].id, 'post-1');
  assert.equal(confirmed.posts[0].__delivery, undefined);
});
test('removes stale duplicates already present in the chat cache', () => {
  const cancelled = mergeChatMessagePage(
    {
      cursor: 200,
      posts: [
        {
          id: 'action-post',
          create_at: 100,
          props: {jclaw_assistant_action: {id: 'action-1', status: 'pending', can_act: true}},
        },
        {
          id: 'action-post',
          create_at: 100,
          props: {jclaw_assistant_action: {id: 'action-1', status: 'pending', can_act: true}},
        },
      ],
    },
    {
      posts: [
        {
          id: 'action-post',
          create_at: 100,
          props: {jclaw_assistant_action: {id: 'action-1', status: 'cancelled', can_act: false}},
        },
      ],
      now: 250,
    },
  );
  assert.equal(cancelled.posts.length, 1);
  assert.equal(cancelled.posts[0].props.jclaw_assistant_action.status, 'cancelled');
  assert.equal(cancelled.posts[0].props.jclaw_assistant_action.can_act, false);
});
test('collapses post id and client message id aliases into one server post', () => {
  const reconciled = mergeChatMessagePage(
    {
      cursor: 200,
      posts: [
        {id: 'pending:client-3', client_msg_id: 'client-3', create_at: 100, message: 'optimistic'},
        {id: 'post-3', create_at: 110, message: 'realtime preview'},
      ],
    },
    {
      posts: [{id: 'post-3', client_msg_id: 'client-3', create_at: 110, message: 'server'}],
      now: 250,
    },
  );
  assert.equal(reconciled.posts.length, 1);
  assert.equal(reconciled.posts[0].id, 'post-3');
  assert.equal(reconciled.posts[0].message, 'server');
});
test('keeps structured action props when a realtime preview arrives', () => {
  const merged = mergeChatMessagePage(
    {
      cursor: 100,
      posts: [
        {
          id: 'action-post-2',
          create_at: 100,
          message: 'pending action',
          props: {jclaw_assistant_action: {id: 'action-2', status: 'pending', can_act: true}},
        },
      ],
    },
    {
      posts: [
        {
          id: 'action-post-2',
          create_at: 110,
          message: 'realtime preview',
          props: {jclaw_realtime_preview: true},
        },
      ],
      now: 120,
    },
  );
  assert.equal(merged.posts.length, 1);
  assert.equal(merged.posts[0].message, 'realtime preview');
  assert.equal(merged.posts[0].props.jclaw_assistant_action.status, 'pending');
});
test('keeps a failed optimistic post retryable and updates it in place', () => {
  const pending = upsertOptimisticPost(undefined, {
    id: 'pending:client-2',
    client_msg_id: 'client-2',
    create_at: 100,
    __delivery: 'pending',
  });
  const failed = updateOptimisticPost(pending, 'client-2', {
    __delivery: 'failed',
  });
  const retried = upsertOptimisticPost(failed, {
    id: 'pending:client-2',
    client_msg_id: 'client-2',
    create_at: 100,
    __delivery: 'pending',
  });
  assert.equal(retried.posts.length, 1);
  assert.equal(retried.posts[0].__delivery, 'pending');
});
test('removes a recalled post from the chat message cache', () => {
  const cache = {
    cursor: 200,
    posts: [
      {id: 'keep-1', create_at: 100},
      {id: 'recall-me', create_at: 120},
      {id: 'keep-2', create_at: 140},
    ],
  };
  const next = removePostFromChatMessageCache(cache, 'recall-me');
  assert.deepEqual(
    next?.posts.map((post) => post.id),
    ['keep-1', 'keep-2'],
  );
  assert.equal(next?.cursor, 200);
  assert.equal(removePostFromChatMessageCache(cache, 'missing'), cache);
});
test('does not advance the server cursor from an optimistic client timestamp', () => {
  const initial = mergeChatMessagePage(undefined, {
    posts: [{id: 'server-1', create_at: 5000}],
    now: 5500,
  });
  const optimistic = upsertOptimisticPost(initial, {
    id: 'pending:clock-ahead',
    client_msg_id: 'clock-ahead',
    create_at: 50000,
    __delivery: 'pending',
  });
  const optimisticBeforeFirstFetch = upsertOptimisticPost(undefined, {
    id: 'pending:first',
    client_msg_id: 'first',
    create_at: 50000,
  });
  assert.equal(optimistic.cursor, 5500);
  assert.equal(optimisticBeforeFirstFetch.cursor, 0);
  assert.equal(nextChatSince(optimisticBeforeFirstFetch), undefined);
});
test('accepts recall window timestamps from both server milliseconds and seconds', () => {
  const now = 1700000000000;
  const withinMs = now - CHAT_RECALL_WINDOW_MS + 1000;
  const withinSeconds = Math.floor(withinMs / 1000);
  const tooOldMs = now - CHAT_RECALL_WINDOW_MS - 1;
  assert.equal(isRecallWithinWindow(withinMs, now), true);
  assert.equal(isRecallWithinWindow(withinSeconds, now), true);
  assert.equal(isRecallWithinWindow(tooOldMs, now), false);
});
test('persists only chat cache keys used by the desktop chat runtime', () => {
  assert.equal(isPersistableChatQueryKey(['chat-channels']), true);
  assert.equal(isPersistableChatQueryKey(['chat-msgs', 'channel-1']), true);
  assert.equal(isPersistableChatQueryKey(['colleagues']), true);
  assert.equal(isPersistableChatQueryKey(['chat-msgs']), false);
  assert.equal(isPersistableChatQueryKey(['incoming-calls']), false);
});
test('refreshes the latest page once before resuming persisted-cursor increments', () => {
  const persisted = {
    cursor: 5500,
    posts: [{id: 'old-alert', create_at: 5000, props: {}}],
  };
  assert.equal(chatMessagesSince(persisted, true), undefined);
  assert.equal(chatMessagesSince(persisted, false), 2500);
});
test('always runs the conversation query on mount before trusting a fresh persisted cache', () => {
  const chatSource = readFileSync(new URL('./chat.ts', import.meta.url), 'utf8');
  assert.match(chatSource, /refetchOnMount:\s*'always'/);
  assert.match(chatSource, /chatMessagesSince\(previous, refreshLatestPage\)/);
});
test('trims volatile optimistic posts before writing chat messages to disk', () => {
  const trimmed = trimChatMessageCacheForStorage({
    cursor: 200,
    posts: [
      {id: 'server-1', create_at: 100, message: 'ok'},
      {
        id: 'pending-1',
        create_at: 110,
        message: 'wait',
        __optimistic: true,
        __delivery: 'pending',
        __retry: {message: 'wait'},
      },
      {
        id: 'failed-1',
        create_at: 120,
        message: 'bad',
        __optimistic: true,
        __delivery: 'failed',
        __retry: {message: 'bad'},
      },
      {
        id: 'sent-1',
        create_at: 130,
        message: 'sent',
        __optimistic: true,
        __delivery: 'sent',
        __retry: {message: 'sent'},
      },
    ],
  });
  assert.deepEqual(
    trimmed.posts.map((post) => post.id),
    ['server-1', 'sent-1'],
  );
  assert.equal(trimmed.posts[1].__delivery, undefined);
  assert.equal(trimmed.posts[1].__retry, undefined);
});
test('marks trimmed persisted history as pageable', () => {
  const trimmed = trimChatMessageCacheForStorage(
    {
      cursor: 200,
      hasOlder: false,
      posts: [
        {id: 'oldest', create_at: 100},
        {id: 'middle', create_at: 120},
        {id: 'newest', create_at: 140},
      ],
    },
    2,
  );
  assert.deepEqual(
    trimmed.posts.map((post) => post.id),
    ['middle', 'newest'],
  );
  assert.equal(trimmed.hasOlder, true);
});
test('removes duplicate server posts before persisting chat messages', () => {
  const trimmed = trimChatMessageCacheForStorage({
    cursor: 200,
    posts: [
      {
        id: 'action-post-4',
        create_at: 100,
        props: {jclaw_assistant_action: {id: 'action-4', status: 'pending'}},
      },
      {
        id: 'action-post-4',
        create_at: 100,
        props: {jclaw_assistant_action: {id: 'action-4', status: 'cancelled'}},
      },
    ],
  });
  assert.equal(trimmed.posts.length, 1);
  assert.equal(trimmed.posts[0].props.jclaw_assistant_action.status, 'cancelled');
});
test('删除的帖子(delete_at>0)从缓存移除,不再渲染成空气泡', () => {
  const previous = mergeChatMessagePage(undefined, {
    posts: [
      {
        id: 'p1',
        message: '💭 正在思考…',
        create_at: 100,
        update_at: 100,
        props: {kind: 'agentic_progress'},
      },
    ],
    now: 100,
  });
  assert.equal(previous.posts.length, 1);
  const merged = mergeChatMessagePage(previous, {
    posts: [
      {
        id: 'p1',
        message: '',
        create_at: 100,
        update_at: 160,
        delete_at: 160,
        props: {kind: 'agentic_progress'},
      },
    ],
    now: 160,
  });
  assert.deepEqual(
    merged.posts.map((p) => p.id),
    [],
  );
});
test('编辑同一条帖子:原地替换内容,不新增气泡、不改位置', () => {
  const previous = mergeChatMessagePage(undefined, {
    posts: [
      {id: 'a', message: '用户提问', create_at: 100, update_at: 100},
      {
        id: 'p1',
        message: '💭 正在思考…',
        create_at: 110,
        update_at: 110,
        props: {kind: 'agentic_progress'},
      },
    ],
    now: 110,
  });
  const merged = mergeChatMessagePage(previous, {
    posts: [
      {
        id: 'p1',
        message: '💭 正在处理你的问题\n✓ 查了任务清单',
        create_at: 110,
        update_at: 130,
        edit_at: 130,
        props: {kind: 'agentic_progress'},
      },
    ],
    now: 130,
  });
  assert.deepEqual(
    merged.posts.map((p) => p.id),
    ['a', 'p1'],
  );
  assert.match(merged.posts[1].message, /查了任务清单/);
});
test('进度帖编辑成最终答案后 kind 变 agentic,附件跟着换新', () => {
  const previous = mergeChatMessagePage(undefined, {
    posts: [
      {
        id: 'p1',
        message: '💭 正在思考…',
        create_at: 100,
        update_at: 100,
        props: {kind: 'agentic_progress'},
      },
    ],
    now: 100,
  });
  const merged = mergeChatMessagePage(previous, {
    posts: [
      {
        id: 'p1',
        message: '本周共 12 项…',
        create_at: 100,
        update_at: 200,
        edit_at: 200,
        props: {kind: 'agentic'},
        attachments: [{name: 'chart.png'}],
      },
    ],
    now: 200,
  });
  assert.equal(merged.posts.length, 1);
  assert.equal(merged.posts[0].props.kind, 'agentic');
  assert.deepEqual(merged.posts[0].attachments, [{name: 'chart.png'}]);
});
test('游标取 update_at 而非 create_at(否则编辑过的帖子不算"有更新")', () => {
  assert.equal(chatPostVersionAt({create_at: 100, update_at: 300, edit_at: 250}), 300);
  assert.equal(chatPostVersionAt({create_at: 100}), 100);
  const merged = mergeChatMessagePage(undefined, {
    posts: [{id: 'p1', message: 'x', create_at: 100, update_at: 900}],
  });
  assert.equal(merged.cursor, 900);
  assert.equal(nextChatSince(merged), 900 - 3000 > 0 ? 900 - 3000 : 1);
});
test('空的进度帖(无正文无附件)不渲染——即便没带 delete_at', () => {
  assert.equal(isEmptyAgenticProgressPost({message: '', props: {kind: 'agentic_progress'}}), true);
  assert.equal(
    isEmptyAgenticProgressPost({message: '  ', props: {kind: 'agentic_progress'}}),
    true,
  );
  assert.equal(
    isEmptyAgenticProgressPost({message: '', file_ids: ['f1'], props: {kind: 'agentic_progress'}}),
    false,
  );
  assert.equal(isEmptyAgenticProgressPost({message: '', props: {}}), false);
  const merged = mergeChatMessagePage(undefined, {
    posts: [
      {id: 'p1', message: '', create_at: 100, update_at: 100, props: {kind: 'agentic_progress'}},
      {id: 'p2', message: '正常消息', create_at: 101, update_at: 101},
    ],
    now: 101,
  });
  assert.deepEqual(
    merged.posts.map((p) => p.id),
    ['p2'],
  );
});
test('hasAgenticProgressPost 决定是否把轮询降到 1s', () => {
  const t0 = Date.now();
  const answering = mergeChatMessagePage(undefined, {
    posts: [
      {id: 'p1', message: '💭', create_at: t0, update_at: t0, props: {kind: 'agentic_progress'}},
    ],
    now: t0,
  });
  assert.equal(hasAgenticProgressPost(answering), true);
  const answered = mergeChatMessagePage(answering, {
    posts: [
      {
        id: 'p1',
        message: '答案',
        create_at: t0,
        update_at: t0 + 1,
        edit_at: t0 + 1,
        props: {kind: 'agentic'},
      },
    ],
    now: t0 + 1,
  });
  assert.equal(hasAgenticProgressPost(answered), false);
  assert.equal(hasAgenticProgressPost(undefined), false);
});
test('超过 10 分钟的 agentic_progress 死帖不再触发 1s 轮询', () => {
  const now = 1700000000000;
  const progress = (ts) => ({
    id: 'p1',
    message: '💭 收到',
    props: {kind: 'agentic_progress'},
    create_at: ts,
    update_at: ts,
  });
  assert.equal(
    hasAgenticProgressPost({posts: [progress(now - 5 * 60000)]}, now),
    true,
    '5 分钟内=活跃,要提频',
  );
  assert.equal(
    hasAgenticProgressPost({posts: [progress(now - 11 * 60000)]}, now),
    false,
    '11 分钟前=死帖,不提频',
  );
  assert.equal(
    hasAgenticProgressPost({posts: [{...progress(now - 30 * 60000), update_at: now - 60000}]}, now),
    true,
  );
  assert.equal(
    hasAgenticProgressPost(
      {posts: [{id: 'x', message: 'hi', props: {}, create_at: now, update_at: now}]},
      now,
    ),
    false,
    '普通消息不提频',
  );
});
