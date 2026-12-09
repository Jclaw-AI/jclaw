import {useMemo, useRef} from 'react';
import {mergeSentAttachments, toWireAttachments} from './chatOptimistic';
import {type QueryClient, useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {nextRealtimeUnreadCount, visibleChannelUnreadTotal} from './chatUnread';
import {resolveGroupChannelIdentity} from '../shared/chat/groupIdentity';
import {isChatPostMine} from '../shared/chat/messagePolicy';
import {cleanVisibleChatMessage} from '../shared/chat/messageText';
import {isAudioAttachment} from '../shared/chat/audioAttachment';
import {
  assertChatPeerCanReceive,
  isActiveChatContact,
  resolveDirectChannelPeer,
  type ChatPeerStatus,
  markChannelCrossCompany,
} from './chatChannelIdentity';
import {CROSS_COMPANY_FORBIDDEN} from '../shared/api/apiErrorShape';
import {chatAttachmentReadUrl, prefetchChatAttachment} from '../shared/api/chatAttachmentTransfer';
import {
  CHAT_HISTORY_PAGE_SIZE,
  ChatMessageCache,
  createClientMessageId,
  mergeChatMessagePage,
  mergeOlderChatMessagePage,
  mergeChatMessagePageAfterRequest,
  hasUnresolvedRealtimePreview,
  chatMessagesSince,
  nextChatSince,
  oldestChatPostId,
  removePostFromChatMessageCache,
  shouldInsertRealtimePost,
  updateOptimisticPost,
  upsertOptimisticPost,
  CHAT_AGENTIC_REFETCH_INTERVAL_MS,
  attachmentPrefetchPostIds,
  chatAttachmentSizeBytes,
  hasAgenticProgressPost,
} from './chatMessageState';
import {
  addGroupMembers,
  chatTaskAction,
  createGroupChat,
  disbandGroup,
  forwardChatMessage,
  getChatMessages,
  getChatMessagesAround,
  getChatMembers,
  listChannels,
  listColleagues,
  markChatRead,
  openDmWith,
  recallChatMessage,
  removeGroupMembers,
  sendChatMessage,
  transcribeVoice,
  translateChatMessage,
  uploadChatAttachment,
} from '../shared/api/endpoints';
import {usePresenceSnapshot} from '../shared/presence';
export type Member = {
  username: string;
  display_name?: string;
  mm_uid?: string;
  has_mm?: boolean;
  role?: string;
  role_key?: string;
  role_label?: string;
  position?: string;
  department?: string;
  company_id?: string;
  company_name?: string;
  is_self?: boolean;
  presence?: ChatPresence;
  last_seen?: string;
  active?: boolean;
  status?: string;
  employment_status?: string;
};
export type ChatPresence = 'online' | 'away' | 'offline';
export type ChatChannelUI = {
  id: string;
  name: string;
  type: string;
  preview: string;
  time: number;
  unread: number;
  mention: number;
  isBot: boolean;
  pinned: boolean;
  peerUsername?: string;
  peerStatus?: ChatPeerStatus;
  peerPresence?: ChatPresence;
  peerLastSeen?: string;
  memberUsernames?: string[];
  totalMembers?: number;
};
export type ChatAttachment = {
  fileId?: string;
  name: string;
  kind: 'image' | 'video' | 'audio' | 'file';
  url?: string;
  thumbnailUrl?: string;
  downloadUrl?: string;
  mimeType?: string;
  extension?: string;
  width?: number;
  height?: number;
  sizeBytes?: number;
  etag?: string;
  hash?: string;
};
export type ChatTaskCard = {
  taskId?: string;
  phase?: string;
  state?: string;
  title?: string;
  body?: string;
  footer?: string;
  owner?: string;
  canAct?: boolean;
  needsReason?: boolean;
};
export type SummaryTaskDestination = 'assigned' | 'self' | 'pool';
export type ChatCallSummaryTask = {
  id: string;
  destination: SummaryTaskDestination;
  assignee?: string;
  planDate?: string;
  status?: string;
};
export type ChatCallSummaryItem = {
  id: string;
  content: string;
  evidence?: string;
  mentionedOwner?: string;
  mentionedDate?: string;
  task?: ChatCallSummaryTask;
};
export type ChatCallSummarySection = {
  type: 'topic' | 'decision' | 'done' | 'todo' | 'next_action';
  items: ChatCallSummaryItem[];
};
export type ChatCallSummary = {
  callSessionId: string;
  schemaVersion: number;
  summaryVersion: number;
  overview: string;
  sections: ChatCallSummarySection[];
};
export type ChatPostUI = {
  id: string;
  text: string;
  me: boolean;
  who: string;
  whoUsername?: string;
  at: number;
  updatedAt?: number;
  rootId?: string;
  attachments?: ChatAttachment[];
  messageCards?: ChatMessageCard[];
  taskCard?: ChatTaskCard;
  callSummary?: ChatCallSummary;
  callRecord?: ChatCallRecord;
  forwardedFromName?: string;
  replyTo?: {
    postId: string;
    authorName?: string;
    snippet: string;
  };
  delivery?: 'pending' | 'sent' | 'failed';
  retry?: ChatSendVariables;
};
export type ChatCallRecord = {
  callSessionId: string;
  channelId: string;
  status:
    'ringing' | 'connected' | 'completed' | 'missed' | 'declined' | 'cancelled' | 'interrupted';
  initiatorUsername: string;
  initiatorDisplayName: string;
  targetUsernames: string[];
  participantUsernames: string[];
  answeredUsernames: string[];
  startedAt?: string;
  endedAt?: string;
  durationSeconds: number;
  durationMs?: number;
  answeredAt?: string;
  recordingStatus?: string;
  recordingStatusDetail?: string;
  reason?: string;
  summaryAvailable: boolean;
  summary?: ChatCallSummary;
};
function adaptCallRecord(raw: any): ChatCallRecord | undefined {
  const callSessionId = String(raw?.call_session_id || '').trim();
  if (!callSessionId) return undefined;
  const list = (value: any) => (Array.isArray(value) ? value.map(String).filter(Boolean) : []);
  return {
    callSessionId,
    channelId: String(raw?.channel_id || ''),
    status: String(raw?.status || 'interrupted') as ChatCallRecord['status'],
    initiatorUsername: String(raw?.initiator_username || ''),
    initiatorDisplayName: String(raw?.initiator_display_name || raw?.initiator_username || ''),
    targetUsernames: list(raw?.target_usernames),
    participantUsernames: list(raw?.participant_usernames),
    answeredUsernames: list(raw?.answered_usernames),
    startedAt: raw?.started_at ? String(raw.started_at) : undefined,
    endedAt: raw?.ended_at ? String(raw.ended_at) : undefined,
    durationSeconds: Math.max(0, Number(raw?.duration_seconds) || 0),
    durationMs:
      Number.isFinite(Number(raw?.duration_ms)) && raw?.duration_ms != null
        ? Math.max(0, Number(raw.duration_ms))
        : undefined,
    answeredAt: raw?.answered_at ? String(raw.answered_at) : undefined,
    recordingStatus: raw?.recording_status ? String(raw.recording_status) : undefined,
    recordingStatusDetail: raw?.recording_status_detail
      ? String(raw.recording_status_detail)
      : undefined,
    reason: raw?.reason ? String(raw.reason) : undefined,
    summaryAvailable: raw?.summary_available === true,
    summary: adaptCallSummary(raw?.summary),
  };
}
export type ChatMessageCard = {
  color?: string;
  title?: string;
  text?: string;
  footer?: string;
};
function adaptMessageCards(raw: any): ChatMessageCard[] | undefined {
  if (!Array.isArray(raw) || !raw.length) return undefined;
  const cards = raw
    .map((c: any) => ({
      color: c?.color ? String(c.color) : undefined,
      title: c?.title ? String(c.title) : undefined,
      text: c?.text ? String(c.text) : undefined,
      footer: c?.footer ? String(c.footer) : undefined,
    }))
    .filter((c) => c.title || c.text);
  return cards.length ? cards : undefined;
}
export type ChatSendVariables = {
  channelId: string;
  message: string;
  clientMsgId: string;
  fileIds?: string[];
  rootId?: string;
  replyTo?: string;
  optimisticAttachments?: ChatAttachment[];
  peerStatus?: ChatPeerStatus;
};
export {createClientMessageId};
const channelId = (c: any) => String(c?.id || c?.channel_id || '');
export const CHAT_CHANNELS_QUERY_KEY = ['chat-channels'] as const;
const CHAT_MESSAGES_REFETCH_INTERVAL_MS = 30000;
export function chatMessagesQueryKey(id: string) {
  return ['chat-msgs', id] as const;
}
function cleanText(value: unknown): string {
  return String(value || '')
    .replace(/\s+/g, ' ')
    .trim();
}
function normalizedUsername(value: unknown): string {
  return cleanText(value).toLowerCase();
}
function numberField(value: unknown): number {
  const next = Number(value || 0);
  return Number.isFinite(next) ? next : 0;
}
function boolField(value: unknown): boolean {
  if (typeof value === 'boolean') return value;
  const text = cleanText(value).toLowerCase();
  return text === 'true' || text === '1' || text === 'yes';
}
function cachedUnreadCount(channel: any): number {
  const unread = Number(channel?.unread);
  if (Number.isFinite(unread)) return Math.max(0, Math.trunc(unread));
  const lastPostAt = numberField(channel?.last_post_at);
  const lastViewedAt = numberField(channel?.last_viewed_at);
  return lastPostAt > 0 && lastPostAt > lastViewedAt ? 1 : 0;
}
function attachmentPreviewText(attachments?: ChatAttachment[]): string {
  const first = attachments?.find((a) => cleanText(a?.name));
  return cleanText(first?.name) || '附件';
}
function chatPostPreviewText(post: Partial<ChatSendVariables> & Record<string, any>): string {
  const text = cleanText(post.message ?? post.text);
  if (text) return text.length > 56 ? `${text.slice(0, 53)}...` : text;
  return attachmentPreviewText(post.optimisticAttachments || post.attachments);
}
export function patchChatChannelPreview(
  queryClient: QueryClient,
  patch: {
    channelId: string;
    preview?: string;
    lastPostAt?: number;
    senderUsername?: string;
    currentUsername?: string;
    activeChannelId?: string;
    isMine?: boolean;
    markRead?: boolean;
    realtimeEvent?: boolean;
  },
): boolean {
  const targetId = cleanText(patch.channelId);
  if (!targetId) return false;
  const activeChannelId = cleanText(patch.activeChannelId);
  const currentUsername = normalizedUsername(patch.currentUsername);
  const senderUsername = normalizedUsername(patch.senderUsername);
  const fromCurrentUser = Boolean(
    currentUsername && senderUsername && currentUsername === senderUsername,
  );
  const shouldMarkRead = Boolean(
    patch.markRead ||
    patch.isMine ||
    fromCurrentUser ||
    (activeChannelId && activeChannelId === targetId),
  );
  const nextPreview = cleanText(patch.preview);
  const patchLastPostAt = numberField(patch.lastPostAt);
  let patched = false;
  queryClient.setQueryData(CHAT_CHANNELS_QUERY_KEY, (old: any) => {
    if (!old?.channels?.length) return old;
    let unreadDelta = 0;
    const channels = old.channels.map((channel: any) => {
      if (channelId(channel) !== targetId) return channel;
      patched = true;
      const previousUnread = cachedUnreadCount(channel);
      const previousLastPostAt = numberField(channel?.last_post_at);
      const previousLastViewedAt = numberField(channel?.last_viewed_at);
      const nextLastPostAt = Math.max(previousLastPostAt, patchLastPostAt);
      let nextLastViewedAt = previousLastViewedAt;
      let nextUnread = previousUnread;
      nextUnread = nextRealtimeUnreadCount({
        previousUnread,
        previousLastPostAt,
        previousLastViewedAt,
        incomingLastPostAt: patchLastPostAt,
        shouldMarkRead,
        distinctRealtimeEvent: Boolean(patch.realtimeEvent),
      });
      if (shouldMarkRead) {
        if (nextLastPostAt > 0) nextLastViewedAt = Math.max(nextLastViewedAt, nextLastPostAt);
      }
      unreadDelta += nextUnread - previousUnread;
      return {
        ...channel,
        id: channel.id || targetId,
        channel_id: channel.channel_id || targetId,
        ...(nextPreview ? {preview: nextPreview} : {}),
        ...(nextLastPostAt > 0 ? {last_post_at: nextLastPostAt} : {}),
        last_viewed_at: nextLastViewedAt,
        unread: nextUnread,
      };
    });
    return {
      ...old,
      channels,
      total_unread:
        typeof old.total_unread === 'number'
          ? Math.max(0, old.total_unread + unreadDelta)
          : old.total_unread,
    };
  });
  return patched;
}
export function patchChatChannelRead(queryClient: QueryClient, id: string) {
  return patchChatChannelPreview(queryClient, {
    channelId: id,
    markRead: true,
  });
}
function chatPayloadData(payload: Record<string, unknown>) {
  return payload?.data && typeof payload.data === 'object' && !Array.isArray(payload.data)
    ? (payload.data as Record<string, unknown>)
    : {};
}
export function chatRealtimeInfo(payload: Record<string, unknown>) {
  const data = chatPayloadData(payload);
  const channelIdValue =
    cleanText(payload.channel_id) ||
    cleanText(payload.channelId) ||
    cleanText(data.channel_id) ||
    cleanText(data.channelId);
  const preview =
    cleanText(payload.message) ||
    cleanText(data.message) ||
    cleanText(payload.body) ||
    cleanText(payload.text) ||
    cleanText(payload.preview) ||
    cleanText(data.body) ||
    cleanText(data.text) ||
    cleanText(data.preview);
  const sender =
    cleanText(payload.sender) ||
    cleanText(payload.from) ||
    cleanText(data.sender) ||
    cleanText(data.from) ||
    cleanText(payload.username) ||
    cleanText(data.username);
  const postId =
    cleanText(payload.post_id) ||
    cleanText(payload.postId) ||
    cleanText(data.post_id) ||
    cleanText(data.postId);
  const clientMsgId =
    cleanText(payload.client_msg_id) ||
    cleanText(payload.clientMsgId) ||
    cleanText(data.client_msg_id) ||
    cleanText(data.clientMsgId);
  const createAt =
    numberField(payload.create_at) ||
    numberField(payload.createAt) ||
    numberField(data.create_at) ||
    numberField(data.createAt) ||
    Date.now();
  const hasFiles =
    boolField(payload.has_files) ||
    boolField(payload.hasFiles) ||
    boolField(data.has_files) ||
    boolField(data.hasFiles);
  const isMine =
    boolField(payload.from_me) ||
    boolField(payload.fromMe) ||
    boolField(data.from_me) ||
    boolField(data.fromMe);
  return {
    channelId: channelIdValue,
    preview,
    sender,
    postId,
    clientMsgId,
    createAt,
    hasFiles,
    isMine,
  };
}
export function mergeRealtimeChatPost(
  queryClient: QueryClient,
  payload: Record<string, unknown>,
): ReturnType<typeof chatRealtimeInfo> {
  const info = chatRealtimeInfo(payload);
  if (!shouldInsertRealtimePost(info)) return info;
  queryClient.setQueryData<ChatMessageCache | undefined>(
    chatMessagesQueryKey(info.channelId),
    (current) =>
      mergeChatMessagePage(current, {
        now: Date.now(),
        posts: [
          {
            id: info.postId,
            channel_id: info.channelId,
            user_id: info.sender || 'unknown',
            username: info.sender || undefined,
            message: info.preview,
            create_at: info.createAt,
            client_msg_id: info.clientMsgId || undefined,
            props: {
              ...(info.clientMsgId ? {jclaw_client_msg_id: info.clientMsgId} : {}),
              jclaw_realtime_preview: true,
            },
          },
        ],
      }),
  );
  return info;
}
export async function fetchAndMergeChatMessages(
  queryClient: QueryClient,
  id: string,
  realtimePostIds: readonly string[] = [],
  currentUsername?: string,
) {
  const queryKey = chatMessagesQueryKey(id);
  const previous = queryClient.getQueryData<ChatMessageCache>(queryKey);
  const page = await getChatMessages(id, {
    since: hasUnresolvedRealtimePreview(previous) ? undefined : nextChatSince(previous),
  });
  const queryWasFetching = queryClient.getQueryState(queryKey)?.fetchStatus === 'fetching';
  if (queryWasFetching) await queryClient.cancelQueries({queryKey});
  const current = queryClient.getQueryData<ChatMessageCache>(queryKey) || previous;
  queryClient.setQueryData<ChatMessageCache | undefined>(queryKey, (latest) =>
    mergeChatMessagePageAfterRequest(previous, latest || current, page),
  );
  if (page?.cross_company_read_only === true) {
    queryClient.setQueryData<any>(['chat-channels'], (c: any) => markChannelCrossCompany(c, id));
  }
  const merged = queryClient.getQueryData<ChatMessageCache>(queryKey);
  const eligiblePostIds = attachmentPrefetchPostIds(previous, merged, realtimePostIds);
  for (const post of merged?.posts || []) {
    if (!eligiblePostIds.has(cleanText(post?.id))) continue;
    if (currentUsername && isChatPostMine(post, '', currentUsername)) continue;
    for (const attachment of Array.isArray(post?.attachments) ? post.attachments : []) {
      const fileId = cleanText(attachment?.file_id || attachment?.fileId || attachment?.id);
      const url =
        cleanText(attachment?.url || attachment?.download_url || attachment?.downloadUrl) ||
        chatAttachmentReadUrl(fileId);
      const sizeBytes = chatAttachmentSizeBytes(attachment);
      if (url) prefetchChatAttachment({url, fileId, channelId: id}, sizeBytes);
    }
  }
  if (queryWasFetching) {
    setTimeout(() => void queryClient.invalidateQueries({queryKey}), 0);
  }
}
export async function loadAndMergeChatMessages(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
  id: string,
  refreshLatestPage = false,
) {
  const previous = queryClient.getQueryData<ChatMessageCache>(queryKey);
  const page = await getChatMessages(id, {
    since: hasUnresolvedRealtimePreview(previous)
      ? undefined
      : chatMessagesSince(previous, refreshLatestPage),
  });
  const current = queryClient.getQueryData<ChatMessageCache>(queryKey) || previous;
  const merged = mergeChatMessagePageAfterRequest(previous, current, page);
  if (oldestChatPostId(previous)) return merged;
  return {
    ...merged,
    hasOlder: (page?.posts?.length || 0) >= CHAT_HISTORY_PAGE_SIZE && !!oldestChatPostId(merged),
  };
}
export async function fetchAndMergeChatAround(
  queryClient: QueryClient,
  channelId: string,
  postId: string,
) {
  const page = await getChatMessagesAround(channelId, postId);
  queryClient.setQueryData<ChatMessageCache | undefined>(
    chatMessagesQueryKey(channelId),
    (current) => mergeChatMessagePage(current, page),
  );
  return page;
}
export function taskCardPhaseLabel(phase?: string): string {
  switch (String(phase || '')) {
    case 'stale':
      return '任务陈旧';
    case 'due-soon':
      return '即将到期';
    case 'overdue':
      return '已逾期';
    case 'slot-start':
    case 'slot-nag':
    case 'slot-end':
    case 'slot-postend':
      return '进行中';
    case 'reminder':
      return '提醒';
    default:
      return '任务更新';
  }
}
function adaptAttachment(a: any): ChatAttachment {
  const rawKind = String(a?.kind || '').toLowerCase();
  const kind: ChatAttachment['kind'] = isAudioAttachment(a)
    ? 'audio'
    : rawKind === 'image' || rawKind === 'video'
      ? rawKind
      : 'file';
  return {
    fileId: a?.file_id
      ? String(a.file_id)
      : a?.fileId
        ? String(a.fileId)
        : a?.id
          ? String(a.id)
          : undefined,
    name: String(a?.name || a?.filename || '附件'),
    kind,
    url: a?.url ? String(a.url) : undefined,
    thumbnailUrl: a?.thumbnail_url
      ? String(a.thumbnail_url)
      : a?.thumbnailUrl
        ? String(a.thumbnailUrl)
        : a?.preview_url
          ? String(a.preview_url)
          : undefined,
    downloadUrl: a?.download_url
      ? String(a.download_url)
      : a?.downloadUrl
        ? String(a.downloadUrl)
        : undefined,
    mimeType: a?.mime_type ? String(a.mime_type) : a?.mimeType ? String(a.mimeType) : undefined,
    extension: a?.extension ? String(a.extension) : undefined,
    width: Number(a?.width) > 0 ? Number(a.width) : undefined,
    height: Number(a?.height) > 0 ? Number(a.height) : undefined,
    sizeBytes: chatAttachmentSizeBytes(a),
    etag: a?.etag ? String(a.etag) : undefined,
    hash: a?.sha256
      ? String(a.sha256)
      : a?.blob_hash
        ? String(a.blob_hash)
        : a?.cache_key
          ? String(a.cache_key)
          : undefined,
  };
}
function adaptTaskCard(tc: any): ChatTaskCard {
  return {
    taskId: tc?.task_id ? String(tc.task_id) : undefined,
    phase: tc?.phase,
    state: tc?.state,
    title: tc?.title,
    body: tc?.body,
    footer: tc?.footer,
    owner: tc?.owner,
    canAct: !!tc?.can_act,
    needsReason: !!tc?.needs_reason,
  };
}
const SUMMARY_SECTION_TYPES = new Set<ChatCallSummarySection['type']>([
  'topic',
  'decision',
  'done',
  'todo',
  'next_action',
]);
export function adaptCallSummary(raw: any): ChatCallSummary | undefined {
  const callSessionId = String(raw?.call_session_id || '').trim();
  if (!callSessionId) return undefined;
  const sections: ChatCallSummarySection[] = Array.isArray(raw?.sections)
    ? raw.sections.flatMap((section: any) => {
        const type = String(section?.type || '') as ChatCallSummarySection['type'];
        if (!SUMMARY_SECTION_TYPES.has(type)) return [];
        const items: ChatCallSummaryItem[] = Array.isArray(section?.items)
          ? section.items
              .map((item: any): ChatCallSummaryItem | undefined => {
                const id = String(item?.id || '').trim();
                const content = String(item?.content || '').trim();
                if (!content) return undefined;
                const taskId = String(item?.task?.id || '').trim();
                const destination = String(item?.task?.destination || '') as SummaryTaskDestination;
                const task =
                  taskId && ['assigned', 'self', 'pool'].includes(destination)
                    ? {
                        id: taskId,
                        destination,
                        assignee: item.task?.assignee ? String(item.task.assignee) : undefined,
                        planDate: item.task?.plan_date ? String(item.task.plan_date) : undefined,
                        status: item.task?.status ? String(item.task.status) : undefined,
                      }
                    : undefined;
                return {
                  id,
                  content,
                  evidence: item?.evidence ? String(item.evidence) : undefined,
                  mentionedOwner: item?.mentioned_owner ? String(item.mentioned_owner) : undefined,
                  mentionedDate: item?.mentioned_date ? String(item.mentioned_date) : undefined,
                  task,
                };
              })
              .filter(
                (item: ChatCallSummaryItem | undefined): item is ChatCallSummaryItem => !!item,
              )
          : [];
        return [{type, items}];
      })
    : [];
  const overview = String(raw?.overview || '').trim();
  const overviewIsPlaceholder =
    /^(?:无有效内容|暂无内容|未生成有效纪要|none|no valid content)$/i.test(overview);
  if ((!overview || overviewIsPlaceholder) && !sections.some((section) => section.items.length > 0))
    return undefined;
  return {
    callSessionId,
    schemaVersion: Number(raw?.schema_version) || 1,
    summaryVersion: Number(raw?.summary_version) || 1,
    overview,
    sections,
  };
}
function resolveChannel(c: any, members: Member[], me: string): ChatChannelUI {
  const type = String(c?.type || 'O');
  const isBot = !!c?.is_bot;
  let name = String(c?.display_name || c?.name || '频道');
  let memberUsernames = Array.isArray(c?.member_usernames)
    ? c.member_usernames
        .map((u: any) =>
          String(u || '')
            .trim()
            .toLowerCase(),
        )
        .filter(Boolean)
    : [];
  let peerUsername: string | undefined;
  let peerStatus: ChatPeerStatus | undefined;
  if (type === 'D' && !isBot) {
    const peer = resolveDirectChannelPeer(c);
    name = peer?.displayName || '直接消息';
    peerUsername = peer?.username;
    peerStatus = peer?.status;
  }
  if (type === 'G') {
    const identity = resolveGroupChannelIdentity({
      channelName: name,
      memberUsernames,
      directory: members,
      currentUsername: me,
    });
    name = identity.name || name;
    memberUsernames = identity.memberUsernames;
  }
  const rawPreview = String(c?.preview || '');
  const callPreviewMatch = rawPreview.match(
    /^(?:jclaw|JClaw(?: AI)?)\s*[：:]\s*JClaw\s+通话助手\s*[·・]\s*([\w.-]+)发起了语音通话/i,
  );
  const preview = callPreviewMatch
    ? `${members.find((member) => member.username.toLowerCase() === callPreviewMatch[1].toLowerCase())?.display_name || callPreviewMatch[1]}：语音通话`
    : rawPreview;
  return {
    id: channelId(c),
    name,
    type,
    preview,
    time: Number(c?.last_post_at) || 0,
    unread: Number(c?.unread) || 0,
    mention: Number(c?.mention_count) || 0,
    isBot,
    pinned: !!c?.is_pinned,
    peerUsername,
    peerStatus,
    peerPresence:
      type === 'D' && !isBot
        ? members.find(
            (member) => member.username.toLowerCase() === String(peerUsername || '').toLowerCase(),
          )?.presence || 'offline'
        : undefined,
    peerLastSeen:
      type === 'D' && !isBot
        ? members.find(
            (member) => member.username.toLowerCase() === String(peerUsername || '').toLowerCase(),
          )?.last_seen
        : undefined,
    memberUsernames: memberUsernames.length ? memberUsernames : undefined,
    totalMembers: Number(c?.total_members) || undefined,
  };
}
export type ChatData = {
  live: boolean;
  loading: boolean;
  groups: ChatChannelUI[];
  broadcasts: ChatChannelUI[];
  dms: ChatChannelUI[];
  historicalDms: ChatChannelUI[];
  contacts: Member[];
  membersByMm: Record<string, Member>;
  membersByUser: Record<string, Member>;
  totalUnread: number;
};
export function useChat(enabled: boolean, me: string): ChatData {
  const channelsQ = useQuery({
    queryKey: CHAT_CHANNELS_QUERY_KEY,
    queryFn: listChannels,
    enabled,
    retry: 1,
    refetchInterval: enabled ? 30000 : false,
    staleTime: 30000,
  });
  const colleaguesQ = useQuery({
    queryKey: ['colleagues'],
    queryFn: listColleagues,
    enabled,
    retry: 1,
    staleTime: 15000,
    refetchInterval: enabled ? 30000 : false,
    refetchOnWindowFocus: true,
  });
  const presenceQ = usePresenceSnapshot(enabled);
  return useMemo(() => {
    const presenceByUser = new Map(
      ((presenceQ.data?.presence || []) as any[]).map((item) => [
        String(item?.username || '').toLowerCase(),
        item,
      ]),
    );
    const members: Member[] = (((colleaguesQ.data as any)?.members || []) as Member[]).map(
      (member) => {
        const key = String(member.username || '').toLowerCase();
        const item: any = presenceByUser.get(key);
        return {
          ...member,
          presence: (item?.state || 'offline') as ChatPresence,
          last_seen: item?.last_seen_at,
        };
      },
    );
    const channels: any[] = ((channelsQ.data as any)?.channels || []) as any[];
    const mapped = channels.map((c) => resolveChannel(c, members, me));
    const resolvedDms = mapped.filter((c) => c.type === 'D' && (c.isBot || !!c.peerUsername));
    const membersByMm: Record<string, Member> = {};
    const membersByUser: Record<string, Member> = {};
    members.forEach((m) => {
      if (m.mm_uid) membersByMm[m.mm_uid] = m;
      if (m.username) membersByUser[m.username.toLowerCase()] = m;
    });
    return {
      live: enabled && channelsQ.isSuccess,
      loading: enabled && (channelsQ.isLoading || colleaguesQ.isLoading),
      groups: mapped.filter((c) => c.type === 'O' || c.type === 'P'),
      broadcasts: mapped.filter((c) => c.type === 'G'),
      dms: resolvedDms.filter((c) => c.peerStatus !== 'inactive').sort((a, b) => b.time - a.time),
      historicalDms: resolvedDms
        .filter((c) => c.peerStatus === 'inactive')
        .sort((a, b) => b.time - a.time),
      contacts: members.filter((m) => !m.is_self && isActiveChatContact(m)),
      membersByMm,
      membersByUser,
      totalUnread: visibleChannelUnreadTotal(mapped),
    };
  }, [
    enabled,
    me,
    channelsQ.data,
    channelsQ.isSuccess,
    channelsQ.isLoading,
    colleaguesQ.data,
    colleaguesQ.isLoading,
    presenceQ.data,
  ]);
}
export type ChatMessages = {
  posts: ChatPostUI[];
  loading: boolean;
  hasOlder: boolean;
  loadingOlder: boolean;
  olderError: boolean;
  loadOlder: () => Promise<boolean>;
  threadRootId?: string;
};
export function useChatMessages(
  channel: string | undefined,
  membersByMm: Record<string, Member>,
  enabled: boolean,
  myUid = '',
  membersByUser: Record<string, Member> = {},
  myUsername = '',
): ChatMessages {
  const qc = useQueryClient();
  const queryKey = chatMessagesQueryKey(channel || '');
  const latestPageRefreshedChannelRef = useRef('');
  const q = useQuery({
    queryKey,
    queryFn: async () => {
      const refreshLatestPage = latestPageRefreshedChannelRef.current !== channel;
      const result = await loadAndMergeChatMessages(qc, queryKey, channel!, refreshLatestPage);
      if (refreshLatestPage) latestPageRefreshedChannelRef.current = channel || '';
      return result;
    },
    enabled: enabled && !!channel,
    retry: 1,
    refetchOnMount: 'always',
    refetchInterval: (query: any) =>
      hasAgenticProgressPost(query?.state?.data as ChatMessageCache | undefined)
        ? CHAT_AGENTIC_REFETCH_INTERVAL_MS
        : CHAT_MESSAGES_REFETCH_INTERVAL_MS,
    refetchOnWindowFocus: true,
    refetchOnReconnect: true,
    placeholderData: (prev: any) => prev,
  });
  const olderPendingRef = useRef(false);
  const older = useMutation({
    mutationKey: ['chat-msgs-older', channel],
    mutationFn: async ({targetChannel, before}: {targetChannel: string; before: string}) => {
      const page = await getChatMessages(targetChannel, {before});
      let added = 0;
      qc.setQueryData<ChatMessageCache | undefined>(
        chatMessagesQueryKey(targetChannel),
        (current) => {
          if (!current) return current;
          const next = mergeOlderChatMessagePage(current, page, CHAT_HISTORY_PAGE_SIZE);
          added = Math.max(0, next.posts.length - current.posts.length);
          return next;
        },
      );
      return added;
    },
  });
  const posts: ChatPostUI[] = useMemo(() => {
    const raw: any[] = ((q.data as any)?.posts || []) as any[];
    return raw.map((p) => {
      const uid = String(p?.user_id || '');
      const postUser = String(p?.username || '').toLowerCase();
      const sender =
        (uid ? membersByMm[uid] : undefined) ||
        (uid ? membersByUser[uid.toLowerCase()] : undefined) ||
        (postUser ? membersByUser[postUser] : undefined);
      const me = !!p?.__optimistic || isChatPostMine(p, myUid, myUsername);
      const whoUser =
        sender?.username || p?.username || (uid && !/^[a-z0-9]{26}$/i.test(uid) ? uid : '');
      const fwd = p?.props?.jclaw_forwarded_from || p?.jclaw_forwarded_from;
      const fwdUid = fwd ? String(fwd.source_user_id || '') : '';
      const fwdMember = fwdUid
        ? membersByMm[fwdUid] || membersByUser[fwdUid.toLowerCase()]
        : undefined;
      const forwardedFromName = fwd
        ? fwdMember?.display_name || fwdMember?.username || undefined
        : undefined;
      const rep = p?.props?.jclaw_reply_to || p?.jclaw_reply_to;
      const repUid = rep ? String(rep.author_id || '') : '';
      const repMember = repUid
        ? membersByMm[repUid] || membersByUser[repUid.toLowerCase()]
        : undefined;
      const replyTo = rep
        ? {
            postId: String(rep.source_post_id || ''),
            authorName: repMember?.display_name || repMember?.username || undefined,
            snippet: String(rep.snippet || ''),
          }
        : undefined;
      return {
        id: String(p?.id || ''),
        text: cleanVisibleChatMessage(p?.message || ''),
        me,
        who: me ? '我' : sender?.display_name || sender?.username || whoUser || '',
        whoUsername: me ? undefined : whoUser || undefined,
        at: Number(p?.create_at) || 0,
        updatedAt: Number(p?.update_at || p?.edit_at || p?.create_at) || 0,
        rootId: p?.root_id ? String(p.root_id) : undefined,
        attachments:
          Array.isArray(p?.attachments) && p.attachments.length
            ? p.attachments.map(adaptAttachment)
            : undefined,
        messageCards: adaptMessageCards(p?.props?.attachments || p?.attachments_props),
        taskCard: p?.jclaw_task_card ? adaptTaskCard(p.jclaw_task_card) : undefined,
        callSummary: adaptCallSummary(p?.jclaw_call_summary),
        callRecord: adaptCallRecord(p?.props?.jclaw_call_record || p?.jclaw_call_record),
        forwardedFromName,
        replyTo,
        delivery: p?.__delivery,
        retry: p?.__retry,
      };
    });
  }, [q.data, membersByMm, membersByUser, myUid, myUsername]);
  const threadRootId = posts.find((p) => p.rootId)?.rootId || posts[0]?.id || undefined;
  const oldestPostId = oldestChatPostId(q.data as ChatMessageCache | undefined);
  const loadOlder = async () => {
    if (
      !enabled ||
      !channel ||
      !oldestPostId ||
      (q.data as ChatMessageCache | undefined)?.hasOlder === false
    ) {
      return false;
    }
    if (olderPendingRef.current) return false;
    olderPendingRef.current = true;
    try {
      return (await older.mutateAsync({targetChannel: channel, before: oldestPostId})) > 0;
    } catch {
      return false;
    } finally {
      olderPendingRef.current = false;
    }
  };
  const olderMatchesChannel = older.variables?.targetChannel === channel;
  return {
    posts,
    loading: enabled && !!channel && q.isLoading,
    hasOlder: !!oldestPostId && (q.data as ChatMessageCache | undefined)?.hasOlder !== false,
    loadingOlder: olderMatchesChannel && older.isPending,
    olderError: olderMatchesChannel && older.isError,
    loadOlder,
    threadRootId,
  };
}
export function useChatSend() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      channelId: id,
      message,
      clientMsgId,
      fileIds,
      rootId,
      replyTo,
      peerStatus,
    }: ChatSendVariables) => {
      assertChatPeerCanReceive(peerStatus);
      return sendChatMessage(id, message, {clientMsgId, fileIds, rootId, replyTo});
    },
    onMutate: async (v) => {
      assertChatPeerCanReceive(v.peerStatus);
      const queryKey = chatMessagesQueryKey(v.channelId);
      await qc.cancelQueries({queryKey});
      qc.setQueryData<ChatMessageCache>(queryKey, (current) =>
        upsertOptimisticPost(current, {
          id: `pending:${v.clientMsgId}`,
          client_msg_id: v.clientMsgId,
          message: v.message,
          create_at: Date.now(),
          root_id: v.rootId,
          file_ids: v.fileIds,
          attachments: toWireAttachments(v.optimisticAttachments),
          __optimistic: true,
          __delivery: 'pending',
          __retry: v,
        }),
      );
    },
    onSuccess: (data: any, v) => {
      const serverPost = data?.post || {};
      const createAt = Number(serverPost.create_at) || Date.now();
      qc.setQueryData<ChatMessageCache>(
        chatMessagesQueryKey(v.channelId),
        (current) =>
          updateOptimisticPost(current, v.clientMsgId, {
            id: String(serverPost.id || `pending:${v.clientMsgId}`),
            channel_id: v.channelId,
            message: String(serverPost.message ?? v.message),
            create_at: createAt,
            root_id: serverPost.root_id || v.rootId,
            file_ids: serverPost.file_ids || v.fileIds,
            attachments: mergeSentAttachments(serverPost.attachments, v.optimisticAttachments),
            client_msg_id: serverPost.client_msg_id || v.clientMsgId,
            __delivery: 'sent',
          }) || current,
      );
      patchChatChannelPreview(qc, {
        channelId: v.channelId,
        preview: chatPostPreviewText(v),
        lastPostAt: createAt,
        isMine: true,
      });
    },
    onError: (error: unknown, v) => {
      qc.setQueryData<ChatMessageCache>(
        chatMessagesQueryKey(v.channelId),
        (current) =>
          updateOptimisticPost(current, v.clientMsgId, {__delivery: 'failed'}) || current,
      );
      if (
        (
          error as {
            code?: string;
          }
        )?.code === CROSS_COMPANY_FORBIDDEN
      ) {
        qc.setQueryData<any>(['chat-channels'], (current: any) =>
          markChannelCrossCompany(current, v.channelId),
        );
      }
    },
  });
}
export function useRecallChat() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({postId}: {postId: string; channelId: string}) => recallChatMessage(postId),
    onSuccess: async (data, v) => {
      const recalledPostId = String(data?.post_id || v.postId || '').trim();
      const queryKey = chatMessagesQueryKey(v.channelId);
      await qc.cancelQueries({queryKey});
      qc.setQueryData<ChatMessageCache | undefined>(queryKey, (current) =>
        removePostFromChatMessageCache(current, recalledPostId),
      );
      qc.invalidateQueries({queryKey, refetchType: 'none'});
      qc.invalidateQueries({queryKey: ['chat-channels']});
    },
  });
}
export function useForwardChat() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      sourcePostId,
      target,
      comment,
    }: {
      sourcePostId: string;
      target: {
        channelId?: string;
        username?: string;
      };
      comment?: string;
    }) => forwardChatMessage(sourcePostId, target, comment),
    onSuccess: (res: any) => {
      const chId = res?.post?.channel_id;
      if (chId) qc.invalidateQueries({queryKey: ['chat-msgs', chId]});
      qc.invalidateQueries({queryKey: ['chat-channels']});
    },
  });
}
export function useMarkRead() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const response = await markChatRead(id);
      if (response?.ok !== true) throw new Error(String(response?.error || 'mark read failed'));
      return response;
    },
    retry: 2,
    retryDelay: (attempt) => Math.min(3000, 500 * 2 ** attempt),
    onMutate: async (id: string) => {
      await qc.cancelQueries({queryKey: CHAT_CHANNELS_QUERY_KEY});
      const previous = qc.getQueryData(CHAT_CHANNELS_QUERY_KEY);
      patchChatChannelRead(qc, id);
      return {previous};
    },
    onError: (_error, _id, context) => {
      if (context?.previous !== undefined)
        qc.setQueryData(CHAT_CHANNELS_QUERY_KEY, context.previous);
    },
    onSettled: () => qc.invalidateQueries({queryKey: CHAT_CHANNELS_QUERY_KEY}),
  });
}
export function useChatTaskAction() {
  return useMutation({
    mutationFn: ({postId, action}: {postId: string; action: string}) =>
      chatTaskAction(postId, action),
  });
}
export function useTranslate() {
  return useMutation({
    mutationFn: ({
      channelId: id,
      postId,
      targetLocale,
      text,
    }: {
      channelId: string;
      postId: string;
      targetLocale: string;
      text?: string;
    }) => translateChatMessage(id, postId, targetLocale, text),
  });
}
export function useUploadAttachment() {
  return useMutation({
    mutationFn: ({channelId: id, file}: {channelId: string; file: File}) =>
      uploadChatAttachment(id, file, file.name, file.type || 'application/octet-stream'),
  });
}
export function useTranscribe() {
  return useMutation({
    mutationFn: ({blob, mime, name}: {blob: Blob; mime: string; name: string}) =>
      transcribeVoice(blob, mime, name),
  });
}
export function useCreateGroup() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (usernames: string[]) => createGroupChat(usernames),
    onSuccess: () => qc.invalidateQueries({queryKey: ['chat-channels']}),
  });
}
export function useChatMembers(channelId: string | undefined, enabled: boolean) {
  return useQuery({
    queryKey: ['chat-members', channelId],
    queryFn: () => getChatMembers(channelId!),
    enabled: enabled && !!channelId,
    retry: 1,
    refetchInterval: enabled ? 60000 : false,
    refetchIntervalInBackground: false,
  });
}
export function useAddGroupMembers() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({channelId, usernames}: {channelId: string; usernames: string[]}) =>
      addGroupMembers(channelId, usernames),
    onSuccess: (_d, v) =>
      Promise.all([
        qc.invalidateQueries({queryKey: ['chat-members', v.channelId]}),
        qc.invalidateQueries({queryKey: ['chat-channels']}),
      ]),
  });
}
export function useRemoveGroupMembers() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({channelId, usernames}: {channelId: string; usernames: string[]}) =>
      removeGroupMembers(channelId, usernames),
    onSuccess: (_d, v) =>
      Promise.all([
        qc.invalidateQueries({queryKey: ['chat-members', v.channelId]}),
        qc.invalidateQueries({queryKey: ['chat-channels']}),
      ]),
  });
}
export function useDisbandGroup() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (channelId: string) => disbandGroup(channelId),
    onSuccess: (_d, channelId) => {
      qc.removeQueries({queryKey: ['chat-members', channelId]});
      return qc.invalidateQueries({queryKey: ['chat-channels']});
    },
  });
}
export function useOpenDm() {
  return useMutation({mutationFn: (username: string) => openDmWith(username)});
}
