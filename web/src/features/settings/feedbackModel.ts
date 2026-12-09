export type FeedbackCategory = 'bug' | 'suggestion' | 'other';
export type FeedbackStatus = 'open' | 'in_progress' | 'resolved' | 'closed';
export type FeedbackScope = 'mine' | 'pending' | 'all';
export type FeedbackAttachment = {
  file_id: string;
  name: string;
  mime: string;
  url: string;
};
export type FeedbackContext = {
  platform: string;
  client: string;
  app_version?: string;
  os_version?: string;
  device?: string;
  page?: string;
  locale?: string;
  screen?: string;
  user_agent?: string;
};
export type FeedbackItem = {
  id: string;
  reporter: string;
  reporter_name: string;
  category: FeedbackCategory;
  description: string;
  attachments: FeedbackAttachment[];
  context: Record<string, string>;
  status: FeedbackStatus;
  reply: string;
  handled_by: string;
  created_at: string;
  updated_at: string;
};
export const FEEDBACK_CATEGORIES: FeedbackCategory[] = ['bug', 'suggestion', 'other'];
export const FEEDBACK_STATUSES: FeedbackStatus[] = ['open', 'in_progress', 'resolved', 'closed'];
export const FEEDBACK_MAX_IMAGES = 6;
export const FEEDBACK_DESC_MAX = 4000;
export const FEEDBACK_REPLY_MAX = 2000;
export const FEEDBACK_CLIENT = 'jclaw-web';
export const FEEDBACK_UPLOAD_SCOPE = 'feedback';
export function categoryLabelKey(c: string): string {
  return `feedback.cat.${normalizeCategory(c)}`;
}
export function statusLabelKey(s: string): string {
  return `feedback.status.${normalizeStatus(s)}`;
}
export function statusTone(s: string): 'orange' | 'blue' | 'green' | 'muted' {
  switch (normalizeStatus(s)) {
    case 'open':
      return 'orange';
    case 'in_progress':
      return 'blue';
    case 'resolved':
      return 'green';
    default:
      return 'muted';
  }
}
export function normalizeCategory(c: unknown): FeedbackCategory {
  return c === 'bug' || c === 'suggestion' || c === 'other' ? c : 'other';
}
export function normalizeStatus(s: unknown): FeedbackStatus {
  return s === 'open' || s === 'in_progress' || s === 'resolved' || s === 'closed' ? s : 'open';
}
export function firstLine(text: string, max = 60): string {
  const line =
    String(text || '')
      .split(/\r?\n/)
      .map((s) => s.trim())
      .find(Boolean) || '';
  return line.length > max ? `${line.slice(0, max - 1)}…` : line;
}
export type SubmitCheck =
  | {
      ok: true;
    }
  | {
      ok: false;
      reason: 'empty' | 'tooLong' | 'uploading';
    };
export function checkSubmit(
  description: string,
  attachmentCount: number,
  uploading: number,
): SubmitCheck {
  if (uploading > 0) return {ok: false, reason: 'uploading'};
  const d = String(description || '').trim();
  if (!d && attachmentCount === 0) return {ok: false, reason: 'empty'};
  if (d.length > FEEDBACK_DESC_MAX) return {ok: false, reason: 'tooLong'};
  return {ok: true};
}
export function buildFeedbackPayload(input: {
  category: FeedbackCategory;
  description: string;
  attachments: FeedbackAttachment[];
  context: FeedbackContext;
}) {
  return {
    category: normalizeCategory(input.category),
    description: String(input.description || '').trim(),
    attachments: input.attachments
      .slice(0, FEEDBACK_MAX_IMAGES)
      .map((a) => ({file_id: a.file_id, name: a.name, mime: a.mime, url: a.url})),
    context: input.context,
  };
}
export function feedbackPlatform(isDesktopShell: boolean): 'web' | 'electron-win' {
  return isDesktopShell ? 'electron-win' : 'web';
}
export function appVersionFromUA(ua: string): string {
  const m = /\bjclaw[\w-]*\/(\d+(?:\.\d+){1,3})/i.exec(String(ua || ''));
  return m ? m[1] : '';
}
export function osFromUA(ua: string): string {
  const s = String(ua || '');
  let m = /Windows NT ([\d.]+)/.exec(s);
  if (m) return `Windows NT ${m[1]}`;
  m = /Android ([\d.]+)/.exec(s);
  if (m) return `Android ${m[1]}`;
  m = /(?:iPhone|iPad|iPod).*? OS ([\d_]+)/.exec(s);
  if (m) return `iOS ${m[1].replace(/_/g, '.')}`;
  m = /Mac OS X ([\d_.]+)/.exec(s);
  if (m) return `macOS ${m[1].replace(/_/g, '.')}`;
  if (/Linux/.test(s)) return 'Linux';
  return '';
}
export function buildFeedbackContext(env: {
  isDesktopShell: boolean;
  userAgent: string;
  page: string;
  locale: string;
  screenWidth?: number;
  screenHeight?: number;
}): FeedbackContext {
  const ctx: FeedbackContext = {
    platform: feedbackPlatform(env.isDesktopShell),
    client: FEEDBACK_CLIENT,
  };
  const ver = appVersionFromUA(env.userAgent);
  if (ver) ctx.app_version = ver;
  const os = osFromUA(env.userAgent);
  if (os) ctx.os_version = os;
  if (env.page) ctx.page = env.page;
  if (env.locale) ctx.locale = env.locale;
  if (env.screenWidth && env.screenHeight)
    ctx.screen = `${Math.round(env.screenWidth)}x${Math.round(env.screenHeight)}`;
  if (env.userAgent) ctx.user_agent = env.userAgent.slice(0, 400);
  return ctx;
}
const str = (v: unknown) => (typeof v === 'string' ? v : v == null ? '' : String(v));
export function parseFeedbackItem(raw: unknown): FeedbackItem | null {
  if (!raw || typeof raw !== 'object') return null;
  const r = raw as Record<string, unknown>;
  const id = str(r.id).trim();
  if (!id) return null;
  const atts = Array.isArray(r.attachments) ? r.attachments : [];
  const ctx =
    r.context && typeof r.context === 'object' ? (r.context as Record<string, unknown>) : {};
  return {
    id,
    reporter: str(r.reporter),
    reporter_name: str(r.reporter_name),
    category: normalizeCategory(r.category),
    description: str(r.description),
    attachments: atts
      .map((a) => (a && typeof a === 'object' ? (a as Record<string, unknown>) : null))
      .filter((a): a is Record<string, unknown> => !!a && !!(a.file_id || a.url))
      .map((a) => ({
        file_id: str(a.file_id),
        name: str(a.name),
        mime: str(a.mime),
        url:
          str(a.url) ||
          (a.file_id ? `/api/resources/files/${encodeURIComponent(str(a.file_id))}` : ''),
      })),
    context: Object.fromEntries(
      Object.entries(ctx)
        .filter(([, v]) => v != null && v !== '')
        .map(([k, v]) => [k, str(v)]),
    ),
    status: normalizeStatus(r.status),
    reply: str(r.reply),
    handled_by: str(r.handled_by),
    created_at: str(r.created_at),
    updated_at: str(r.updated_at),
  };
}
export function parseFeedbackList(raw: unknown): {
  items: FeedbackItem[];
  canHandle: boolean;
} {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
  const list = Array.isArray(r.items) ? r.items : [];
  return {
    items: list.map(parseFeedbackItem).filter((x): x is FeedbackItem => !!x),
    canHandle: r.can_handle === true,
  };
}
export function parseFeedbackDetail(raw: unknown): {
  item: FeedbackItem | null;
  canHandle: boolean;
} {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
  return {item: parseFeedbackItem(r.item), canHandle: r.can_handle === true};
}
export function feedbackListPath(scope: FeedbackScope): string {
  if (scope === 'pending') return '/api/feedback?scope=all&status=pending';
  if (scope === 'all') return '/api/feedback?scope=all';
  return '/api/feedback';
}
export function feedbackPatch(
  item: Pick<FeedbackItem, 'status' | 'reply'>,
  next: {
    status: FeedbackStatus;
    reply: string;
  },
): {
  status?: FeedbackStatus;
  reply?: string;
} | null {
  const body: {
    status?: FeedbackStatus;
    reply?: string;
  } = {};
  if (next.status !== item.status) body.status = next.status;
  const reply = String(next.reply || '').trim();
  if (reply !== String(item.reply || '').trim()) body.reply = reply.slice(0, FEEDBACK_REPLY_MAX);
  return Object.keys(body).length ? body : null;
}
export function feedbackIdFromUrl(url: string): string {
  const s = String(url || '');
  let u: URL;
  try {
    u = new URL(s, 'https://x.invalid');
  } catch {
    return '';
  }
  const q = u.searchParams.get('open_feedback');
  if (q && q.trim()) return q.trim();
  const m = /(?:^|\/)feedback\/([^/?#]+)\/?$/.exec(u.pathname);
  return m ? decodeURIComponent(m[1]) : '';
}
const pad2 = (n: number) => String(n).padStart(2, '0');
export function feedbackTime(iso: string, now: Date = new Date()): string {
  const d = new Date(iso);
  if (!iso || Number.isNaN(d.getTime())) return String(iso || '');
  const hm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  if (
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  )
    return hm;
  if (d.getFullYear() === now.getFullYear()) return `${d.getMonth() + 1}/${d.getDate()} ${hm}`;
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`;
}
