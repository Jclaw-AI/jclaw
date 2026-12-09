import type {AttachmentListItem} from '../../components/AttachmentList';
import type {AttachmentDraft} from '../../data/attachments';
import type {TaskFile} from '../../data/model';
export type CompletionDraft = {
  note: string;
  deliverableValue: string;
  files: TaskFile[];
  attachmentItems: AttachmentDraft['items'];
  attachmentUploads: AttachmentListItem[];
  attachmentError: string;
  settleMode: 'done' | 'continue';
  actualHours: string;
  continueDate: string;
  continueHours: string;
  allowRestDay: boolean;
  settleError: string;
  plannedHours: string;
};
export type CompletionDraftEntry = {
  phase: 'pending' | 'restore';
  draft: CompletionDraft;
  error?: string;
};
export type CompletionDraftStore = Record<string, CompletionDraftEntry>;
export function captureCompletionDraft(
  store: CompletionDraftStore,
  taskId: string,
  draft: CompletionDraft,
): CompletionDraftStore {
  return {...store, [taskId]: {phase: 'pending', draft}};
}
export function markCompletionDraftForRestore(
  store: CompletionDraftStore,
  taskId: string,
  error: string,
): CompletionDraftStore {
  const entry = store[taskId];
  return entry ? {...store, [taskId]: {...entry, phase: 'restore', error}} : store;
}
export function takeRestorableCompletionDraft(
  store: CompletionDraftStore,
  taskId: string,
): {
  entry?: CompletionDraftEntry;
  store: CompletionDraftStore;
} {
  const entry = store[taskId];
  if (!entry || entry.phase !== 'restore') return {store};
  const next = {...store};
  delete next[taskId];
  return {entry, store: next};
}
export function clearCompletionDraft(
  store: CompletionDraftStore,
  taskId: string,
): CompletionDraftStore {
  if (!store[taskId]) return store;
  const next = {...store};
  delete next[taskId];
  return next;
}
export function completionTaskIsHidden(
  pendingTaskIds: ReadonlySet<string>,
  taskId?: string,
): boolean {
  return !!taskId && pendingTaskIds.has(taskId);
}
