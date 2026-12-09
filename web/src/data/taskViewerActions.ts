export type TaskViewerActions = {
  edit: boolean;
  delete: boolean;
  hard_delete: boolean;
  complete: boolean;
  start: boolean;
  progress: boolean;
  attach: boolean;
  request_cancel: boolean;
  rate: boolean;
  manage: boolean;
};
const KEYS: (keyof TaskViewerActions)[] = [
  'edit',
  'delete',
  'hard_delete',
  'complete',
  'start',
  'progress',
  'attach',
  'request_cancel',
  'rate',
  'manage',
];
export function readViewerActions(raw: unknown): TaskViewerActions | null {
  if (!raw || typeof raw !== 'object') return null;
  const r = raw as Record<string, unknown>;
  if (typeof r.edit !== 'boolean') return null;
  const out = {} as TaskViewerActions;
  for (const k of KEYS) out[k] = r[k] === true;
  return out;
}
export type TaskViewer = {
  me: string;
  isBoss: boolean;
  isAdmin: boolean;
  isManager: boolean;
};
export type TaskButtonPerms = {
  fromServer: boolean;
  isAssignee: boolean;
  isOwner: boolean;
  edit: boolean;
  delete: boolean;
  rate: boolean;
  manage: boolean;
  complete: boolean;
  start: boolean;
  progress: boolean;
  attach: boolean;
  stopRecurring: boolean;
};
export function taskButtonPerms(
  task: {
    assignees?: string[];
    created_by?: string;
    viewer_actions?: unknown;
  },
  viewer: TaskViewer,
): TaskButtonPerms {
  const meL = (viewer.me || '').toLowerCase();
  const isAssignee = !!meL && (task.assignees || []).some((a) => (a || '').toLowerCase() === meL);
  const isOwner = !!meL && (task.created_by || '').toLowerCase() === meL;
  const va = readViewerActions(task.viewer_actions);
  if (va) {
    return {
      fromServer: true,
      isAssignee,
      isOwner,
      edit: va.edit,
      delete: va.delete,
      rate: va.rate,
      manage: va.manage,
      complete: isAssignee && va.complete,
      start: isAssignee && va.start,
      progress: isAssignee && va.progress,
      attach: va.attach,
      stopRecurring: isOwner,
    };
  }
  const isMgr = viewer.isManager || viewer.isAdmin || viewer.isBoss;
  return {
    fromServer: false,
    isAssignee,
    isOwner,
    edit: isOwner || isMgr || isAssignee,
    delete: isMgr || isOwner || isAssignee,
    rate: isOwner || viewer.isAdmin || viewer.isBoss,
    manage: isMgr,
    complete: isAssignee,
    start: isAssignee,
    progress: isAssignee,
    attach: isAssignee || isOwner,
    stopRecurring: isOwner,
  };
}
