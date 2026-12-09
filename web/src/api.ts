// Thin client for the JClaw HTTP API.

export type Locale = 'ja' | 'en'

export interface User {
  id: string
  username: string
  display_name: string
  email: string | null
  role: 'admin' | 'member'
  status: 'active' | 'disabled'
  locale: Locale
  created_at: string
  updated_at: string
}

export interface Instance {
  version: string
  needs_setup: boolean
  setup_token_required: boolean
  default_locale: Locale
  min_password_length: number
}

/** ApiError carries the stable error code returned by the server. */
export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
  ) {
    super(message)
  }
}

export async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { 'X-JClaw-Request': '1' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers,
      credentials: 'same-origin',
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, 'network', 'network error')
  }
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string } }).error
    throw new ApiError(res.status, err?.code ?? 'unknown', err?.message ?? res.statusText)
  }
  return data as T
}

export const api = {
  instance: () => request<Instance>('GET', '/api/instance'),
  me: () => request<{ user: User }>('GET', '/api/me').then((r) => r.user),
  setup: (body: {
    username: string
    display_name: string
    email?: string
    password: string
    locale: Locale
    setup_token?: string
  }) => request<{ user: User }>('POST', '/api/setup', body).then((r) => r.user),
  login: (username: string, password: string) =>
    request<{ user: User }>('POST', '/api/auth/login', { username, password }).then((r) => r.user),
  logout: () => request<void>('POST', '/api/auth/logout'),
  updateMe: (patch: { display_name?: string; email?: string; locale?: Locale }) =>
    request<{ user: User }>('PATCH', '/api/me', patch).then((r) => r.user),
  changePassword: (current_password: string, new_password: string) =>
    request<void>('POST', '/api/me/password', { current_password, new_password }),
  listUsers: () => request<{ users: User[] }>('GET', '/api/admin/users').then((r) => r.users),
  createUser: (body: {
    username: string
    display_name: string
    email?: string
    password: string
    role: 'admin' | 'member'
    locale: Locale
  }) => request<{ user: User }>('POST', '/api/admin/users', body).then((r) => r.user),
  updateUser: (id: string, patch: Partial<Pick<User, 'display_name' | 'role' | 'status' | 'locale'>>) =>
    request<{ user: User }>('PATCH', `/api/admin/users/${encodeURIComponent(id)}`, patch).then((r) => r.user),
  resetPassword: (id: string, password: string) =>
    request<void>('POST', `/api/admin/users/${encodeURIComponent(id)}/password`, { password }),
}

// --- chat ---

export interface UserSummary {
  id: string
  username: string
  display_name: string
  bot?: boolean
}

export interface Channel {
  id: string
  type: 'public' | 'private' | 'direct' | 'group'
  name: string
  display_name: string
  purpose: string
  last_post_at: number
  unread: number
  member: boolean
  peer: UserSummary | null
}

export interface ChatFile {
  id: string
  name: string
  mime_type: string
  size: number
  has_preview: boolean
}

export interface Post {
  id: string
  channel_id: string
  message: string
  type: string
  root_id: string
  create_at: number
  edit_at: number
  files: ChatFile[] | null
  user: UserSummary | null
}

export interface ChatEvent {
  type: 'post_created' | 'post_updated' | 'post_deleted' | 'channels_changed' | 'channel_viewed'
  channel_id: string
  post?: Post
}

const ch = (id: string) => `/api/chat/channels/${encodeURIComponent(id)}`

export const chatApi = {
  users: () => request<{ users: UserSummary[] }>('GET', '/api/chat/users').then((r) => r.users),
  channels: () => request<{ channels: Channel[] }>('GET', '/api/chat/channels').then((r) => r.channels),
  browse: () => request<{ channels: Channel[] }>('GET', '/api/chat/channels/browse').then((r) => r.channels),
  create: (display_name: string, purpose: string, isPrivate: boolean) =>
    request<{ channel: Channel }>('POST', '/api/chat/channels', { display_name, purpose, private: isPrivate }).then(
      (r) => r.channel,
    ),
  join: (id: string) => request<void>('POST', `${ch(id)}/join`),
  leave: (id: string) => request<void>('POST', `${ch(id)}/leave`),
  read: (id: string) => request<void>('POST', `${ch(id)}/read`),
  direct: (user_id: string) =>
    request<{ channel: Channel }>('POST', '/api/chat/direct', { user_id }).then((r) => r.channel),
  posts: (id: string, before = '', limit = 50) =>
    request<{ posts: Post[]; has_more: boolean }>(
      'GET',
      `${ch(id)}/posts?limit=${limit}${before ? `&before=${encodeURIComponent(before)}` : ''}`,
    ),
  send: (id: string, message: string, file_ids: string[] = []) =>
    request<{ post: Post }>('POST', `${ch(id)}/posts`, { message, file_ids }).then((r) => r.post),
  async upload(id: string, file: File): Promise<ChatFile> {
    const form = new FormData()
    form.append('file', file, file.name)
    let res: Response
    try {
      res = await fetch(`${ch(id)}/files`, {
        method: 'POST',
        headers: { 'X-JClaw-Request': '1' },
        credentials: 'same-origin',
        body: form,
      })
    } catch {
      throw new ApiError(0, 'network', 'network error')
    }
    const data = await res.json().catch(() => ({}))
    if (!res.ok) {
      const err = (data as { error?: { code?: string; message?: string } }).error
      throw new ApiError(res.status, err?.code ?? 'unknown', err?.message ?? res.statusText)
    }
    return (data as { file: ChatFile }).file
  },
  fileURL: (id: string, thumbnail = false) =>
    `/api/chat/files/${encodeURIComponent(id)}${thumbnail ? '?thumbnail=1' : ''}`,
}

// --- AI assistant ---

export interface AISettings {
  enabled: boolean
  protocol: 'openai' | 'anthropic'
  base_url: string
  model: string
  system_prompt: string
  has_api_key: boolean
  source: 'env' | 'settings'
}

export type AISettingsInput = Omit<AISettings, 'has_api_key' | 'source'> & { api_key?: string }

export const aiApi = {
  get: () => request<{ settings: AISettings }>('GET', '/api/admin/ai').then((r) => r.settings),
  put: (s: AISettingsInput) => request<{ settings: AISettings }>('PUT', '/api/admin/ai', s).then((r) => r.settings),
  test: (s: AISettingsInput) => request<{ ok: boolean; reply?: string; error?: string }>('POST', '/api/admin/ai/test', s),
}

export interface AdminChannel {
  id: string
  type: 'public' | 'private'
  display_name: string
  purpose: string
  members: number
  messages: number
  last_post_at: number
  default: boolean
}

export const adminChatApi = {
  channels: () => request<{ channels: AdminChannel[] }>('GET', '/api/admin/channels').then((r) => r.channels),
  archive: (id: string) => request<void>('POST', `/api/admin/channels/${encodeURIComponent(id)}/archive`),
}
