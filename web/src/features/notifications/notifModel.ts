const OVERRIDE_ERROR_MARKERS = ['以管理员身份代批', '确认标记']; // i18n-ignore
export function approvalErrorText(err: unknown): string {
  if (!err) return '';
  if (typeof err === 'string') return err;
  const payload = (
    err as {
      payload?: unknown;
    }
  ).payload;
  const raw =
    payload && typeof payload === 'object'
      ? (
          payload as {
            error?: unknown;
          }
        ).error
      : '';
  return String(
    raw ||
      (
        err as {
          error?: unknown;
        }
      ).error ||
      (
        err as {
          message?: unknown;
        }
      ).message ||
      '',
  );
}
export function isApprovalOverrideError(err: unknown): boolean {
  const text = approvalErrorText(err);
  return OVERRIDE_ERROR_MARKERS.every((m) => text.includes(m));
}
export function overrideApproversFromText(text: string): string[] {
  const m = /审批人是\s*(.+?)\s*，你不是/.exec(text || '');
  if (!m) return [];
  return m[1]
    .split('、')
    .map((x) => x.trim())
    .filter((x) => x && x !== '本级审批人'); // i18n-ignore
}
export class ApprovalOverrideCancelled extends Error {
  constructor() {
    super('approval override cancelled');
    this.name = 'ApprovalOverrideCancelled';
  }
}
export function isApprovalOverrideCancelled(err: unknown): boolean {
  return (
    err instanceof ApprovalOverrideCancelled ||
    (
      err as {
        name?: string;
      }
    )?.name === 'ApprovalOverrideCancelled'
  );
}
export async function sendWithOverrideConfirm<R>(
  send: (confirmOverride: boolean) => Promise<R>,
  opts: {
    known?: boolean;
    confirm: (serverText: string) => Promise<boolean>;
    skip?: boolean;
  },
): Promise<R> {
  if (opts.skip) return send(false);
  if (opts.known) {
    if (!(await opts.confirm(''))) throw new ApprovalOverrideCancelled();
    return send(true);
  }
  let first: R;
  try {
    first = await send(false);
  } catch (e) {
    if (!isApprovalOverrideError(e)) throw e;
    if (!(await opts.confirm(approvalErrorText(e)))) throw new ApprovalOverrideCancelled();
    return send(true);
  }
  if (
    isApprovalOverrideError(
      (
        first as
          | {
              error?: unknown;
            }
          | undefined
      )?.error,
    )
  ) {
    if (
      !(await opts.confirm(
        approvalErrorText(
          (
            first as {
              error?: unknown;
            }
          ).error,
        ),
      ))
    )
      throw new ApprovalOverrideCancelled();
    return send(true);
  }
  return first;
}
export function actionDoneLabelKey(actionId: string): string {
  switch (actionId) {
    case 'review':
      return 'notif.reviewed';
    case 'approve':
      return 'notif.approved';
    case 'return':
      return 'notif.returned';
    case 'reject':
      return 'notif.rejected';
    default:
      return 'notif.handled';
  }
}
export function decidedStatusKey(status: unknown): string {
  switch (String(status || '').toLowerCase()) {
    case 'approved':
      return 'notif.statusApproved';
    case 'rejected':
      return 'notif.statusRejected';
    case 'withdrawn':
      return 'notif.statusWithdrawn';
    default:
      return 'notif.statusReturned';
  }
}
export function resolveNotifTitle(
  item: {
    title?: string;
    title_key?: string;
    kind?: string;
  },
  localize: (key: string) => string,
): string {
  const title = String(item.title || '');
  if (title && !title.startsWith('notif.')) return title;
  for (const key of [item.title_key, title, item.kind ? `notif.kind.${item.kind}.title` : '']) {
    if (!key) continue;
    const text = localize(key);
    if (text) return text;
  }
  return '';
}
export function categoryUnreadOf(
  data:
    | {
        unread_count?: unknown;
        category_unread_count?: unknown;
      }
    | undefined,
): number {
  if (!data) return 0;
  const cat = data.category_unread_count;
  if (cat !== undefined && cat !== null && cat !== '') return Number(cat) || 0;
  return Number(data.unread_count || 0);
}
export function showLoadMore(view: string, nextCursor: string): boolean {
  return view !== 'todo' && !!nextCursor;
}
export function parsePlanWeekTarget(
  target?: {
    type?: string;
    id?: string;
  } | null,
): {
  username: string;
  monday: string;
} | null {
  if (!target || target.type !== 'plan_week' || !target.id) return null;
  const idx = target.id.indexOf('|');
  if (idx <= 0) return null;
  const username = target.id.slice(0, idx).trim();
  const monday = mondayOfWeekOf(target.id.slice(idx + 1).trim());
  if (!username) return null;
  return {username, monday};
}
export type NotifOpen =
  | {
      kind: 'plan_week';
      username: string;
      monday: string;
    }
  | {
      kind: 'announcement';
      id: string;
    }
  | {
      kind: 'dm';
      username: string;
    }
  | {
      kind: 'task';
      id: string;
    }
  | {
      kind: 'my_plan';
      monday: string;
    }
  | {
      kind: 'work_goal';
      project_id: string;
      cycle_id: string;
      project_name: string;
      goal_title: string;
      due_at: string;
    }
  | {
      kind: 'work_task';
      task_id: string;
      task_title: string;
      project_id: string;
      cycle_id: string;
      due_at: string;
    }
  | {
      kind: 'tasks';
    }
  | {
      kind: 'feedback';
      id: string;
    }
  | {
      kind: 'workdesk';
    };
type OpenableItem = {
  kind?: string;
  category?: string;
  ref_type?: string;
  ref_id?: string;
  payload?: Record<string, unknown>;
  target?: {
    type?: string;
    id?: string;
    task_id?: string;
  } | null;
};
const SYSTEM_CALLER = 'jclaw';
function missedCaller(item: OpenableItem): string {
  const tgt = item.target;
  if (tgt?.type === 'call') {
    const u = String(tgt.id || '').trim();
    return u && u.toLowerCase() !== SYSTEM_CALLER ? u : '';
  }
  if (item.kind !== 'call_missed') return '';
  const p = item.payload || {};
  const caller = String(p.caller || '').trim();
  const room = String(p.room || '');
  if (!caller || caller.toLowerCase() === SYSTEM_CALLER || room.startsWith('jclaw-vr-')) return '';
  return caller;
}
export function notifOpenTarget(item: OpenableItem): NotifOpen | null {
  const p = item.payload || {};
  let tgt = item.target || null;
  const fbId = String(
    (tgt?.type === 'feedback' ? tgt.id : '') ||
      (item.ref_type === 'feedback' ? item.ref_id : '') ||
      '',
  ).trim();
  if (fbId) return {kind: 'feedback', id: fbId};
  if (item.kind === 'approval_effect_stuck' || item.category === 'ops') return null;
  if (tgt && (!tgt.type || tgt.type === 'none' || tgt.type === 'digest')) tgt = null;
  if (tgt?.type === 'approval') tgt = null;
  const pw = parsePlanWeekTarget(tgt);
  if (pw) return {kind: 'plan_week', ...pw};
  const annId = String(
    (tgt?.type === 'announcement' ? tgt.id : '') ||
      (item.ref_type === 'announcement' ? item.ref_id : '') ||
      '',
  );
  if (annId) return {kind: 'announcement', id: annId};
  const caller = missedCaller(item);
  if (caller) return {kind: 'dm', username: caller};
  if (tgt?.type === 'call') return null;
  const wb = workbenchOpen(item, tgt, p);
  if (wb) return wb;
  const tid = String(
    tgt?.task_id ||
      (tgt?.type === 'task' || tgt?.type === 'plan' ? tgt.id || '' : '') ||
      p.task_id ||
      '',
  );
  if (tid) return {kind: 'task', id: tid};
  if (tgt) return {kind: 'workdesk'};
  if (item.kind === 'plan_eod')
    return {kind: 'my_plan', monday: mondayOfWeekOf(String(p.date || ''))};
  if (item.kind === 'daily_plan' || item.kind === 'daily_summary') return {kind: 'tasks'};
  return null;
}
const str = (v: unknown) => (typeof v === 'string' ? v.trim() : '');
function workbenchOpen(
  item: OpenableItem,
  tgt: OpenableItem['target'],
  p: Record<string, unknown>,
): NotifOpen | null {
  const type = tgt?.type || item.ref_type || '';
  const id = str(tgt?.id) || str(item.ref_id);
  if (type === 'workbench_goal') {
    let project_id = str(p.project_id),
      cycle_id = str(p.cycle_id);
    if ((!project_id || !cycle_id) && id.includes(':')) {
      const i = id.indexOf(':');
      project_id = id.slice(0, i);
      cycle_id = id.slice(i + 1);
    }
    if (!project_id || !cycle_id) return null;
    return {
      kind: 'work_goal',
      project_id,
      cycle_id,
      project_name: str(p.project_name),
      goal_title: str(p.goal_title),
      due_at: str(p.due_at),
    };
  }
  if (type === 'workbench_task') {
    const task_id = id || str(p.task_id);
    if (!task_id) return null;
    return {
      kind: 'work_task',
      task_id,
      task_title: str(p.task_title),
      project_id: str(p.project_id),
      cycle_id: str(p.cycle_id),
      due_at: str(p.due_at),
    };
  }
  return null;
}
export function notifOpenLabelKey(open: NotifOpen): string {
  switch (open.kind) {
    case 'plan_week':
    case 'my_plan':
      return 'notif.open.plan';
    case 'work_goal':
    case 'work_task':
      return 'notif.open.workPlan';
    case 'announcement':
      return 'notif.open.announcement';
    case 'dm':
      return 'notif.open.message';
    case 'task':
    case 'tasks':
      return 'notif.openTask';
    case 'feedback':
      return 'notif.open.feedback';
    default:
      return 'notif.openTarget';
  }
}
const pad2 = (n: number) => String(n).padStart(2, '0');
export function mondayOfWeekOf(weekOf: string): string {
  const iso = /^(\d{4})-W(\d{1,2})$/i.exec(weekOf || '');
  if (iso) {
    const y = Number(iso[1]);
    const w = Number(iso[2]);
    if (w < 1 || w > 53) return '';
    const jan4 = new Date(Date.UTC(y, 0, 4));
    const jan4Dow = (jan4.getUTCDay() + 6) % 7;
    const d = new Date(Date.UTC(y, 0, 4 - jan4Dow + (w - 1) * 7));
    return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}-${pad2(d.getUTCDate())}`;
  }
  const ymd = /^(\d{4})-(\d{2})-(\d{2})$/.exec(weekOf || '');
  if (ymd) {
    const d = new Date(Date.UTC(Number(ymd[1]), Number(ymd[2]) - 1, Number(ymd[3])));
    if (Number.isNaN(d.getTime())) return '';
    d.setUTCDate(d.getUTCDate() - ((d.getUTCDay() + 6) % 7));
    return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}-${pad2(d.getUTCDate())}`;
  }
  return '';
}
export const TODO_SECTION_ORDER = ['approval', 'plan', 'report', 'task'];
export function groupNotifSections<
  T extends {
    category?: string | null;
    created_at?: string | null;
  },
>(
  items: T[],
  view: string,
  dayKeyOf: (iso?: string | null) => string,
): {
  key: string;
  items: T[];
}[] {
  const map = new Map<string, T[]>();
  const order: string[] = [];
  for (const it of items) {
    const category = it.category || '';
    const key =
      view === 'todo'
        ? TODO_SECTION_ORDER.includes(category)
          ? category
          : 'other'
        : dayKeyOf(it.created_at);
    if (!map.has(key)) {
      map.set(key, []);
      order.push(key);
    }
    map.get(key)!.push(it);
  }
  if (view === 'todo')
    order.sort(
      (a, b) =>
        (TODO_SECTION_ORDER.indexOf(a) + 1 || 99) - (TODO_SECTION_ORDER.indexOf(b) + 1 || 99),
    );
  return order.map((key) => ({key, items: map.get(key)!}));
}
