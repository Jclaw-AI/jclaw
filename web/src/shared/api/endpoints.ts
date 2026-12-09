import {apiUrl} from './config';
import type {WorkbenchGoal} from '../../data/workbenchGoal';
import type {WorkbenchFeedbackFeed, WorkbenchTask} from '../../data/workbenchTask';
import {apiJson, getSessionCookie, jsonBody, sessionTokenFromCookie} from './http';
import {teamPlanWeekPath} from '../../data/teamPlans';
import {
  callControlReconnectDelayMs,
  shouldScheduleCallControlReconnect,
} from '../callControlReconnect';
export function getWorkbenchGoals(targetUser?: string) {
  const query = targetUser ? '?target_user=' + encodeURIComponent(targetUser) : '';
  return apiJson<{
    enabled: boolean;
    available?: boolean;
    goals: WorkbenchGoal[];
    message?: string;
    scope?: 'participants' | 'department';
  }>('/api/plan/workbench-goals' + query);
}
export function getWorkbenchTasks(targetUser?: string) {
  const query = targetUser ? '?target_user=' + encodeURIComponent(targetUser) : '';
  return apiJson<{
    enabled: boolean;
    available?: boolean;
    tasks: WorkbenchTask[];
    version?: number;
    fetched_at?: string;
    message?: string;
  }>('/api/plan/workbench-tasks' + query);
}
export function getWorkbenchFeedback(targetUser?: string, itemId?: string) {
  const q = new URLSearchParams();
  if (targetUser) q.set('target_user', targetUser);
  if (itemId) q.set('item_id', itemId);
  const qs = q.toString();
  return apiJson<WorkbenchFeedbackFeed>('/api/plan/workbench-feedback' + (qs ? '?' + qs : ''));
}
export function getWorkbenchCandidates(
  targetUser: string | undefined,
  itemId: string,
  timeoutMs?: number,
) {
  const q = new URLSearchParams({item_id: itemId});
  if (targetUser) q.set('target_user', targetUser);
  return apiJson<unknown>('/api/plan/workbench-candidates?' + q.toString(), {}, timeoutMs);
}
export function getWorkbenchDailyId(itemId: string, timeoutMs?: number) {
  return apiJson<import('../../data/workbenchTask').WorkbenchDailyID>(
    '/api/plan/workbench-daily-id?item_id=' + encodeURIComponent(itemId),
    {},
    timeoutMs,
  );
}
import {
  PublishTaskInput,
  ReminderInput,
  SummaryTaskCreateInput,
  Task,
  TaskVoiceRemindersResponse,
  TasksResponse,
} from './types';
const LLM_TIMEOUT_MS = 120000;
export function listTasks() {
  return apiJson<TasksResponse>('/api/tasks?include_parents=1&limit=5000');
}
export type TaskQueryFilters = {
  scope?: 'all' | 'received' | 'sent' | 'involved' | 'approvals';
  creator?: string;
  assignee?: string;
  participants?: string[];
  status?: string;
  createdFrom?: string;
  updatedFrom?: string;
  updatedTo?: string;
  relevantFrom?: string;
  includeParents?: boolean;
  limit?: number;
};
export type TaskStatsFilters = TaskQueryFilters & {
  from?: string;
  to?: string;
  includeOpen?: boolean;
  planDate?: string;
};
export function taskQueryString(filters: TaskStatsFilters, cursor = '') {
  const params: [string, unknown][] = [
    ['scope', filters.scope],
    ['creator', filters.creator?.toLowerCase()],
    ['assignee', filters.assignee?.toLowerCase()],
    ['participants', filters.participants?.map((v) => v.toLowerCase()).join(',')],
    ['status', filters.status],
    ['created_from', filters.createdFrom],
    ['updated_from', filters.updatedFrom],
    ['updated_to', filters.updatedTo],
    ['relevant_from', filters.relevantFrom],
    ['include_parents', filters.includeParents ? '1' : ''],
    ['limit', filters.limit],
    ['from', filters.from],
    ['to', filters.to],
    ['include_open', filters.includeOpen ? '1' : ''],
    ['plan_date', filters.planDate],
    ['cursor', cursor],
  ];
  const encoded = params
    .filter(([, value]) => value !== undefined && value !== null && value !== '')
    .map(([key, value]) => `${encodeURIComponent(key)}=${encodeURIComponent(String(value))}`);
  return encoded.length ? `?${encoded.join('&')}` : '';
}
export type TaskPageResponse = {
  ok?: boolean;
  tasks: Record<string, unknown>[];
  count: number;
  has_more: boolean;
  next_cursor?: string;
};
export function listTaskPage(filters: TaskQueryFilters, cursor = '') {
  return apiJson<TaskPageResponse>(`/api/tasks/page${taskQueryString(filters, cursor)}`);
}
export function getTaskById(id: string, timeoutMs?: number) {
  return apiJson<{
    ok?: boolean;
    task?: Record<string, unknown>;
  }>(`/api/tasks/${encodeURIComponent(id)}`, {}, timeoutMs);
}
export function stopRecurringTask(templateId: string) {
  return apiJson<{
    ok?: boolean;
    error?: string;
    cancelled?: number;
  }>(`/api/tasks/recurring/${encodeURIComponent(templateId)}`, {method: 'DELETE'});
}
export function listTaskPool() {
  return apiJson<TasksResponse>('/api/tasks?pool=available&limit=500');
}
export function claimTaskPoolItem(taskId: string) {
  return apiJson<{
    ok?: boolean;
    task?: Task;
    error?: string;
  }>(`/api/tasks/${encodeURIComponent(taskId)}/receive`, {method: 'POST', body: jsonBody({})});
}
export function listColleagues() {
  return apiJson<Record<string, unknown>>('/api/colleagues?include_self=1').catch(() =>
    apiJson<Record<string, unknown>>('/api/team'),
  );
}
export function getChatMessages(
  channelId: string,
  options: {
    before?: string;
    since?: number;
  } = {},
) {
  const b = options.before ? `&before=${encodeURIComponent(options.before)}` : '';
  const s = options.since ? `&since=${encodeURIComponent(String(options.since))}` : '';
  return apiJson<{
    posts?: Record<string, unknown>[];
    now?: number;
    cross_company_read_only?: boolean;
    error?: string;
  }>(`/api/chat/messages?channel_id=${encodeURIComponent(channelId)}${b}${s}`);
}
export type ChatSearchHit = {
  post_id: string;
  channel_id: string;
  user_id: string;
  username?: string;
  display_name?: string;
  message: string;
  create_at: number;
  root_id?: string;
  type?: string;
  attachments?: {
    name?: string;
    kind?: string;
    mime_type?: string;
  }[];
};
export type ChatSearchResponse = {
  items: ChatSearchHit[];
  next_cursor?: string;
  has_more?: boolean;
};
export function searchChatHistory(input: {
  query: string;
  channelId?: string;
  sender?: string;
  type?: 'all' | 'image' | 'video' | 'audio' | 'file' | 'link';
  from?: number;
  to?: number;
  cursor?: string;
  limit?: number;
}) {
  return apiJson<ChatSearchResponse>('/api/chat/search', {
    method: 'POST',
    body: jsonBody({
      query: input.query,
      ...(input.channelId ? {channel_id: input.channelId} : {}),
      ...(input.sender ? {sender: input.sender} : {}),
      ...(input.type && input.type !== 'all' ? {type: input.type} : {}),
      ...(input.from ? {from: input.from} : {}),
      ...(input.to ? {to: input.to} : {}),
      ...(input.cursor ? {cursor: input.cursor} : {}),
      limit: input.limit || 20,
    }),
  });
}
export function getChatMessagesAround(channelId: string, postId: string) {
  return apiJson<{
    posts?: Record<string, unknown>[];
    target_id?: string;
    has_older?: boolean;
    has_newer?: boolean;
    now?: number;
  }>(
    `/api/chat/messages/around?channel_id=${encodeURIComponent(channelId)}&post_id=${encodeURIComponent(postId)}&before=20&after=20`,
  );
}
export function sendChatMessage(
  channelId: string,
  message: string,
  opts: {
    clientMsgId?: string;
    fileIds?: string[];
    rootId?: string;
    replyTo?: string;
  } = {},
) {
  return apiJson<{
    post?: {
      id?: string;
      root_id?: string;
    };
    error?: string;
  }>('/api/chat/send', {
    method: 'POST',
    body: jsonBody({
      channel_id: channelId,
      message,
      ...(opts.clientMsgId ? {client_msg_id: opts.clientMsgId} : {}),
      file_ids: opts.fileIds ?? [],
      ...(opts.rootId ? {root_id: opts.rootId} : {}),
      ...(opts.replyTo ? {reply_to: opts.replyTo} : {}),
    }),
  });
}
export function recallChatMessage(postId: string) {
  return apiJson<{
    ok?: boolean;
    post_id?: string;
    error?: string;
    need_relogin?: boolean;
  }>('/api/chat/delete-post', {method: 'POST', body: jsonBody({post_id: postId})});
}
export function forwardChatMessage(
  sourcePostId: string,
  target: {
    channelId?: string;
    username?: string;
  },
  comment?: string,
) {
  return apiJson<{
    ok?: boolean;
    post?: {
      id?: string;
      create_at?: number;
      channel_id?: string;
    };
    error?: string;
    need_relogin?: boolean;
  }>('/api/chat/forward', {
    method: 'POST',
    body: jsonBody({
      source_post_id: sourcePostId,
      ...(target.channelId ? {target_channel_id: target.channelId} : {}),
      ...(target.username ? {target_username: target.username} : {}),
      ...(comment ? {comment} : {}),
    }),
  });
}
export function createGroupChat(usernames: string[]) {
  return apiJson<{
    channel_id?: string;
    display_name?: string;
    warning?: string;
    error?: string;
  }>('/api/chat/group', {method: 'POST', body: jsonBody({usernames})});
}
export function renameChannel(channelId: string, displayName: string) {
  return apiJson<{
    ok?: boolean;
    id?: string;
    display_name?: string;
    error?: string;
  }>(`/api/channels/${encodeURIComponent(channelId)}/rename`, {
    method: 'POST',
    body: jsonBody({display_name: displayName}),
  });
}
export function getChatMembers(channelId: string) {
  return apiJson<{
    ok?: boolean;
    members?: any[];
    count?: number;
    owner_username?: string;
    announcement?: string;
    is_owner?: boolean;
    announcement_version?: number;
    announcement_updated_at?: number;
    announcement_is_read?: boolean;
    announcement_read_count?: number;
    announcement_member_count?: number;
    error?: string;
  }>(`/api/chat/members?channel_id=${encodeURIComponent(channelId)}`);
}
export function updateGroupAnnouncement(channelId: string, announcement: string) {
  return apiJson<{
    ok?: boolean;
    owner_username?: string;
    announcement?: string;
    error?: string;
  }>('/api/chat/group/settings', {
    method: 'POST',
    body: jsonBody({channel_id: channelId, announcement}),
  });
}
export function markGroupAnnouncementRead(channelId: string) {
  return apiJson<{
    ok?: boolean;
    announcement_is_read?: boolean;
    announcement_read_count?: number;
    error?: string;
  }>('/api/chat/group/settings', {
    method: 'POST',
    body: jsonBody({channel_id: channelId, mark_read: true}),
  });
}
export function updateGroupMembers(
  channelId: string,
  action: 'add' | 'remove',
  usernames: string[],
) {
  return apiJson<{
    ok?: boolean;
    changed_usernames?: string[];
    failed_usernames?: string[];
    warning?: string;
    error?: string;
  }>('/api/chat/group/members', {
    method: 'POST',
    body: jsonBody({channel_id: channelId, action, usernames}),
  });
}
export function addGroupMembers(channelId: string, usernames: string[]) {
  return updateGroupMembers(channelId, 'add', usernames);
}
export function removeGroupMembers(channelId: string, usernames: string[]) {
  return updateGroupMembers(channelId, 'remove', usernames);
}
export function disbandGroup(channelId: string) {
  return apiJson<{
    ok?: boolean;
    disbanded?: boolean;
    error?: string;
  }>('/api/chat/group/disband', {method: 'POST', body: jsonBody({channel_id: channelId})});
}
export function chatTaskAction(postId: string, action: string) {
  return apiJson<{
    task_id?: string;
    error?: string;
  }>('/api/chat/task-action', {
    method: 'POST',
    body: jsonBody({post_id: postId, action}),
  });
}
export function translateChatMessage(
  channelId: string,
  postId: string,
  targetLocale: string,
  text?: string,
) {
  return apiJson<{
    translated_text?: string;
    ok?: boolean;
    warning?: string;
    provider?: string;
    error?: string;
  }>('/api/chat/translate', {
    method: 'POST',
    body: jsonBody({
      channel_id: channelId,
      post_id: postId,
      target_locale: targetLocale,
      ...(text ? {text} : {}),
    }),
  });
}
export function translateDynamicText(text: string, targetLocale: string) {
  const postId = `dynamic-${hashText(text)}-${targetLocale}`;
  return apiJson<{
    translated_text?: string;
    ok?: boolean;
    warning?: string;
    provider?: string;
    error?: string;
  }>(
    '/api/chat/translate',
    {
      method: 'POST',
      body: jsonBody({
        channel_id: 'dynamic-field',
        post_id: postId,
        target_locale: targetLocale,
        text,
      }),
    },
    60000,
  );
}
function hashText(text: string): string {
  let h = 2166136261;
  for (let i = 0; i < text.length; i += 1) {
    h ^= text.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return (h >>> 0).toString(36);
}
export function transcribeVoice(blob: Blob, mime: string, name: string) {
  return apiJson<{
    ok?: boolean;
    text?: string;
    error?: string;
  }>('/api/livekit/transcribe', {
    method: 'POST',
    body: blob,
    headers: {'Content-Type': mime || 'audio/webm', 'x-file-name': encodeURIComponent(name)},
  });
}
const UPLOAD_TIMEOUT_MS = 600000;
export function uploadChatAttachment(channelId: string, file: Blob, name: string, mime: string) {
  return apiJson<{
    file_ids?: string[];
    error?: string;
  }>(
    `/api/chat/upload?channel_id=${encodeURIComponent(channelId)}`,
    {
      method: 'POST',
      body: file,
      headers: {'Content-Type': mime, 'x-file-name': encodeURIComponent(name)},
    },
    UPLOAD_TIMEOUT_MS,
  );
}
export function openDmWith(username: string) {
  return apiJson<Record<string, unknown>>('/api/chat/dm-with', {
    method: 'POST',
    body: jsonBody({username}),
  });
}
export function markChatRead(channelId: string) {
  return apiJson<Record<string, unknown>>('/api/chat/mark-read', {
    method: 'POST',
    body: jsonBody({channel_id: channelId}),
  });
}
export function listChannels() {
  return apiJson<{
    channels?: Record<string, unknown>[];
  }>('/api/channels');
}
export function taskAction(taskId: string, path: string, body: Record<string, unknown> = {}) {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>(`/api/tasks/${encodeURIComponent(taskId)}/${path}`, {method: 'POST', body: jsonBody(body)});
}
export function patchTask(taskId: string, body: Record<string, unknown>) {
  return apiJson<{
    ok?: boolean;
    error?: string;
    task?: Task;
    warning?: string;
  }>(`/api/tasks/${encodeURIComponent(taskId)}/patch`, {method: 'PUT', body: jsonBody(body)});
}
export function deleteTask(taskId: string) {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>(`/api/tasks/${encodeURIComponent(taskId)}`, {method: 'DELETE'});
}
export function getCallDetail(callSessionId: string) {
  return apiJson<Record<string, unknown>>(`/api/calls/${encodeURIComponent(callSessionId)}`);
}
export function listResources(q = '', type = '') {
  const p = new URLSearchParams();
  if (type) p.set('type', type);
  if (q) p.set('q', q);
  p.set('fields', 'summary');
  const qs = p.toString();
  return apiJson<{
    count?: number;
    resources?: Record<string, unknown>[];
    withheld_count?: number;
    withheld_by_type?: Record<string, number>;
  }>(`/api/resources${qs ? `?${qs}` : ''}`);
}
export function getResourceById(id: string) {
  return apiJson<{
    ok?: boolean;
    resource?: Record<string, unknown>;
  }>(`/api/resources/${encodeURIComponent(id)}`);
}
export type NotifAction = {
  id: string;
  label: string;
  style?: 'primary' | 'danger' | 'neutral';
  requires_note?: boolean;
};
export type NotifTarget = {
  type?: string;
  id?: string;
  task_id?: string;
};
export type NotifFlowStep = {
  label: string;
  approvers: string[];
  status: 'approved' | 'current' | 'pending' | 'returned' | 'rejected' | 'skipped' | string;
  by?: string;
  at?: string;
  note?: string;
};
export type NotifFlow = {
  steps: NotifFlowStep[];
  current: number;
  status: string;
  summary: string;
};
export type NotifItem = {
  id: string;
  kind: string;
  title: string;
  body?: string;
  flow?: NotifFlow;
  title_key?: string;
  body_key?: string;
  ref_type?: string;
  ref_id?: string;
  actor?: string;
  payload?: Record<string, unknown>;
  created_at?: string;
  read_at?: string | null;
  category?: string;
  priority?: 'critical' | 'high' | 'normal' | 'low';
  actionable?: boolean;
  actions?: NotifAction[];
  target?: NotifTarget;
};
export type AnnouncementItem = {
  id: string;
  title?: string;
  content_md?: string;
  pinned?: boolean;
  status?: string;
  publish_at?: string;
  expires_at?: string | null;
  created_by?: string;
};
export function listAnnouncements(cursor = '', limit = 50) {
  const q = new URLSearchParams({limit: String(limit)});
  if (cursor) q.set('cursor', cursor);
  return apiJson<{
    ok?: boolean;
    items?: AnnouncementItem[];
    has_more?: boolean;
    next_cursor?: string;
    error?: string;
  }>(`/api/announcements?${q.toString()}`);
}
export function getAnnouncement(id: string) {
  return apiJson<{
    ok?: boolean;
    announcement?: AnnouncementItem;
    error?: string;
  }>(`/api/announcements/${encodeURIComponent(id)}`);
}
export function listNotifications(
  cursor = '',
  unread = false,
  limit = 30,
  category = '',
  lang = '',
  view = '',
) {
  const q = new URLSearchParams({limit: String(limit), unread: unread ? '1' : '0'});
  if (cursor) q.set('cursor', cursor);
  if (category && category !== 'all') q.set('category', category);
  if (lang) q.set('lang', lang);
  if (view) q.set('view', view);
  return apiJson<{
    ok?: boolean;
    items?: NotifItem[];
    unread_count?: number;
    category_unread_count?: number;
    next_cursor?: string;
    error?: string;
  }>(`/api/notifications?${q.toString()}`);
}
export function markNotificationsRead(ids: string[]) {
  return apiJson<{
    ok?: boolean;
    updated?: number;
    unread_count?: number;
  }>('/api/notifications/read', {method: 'POST', body: jsonBody({ids})});
}
export function actOnNotification(
  id: string,
  action: string,
  note?: string,
  confirmOverride = false,
) {
  const body: Record<string, unknown> = note ? {action, note} : {action};
  if (confirmOverride) body.confirm_override = true;
  return apiJson<{
    ok?: boolean;
    error?: string;
    stale?: boolean;
    item?: NotifItem;
    unread_count?: number;
  }>(`/api/notifications/${encodeURIComponent(id)}/action`, {method: 'POST', body: jsonBody(body)});
}
export function markAllNotificationsRead(category = '') {
  const body = category && category !== 'all' ? {category} : {};
  return apiJson<{
    ok?: boolean;
    updated?: number;
    unread_count?: number;
    error?: string;
  }>('/api/notifications/read-all', {method: 'POST', body: jsonBody(body)});
}
export type NotifFlowCount = {
  flow: string;
  name: string;
  count: number;
};
export type NotifSummary = {
  ok?: boolean;
  error?: string;
  unread?: number;
  todo?: {
    total?: number;
    approvals?: {
      count?: number;
      by_flow?: NotifFlowCount[];
    };
    reports?: number;
    plans?: number;
  };
  mine?: {
    pending?: number;
    pending_by_flow?: NotifFlowCount[];
    decided_today?: number;
  };
  handled_today?: number;
};
export function getNotificationSummary() {
  return apiJson<NotifSummary>('/api/notifications/summary');
}
export function publishTask(input: PublishTaskInput) {
  return apiJson<{
    ok?: boolean;
    task?: Task;
    error?: string;
  }>('/api/tasks', {
    method: 'POST',
    body: jsonBody(input),
  });
}
export function createTaskFromCallSummary(input: SummaryTaskCreateInput) {
  return apiJson<{
    ok?: boolean;
    task?: Task;
    deduped?: boolean;
    error?: string;
  }>('/api/tasks/from-call-summary', {
    method: 'POST',
    body: jsonBody(input),
  });
}
export function createReminder(input: ReminderInput) {
  return apiJson<{
    ok?: boolean;
    id?: string;
  }>('/api/reminders', {
    method: 'POST',
    body: jsonBody(input),
  });
}
export function getPlanWeek(weekOf: string, user?: string) {
  const q = user
    ? `?week_of=${encodeURIComponent(weekOf)}&user=${encodeURIComponent(user)}`
    : `?week_of=${encodeURIComponent(weekOf)}`;
  return apiJson<Record<string, unknown>>(`/api/plan/week${q}`);
}
export function getPlanWeekTeam(weekOf: string) {
  return apiJson<Record<string, unknown>>(teamPlanWeekPath(weekOf));
}
export function createPlanItem(body: Record<string, unknown>) {
  return apiJson<Record<string, unknown>>('/api/plan/items', {
    method: 'POST',
    body: jsonBody(body),
  });
}
export function patchPlanItem(id: string, body: Record<string, unknown>, timeoutMs?: number) {
  return apiJson<Record<string, unknown>>(
    `/api/plan/items/${encodeURIComponent(id)}`,
    {method: 'PATCH', body: jsonBody(body)},
    timeoutMs,
  );
}
export function deletePlanItem(id: string) {
  return apiJson<Record<string, unknown>>(`/api/plan/items/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}
export function submitPlanWeek(weekOf: string) {
  return apiJson<Record<string, unknown>>('/api/plan/submit', {
    method: 'POST',
    body: jsonBody({week_of: weekOf}),
  });
}
export function getPlanReview(weekOf: string) {
  return apiJson<Record<string, unknown>>(`/api/plan/review?week_of=${encodeURIComponent(weekOf)}`);
}
export function suggestPlanField(
  field: 'deliverable' | 'hours' | 'quadrant',
  body: {
    title: string;
    description?: string;
    plan_kind?: string;
  },
) {
  return apiJson<{
    ok?: boolean;
    suggestion?: string;
    error?: string;
  }>('/api/plan/suggest', {method: 'POST', body: jsonBody({field, ...body})}, LLM_TIMEOUT_MS);
}
export type PlanSuggestion = {
  deliverable?: string;
  deliverable_type?: string;
  hours?: number | string;
  quadrant?: string;
  description?: string;
};
export function suggestPlan(body: {
  title: string;
  description?: string;
  plan_kind?: string;
  fields?: string[];
}) {
  return apiJson<{
    ok?: boolean;
    suggestion?: PlanSuggestion;
    error?: string;
  }>('/api/plan/suggest', {method: 'POST', body: jsonBody(body)}, LLM_TIMEOUT_MS);
}
export function getPlanRetro(weekOf: string, user?: string) {
  const q = user
    ? `?week_of=${encodeURIComponent(weekOf)}&user=${encodeURIComponent(user)}`
    : `?week_of=${encodeURIComponent(weekOf)}`;
  return apiJson<Record<string, unknown>>(`/api/plan/retro${q}`);
}
export function approvePlanItem(id: string) {
  return apiJson<Record<string, unknown>>(`/api/plan/items/${encodeURIComponent(id)}/approve`, {
    method: 'POST',
    body: jsonBody({}),
  });
}
export function returnPlanItem(id: string, reason: string) {
  return apiJson<Record<string, unknown>>(`/api/plan/items/${encodeURIComponent(id)}/return`, {
    method: 'POST',
    body: jsonBody({reason}),
  });
}
export function retractPlanItem(id: string) {
  return apiJson<Record<string, unknown>>(`/api/plan/items/${encodeURIComponent(id)}/retract`, {
    method: 'POST',
    body: jsonBody({}),
  });
}
export function insertPlanItem(body: Record<string, unknown>) {
  return apiJson<Record<string, unknown>>('/api/plan/insert', {
    method: 'POST',
    body: jsonBody(body),
  });
}
export function getPlanPool() {
  return apiJson<{
    ok?: boolean;
    scope?: 'dept' | 'all';
    viewer_dept?: string;
    departments?: string[];
    items?: unknown[];
    error?: string;
  }>('/api/plan/pool');
}
export function claimPlanPoolItem(body: {id: string; estimate_hours?: number; plan_date?: string}) {
  return apiJson<{
    ok?: boolean;
    item?: unknown;
    removed_id?: string;
    error?: string;
  }>('/api/plan/pool/claim', {method: 'POST', body: jsonBody(body)});
}
export function dispatchPlanPoolItem(body: {
  id: string;
  target_user: string;
  estimate_hours?: number;
  plan_date?: string;
}) {
  return apiJson<{
    ok?: boolean;
    item?: unknown;
    removed_id?: string;
    error?: string;
  }>('/api/plan/pool/dispatch', {method: 'POST', body: jsonBody(body)});
}
export function setPlanDayOrder(date: string, ids: string[]) {
  return apiJson<{
    ok?: boolean;
    error?: string;
    items?: unknown[];
  }>('/api/plan/day-order', {
    method: 'POST',
    body: jsonBody({date, ids}),
  });
}
export type SettleContinueBody = {
  id: string;
  actual_hours?: number;
  phase_note?: string;
  continue_date: string;
  continue_hours: number;
  allow_rest_day?: boolean;
};
export function settlePlanContinue(body: SettleContinueBody) {
  return apiJson<{
    ok?: boolean;
    error?: string;
    rest_day?: boolean;
    reason?: string;
    limit?: boolean;
    remaining_hours?: number;
    settled?: Record<string, unknown>;
    next?: Record<string, unknown>;
  }>('/api/plan/settle-continue', {method: 'POST', body: jsonBody(body)});
}
export type PlanSeriesStat = {
  series_id: string;
  title: string;
  owner: string;
  total_actual_hours: number;
  total_estimate_hours: number;
  chunks: number;
  first_date: string;
  last_date: string;
  closed: boolean;
};
export function getPlanWorkload(params: {user?: string; from?: string; to?: string}) {
  const q = new URLSearchParams();
  if (params.user) q.set('user', params.user);
  if (params.from) q.set('from', params.from);
  if (params.to) q.set('to', params.to);
  const qs = q.toString();
  return apiJson<{
    ok?: boolean;
    error?: string;
    series?: PlanSeriesStat[];
  }>(`/api/plan/workload${qs ? '?' + qs : ''}`);
}
export function uploadFile(scope: string, file: Blob, name: string, mime: string) {
  return apiJson<{
    file_id?: string;
    id?: string;
    name?: string;
    mime?: string;
    size?: number;
    url?: string;
    error?: string;
  }>(
    `/api/resources/files/upload?scope=${encodeURIComponent(scope)}`,
    {
      method: 'POST',
      body: file,
      headers: {'Content-Type': mime, 'x-file-name': encodeURIComponent(name)},
    },
    180000,
  );
}
export function listFeedback(path: string) {
  return apiJson<unknown>(path);
}
export function getFeedback(id: string) {
  return apiJson<unknown>(`/api/feedback/${encodeURIComponent(id)}`);
}
export function submitFeedback(body: unknown) {
  return apiJson<{
    ok?: boolean;
    item?: unknown;
    error?: string;
  }>('/api/feedback', {method: 'POST', body: jsonBody(body)});
}
export function patchFeedback(
  id: string,
  body: {
    status?: string;
    reply?: string;
  },
) {
  return apiJson<{
    ok?: boolean;
    item?: unknown;
    error?: string;
  }>(`/api/feedback/${encodeURIComponent(id)}`, {method: 'PATCH', body: jsonBody(body)});
}
export function listTaskComments(taskId: string) {
  return apiJson<{
    comments?: Record<string, unknown>[];
  }>(`/api/tasks/${encodeURIComponent(taskId)}/comments`);
}
export function listTaskVoiceReminders(taskId: string) {
  return apiJson<TaskVoiceRemindersResponse>(
    `/api/tasks/${encodeURIComponent(taskId)}/voice-reminders`,
  );
}
export function postTaskComment(
  taskId: string,
  body: string,
  attachments?: Record<string, unknown>[],
) {
  return apiJson<{
    mm_sync_status?: string;
    error?: string;
  }>(`/api/tasks/${encodeURIComponent(taskId)}/comments`, {
    method: 'POST',
    body: jsonBody({body, ...(attachments ? {attachments} : {})}),
  });
}
export function revealResource(id: string, reason: string) {
  return apiJson<{
    has_secret?: boolean;
    plaintext?: string;
    credential_plaintext?: string;
    ttl_seconds?: number;
    error?: string;
  }>(`/api/resources/${encodeURIComponent(id)}/reveal`, {method: 'POST', body: jsonBody({reason})});
}
export function createResource(body: Record<string, unknown>) {
  return apiJson<{
    ok?: boolean;
    id?: string;
    error?: string;
  }>('/api/resources', {
    method: 'POST',
    body: jsonBody(body),
  });
}
export function updateResource(id: string, body: Record<string, unknown>) {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>(`/api/resources/${encodeURIComponent(id)}`, {
    method: 'PUT',
    body: jsonBody(body),
  });
}
export function deleteResourceById(id: string) {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>(`/api/resources/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}
export function listResourceFolders() {
  return apiJson<{
    ok?: boolean;
    folders?: Record<string, unknown>[];
    error?: string;
  }>('/api/resource-folders');
}
export function createResourceFolder(body: {
  name: string;
  parent_id?: string | null;
  visibility?: string;
}) {
  return apiJson<{
    ok?: boolean;
    id?: string;
    error?: string;
  }>('/api/resource-folders', {method: 'POST', body: jsonBody(body)});
}
export function patchResourceFolder(
  id: string,
  body: {
    name?: string;
    parent_id?: string | null;
    visibility?: string;
  },
) {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>(`/api/resource-folders/${encodeURIComponent(id)}`, {method: 'PATCH', body: jsonBody(body)});
}
export function deleteResourceFolder(id: string) {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>(`/api/resource-folders/${encodeURIComponent(id)}`, {method: 'DELETE'});
}
export function updateDisplayName(displayName: string) {
  return apiJson<{
    error?: string;
  }>('/api/me/display-name', {
    method: 'PUT',
    body: jsonBody({display_name: displayName}),
  });
}
export function uploadAvatar(mime: string, base64: string) {
  return apiJson<{
    version?: number;
    error?: string;
  }>('/api/me/avatar', {
    method: 'POST',
    body: jsonBody({mime, base64}),
  });
}
export function getAvatarVersions() {
  return apiJson<{
    users?: Record<string, number>;
  }>('/api/me/avatars');
}
export function resetMmPassword(newPassword: string) {
  return apiJson<{
    error?: string;
  }>('/api/me/reset-mm-password', {
    method: 'POST',
    body: jsonBody({new_password: newPassword}),
  });
}
export function getNotificationPrefs() {
  return apiJson<{
    preferences?: Record<string, boolean>;
    error?: string;
  }>('/api/notification-preferences');
}
export function putNotificationPrefs(preferences: Record<string, boolean>) {
  return apiJson<{
    preferences?: Record<string, boolean>;
    error?: string;
  }>('/api/notification-preferences', {method: 'PUT', body: jsonBody({preferences})});
}
export function listReleaseNotes(limit = 5) {
  return apiJson<{
    notes?: Record<string, unknown>[];
  }>(`/api/release-notes?limit=${limit}`);
}
export function getCallToken(body: Record<string, unknown>) {
  return apiJson<Record<string, unknown>>('/api/pwa-call/token', {
    method: 'POST',
    body: jsonBody(body),
  });
}
export function getCallRealtimeTranscriptionToken(body: Record<string, unknown>, timeoutMs = 5000) {
  return apiJson<{
    ok?: boolean;
    error?: string;
    ws_url?: string;
    call_session_id?: string;
  }>(
    '/api/pwa-call/realtime-transcription/token',
    {
      method: 'POST',
      body: jsonBody(body),
    },
    timeoutMs,
  );
}
export function startCallRecording(body: Record<string, unknown>) {
  return apiJson<{
    ok?: boolean;
    error?: string;
    state?: string;
    status?: string;
    recording?: Record<string, unknown>;
  }>('/api/pwa-call/recording/start', {
    method: 'POST',
    body: jsonBody(body),
  });
}
export function stopCallRecording(room: string) {
  return apiJson<Record<string, unknown>>('/api/pwa-call/recording/stop', {
    method: 'POST',
    body: jsonBody({room}),
  });
}
export function postCallPresence(state: 'in_call' | 'in_meeting' | 'idle') {
  return apiJson<Record<string, unknown>>(
    '/api/pwa-call/presence',
    {
      method: 'POST',
      body: jsonBody({state}),
      keepalive: state === 'idle',
    },
    4000,
  ).catch(() => undefined);
}
export function endCall(body: Record<string, unknown>) {
  return apiJson<Record<string, unknown>>('/api/pwa-call/end', {
    method: 'POST',
    body: jsonBody(body),
  });
}
export function getCallStatus(callSessionId: string, channelId?: string) {
  const channel = channelId ? `&channel_id=${encodeURIComponent(channelId)}` : '';
  return apiJson<{
    ok?: boolean;
    call_session_id?: string;
    room?: string;
    channel_id?: string;
    status?: string;
    terminal?: boolean;
    participant_state?: string;
    is_participant?: boolean;
    is_initiator?: boolean;
    can_rejoin?: boolean;
    can_request_join?: boolean;
  }>(`/api/pwa-call/status?call_session_id=${encodeURIComponent(callSessionId)}${channel}`);
}
export function requestCallJoin(callSessionId: string, channelId: string) {
  return apiJson<{
    ok?: boolean;
    status?: string;
    can_rejoin?: boolean;
    error?: string;
  }>('/api/pwa-call/join-request', {
    method: 'POST',
    body: jsonBody({call_session_id: callSessionId, channel_id: channelId}),
  });
}
export function decideCallJoin(callSessionId: string, requester: string, approved: boolean) {
  return apiJson<{
    ok?: boolean;
    status?: string;
    error?: string;
  }>('/api/pwa-call/join-request/decide', {
    method: 'POST',
    body: jsonBody({call_session_id: callSessionId, requester, approved}),
  });
}
export function listIncomingCalls() {
  return apiJson<{
    calls?: Record<string, unknown>[];
  }>('/api/incoming-call/me');
}
export function answerIncomingCall(room: string, callSessionId?: string) {
  return apiJson<Record<string, unknown>>('/api/incoming-call/answer', {
    method: 'POST',
    body: jsonBody({room, ...(callSessionId ? {call_session_id: callSessionId} : {})}),
  });
}
export function dismissIncomingCall(room: string, callSessionId?: string) {
  return apiJson<Record<string, unknown>>('/api/incoming-call/dismiss', {
    method: 'POST',
    body: jsonBody({room, ...(callSessionId ? {call_session_id: callSessionId} : {})}),
  });
}
export type CallControlEvent = {
  kind: string;
  room: string;
  call_session_id?: string;
  channel_id?: string;
  actor?: string;
  actor_display?: string;
  reason?: string;
  requester?: string;
  approved?: boolean;
  caller?: string;
  caller_display?: string;
};
export function subscribeCallControlEvents(onEvent: (event: CallControlEvent) => void): () => void {
  let closed = false;
  let xhr: XMLHttpRequest | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let heartbeatTimer: ReturnType<typeof setTimeout> | null = null;
  let consumed = 0;
  let buffer = '';
  let attempt = 0;
  const heartbeatTimeoutMs = 70000;
  function scheduleReconnect(source: XMLHttpRequest | null) {
    if (
      !shouldScheduleCallControlReconnect({
        closed,
        reconnectPending: reconnectTimer !== null,
        fromCurrentRequest: source === xhr,
      })
    )
      return;
    if (heartbeatTimer) clearTimeout(heartbeatTimer);
    heartbeatTimer = null;
    const delay = callControlReconnectDelayMs(attempt);
    attempt += 1;
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      connect();
    }, delay);
  }
  function armHeartbeat() {
    if (heartbeatTimer) clearTimeout(heartbeatTimer);
    heartbeatTimer = setTimeout(() => {
      heartbeatTimer = null;
      const stalled = xhr;
      try {
        stalled?.abort();
      } catch {}
      scheduleReconnect(stalled);
    }, heartbeatTimeoutMs);
  }
  function parseBlock(block: string) {
    let eventName = 'message';
    const dataLines: string[] = [];
    block.split('\n').forEach((line) => {
      if (line.startsWith('event:')) eventName = line.slice(6).trim();
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trim());
    });
    if (eventName === 'heartbeat') {
      armHeartbeat();
      return;
    }
    if (eventName === 'ready') {
      armHeartbeat();
      onEvent({kind: 'ready', room: ''});
      return;
    }
    if (
      eventName !== 'incoming-call' &&
      eventName !== 'call-ended' &&
      eventName !== 'call-declined' &&
      eventName !== 'call-answered' &&
      eventName !== 'call-cancel' &&
      eventName !== 'call-missed' &&
      eventName !== 'call-join-requested' &&
      eventName !== 'call-join-approved' &&
      eventName !== 'call-join-declined'
    ) {
      return;
    }
    armHeartbeat();
    let data: Record<string, unknown> = {};
    try {
      data = JSON.parse(dataLines.join('\n') || '{}');
    } catch {
      data = {};
    }
    onEvent({
      kind: String(data.kind || eventName),
      room: String(data.room || ''),
      call_session_id: String(data.call_session_id || data.callSessionId || ''),
      channel_id: String(data.channel_id || data.channelId || ''),
      actor: String(data.actor || ''),
      actor_display: String(data.actor_display || data.actorDisplay || ''),
      reason: String(data.reason || ''),
      requester: String(data.requester || ''),
      approved: data.approved === true,
      caller: String(data.caller || ''),
      caller_display: String(data.caller_display || data.callerDisplay || ''),
    });
  }
  function consumeChunk(text: string) {
    buffer += text;
    const blocks = buffer.split('\n\n');
    buffer = blocks.pop() || '';
    blocks.forEach(parseBlock);
  }
  function connect() {
    if (closed) return;
    consumed = 0;
    buffer = '';
    const request = new XMLHttpRequest();
    xhr = request;
    xhr.open('GET', apiUrl('/api/desktop/events'));
    xhr.setRequestHeader('Accept', 'text/event-stream');
    const cookie = getSessionCookie();
    if (cookie) {
      try {
        xhr.setRequestHeader('Cookie', cookie);
      } catch {}
      const token = sessionTokenFromCookie(cookie);
      if (token) xhr.setRequestHeader('X-JClaw-Session', token);
    }
    try {
      (
        xhr as XMLHttpRequest & {
          withCredentials: boolean;
        }
      ).withCredentials = true;
    } catch {}
    xhr.onprogress = () => {
      const text = xhr?.responseText || '';
      if (text.length <= consumed) return;
      const chunk = text.slice(consumed);
      consumed = text.length;
      attempt = 0;
      consumeChunk(chunk);
    };
    xhr.onerror = () => scheduleReconnect(request);
    xhr.onload = () => scheduleReconnect(request);
    xhr.onabort = () => scheduleReconnect(request);
    xhr.onreadystatechange = () => {
      if (xhr && xhr.readyState === 1) {
        attempt = 0;
        armHeartbeat();
      }
    };
    try {
      xhr.send();
    } catch {
      scheduleReconnect(request);
    }
  }
  connect();
  return () => {
    closed = true;
    if (reconnectTimer) clearTimeout(reconnectTimer);
    if (heartbeatTimer) clearTimeout(heartbeatTimer);
    try {
      xhr?.abort();
    } catch {}
  };
}
export function getDatasetPermissions() {
  return apiJson<{
    ok?: boolean;
    can_create?: boolean;
  }>('/api/resources/dataset-permissions');
}
export function listResourceAudit(limit = 200) {
  return apiJson<{
    events?: Record<string, unknown>[];
    count?: number;
  }>(`/api/resources/audit?limit=${limit}`);
}
export type ChatPushSettings = {
  enabled: boolean;
  token_hint: string;
  token_issued_at: string;
  mm_token_ready: boolean;
  ws_url: string;
  active_connections: number;
  webhook_enabled?: boolean;
  webhook_url?: string;
  webhook_secret_hint?: string;
  webhook_secret_issued_at?: string;
  webhook_stats?: {
    pending?: number;
    failed_24h?: number;
    last_delivered_at?: string;
  };
  error?: string;
};
export function getChatPushSettings() {
  return apiJson<ChatPushSettings>('/api/chat/push/settings');
}
export function setChatPushEnabled(enabled: boolean) {
  return apiJson<ChatPushSettings>('/api/chat/push/settings', {
    method: 'PUT',
    body: jsonBody({enabled}),
  });
}
export function issueChatPushToken() {
  return apiJson<{
    token?: string;
    token_hint?: string;
    token_issued_at?: string;
    error?: string;
  }>('/api/chat/push/token', {method: 'POST'});
}
export function revokeChatPushToken() {
  return apiJson<{
    ok?: boolean;
    error?: string;
  }>('/api/chat/push/token', {method: 'DELETE'});
}
export type ChatPushDelivery = {
  id: number;
  message_id: string;
  event_id: string;
  status: 'pending' | 'delivered' | 'failed';
  attempts: number;
  last_status_code?: number;
  last_error?: string;
  created_at: string;
  delivered_at?: string;
};
export function setChatPushWebhook(enabled: boolean, url: string) {
  return apiJson<ChatPushSettings>('/api/chat/push/webhook', {
    method: 'PUT',
    body: jsonBody({enabled, url}),
  });
}
export function issueChatPushWebhookSecret() {
  return apiJson<{
    secret?: string;
    webhook_secret_hint?: string;
    error?: string;
  }>('/api/chat/push/webhook/secret', {method: 'POST'});
}
export function testChatPushWebhook() {
  return apiJson<{
    status_code?: number;
    error?: string;
    latency_ms?: number;
  }>('/api/chat/push/webhook/test', {method: 'POST'}, 20000);
}
export function listChatPushDeliveries(status = '', limit = 50) {
  const p = new URLSearchParams();
  if (status) p.set('status', status);
  p.set('limit', String(limit));
  return apiJson<{
    deliveries?: ChatPushDelivery[];
    error?: string;
  }>(`/api/chat/push/webhook/deliveries?${p.toString()}`);
}
