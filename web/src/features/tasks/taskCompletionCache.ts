type CacheObject = Record<string, unknown>;
export type OptimisticCompletion = {
  taskId: string;
  completedAt: string;
  completedBy?: string;
  completionNote?: string;
  completionFiles?: unknown[];
  actualHours?: number;
};
export type CompletionSuccessDisposition = 'close' | 'show-current';
export function completionSuccessDisposition(
  completedTaskId: string,
  selectedTaskId?: string,
): CompletionSuccessDisposition {
  return !selectedTaskId || selectedTaskId === completedTaskId ? 'close' : 'show-current';
}
function completeRecord(record: CacheObject, completion: OptimisticCompletion): CacheObject {
  return {
    ...record,
    status: 'done',
    completed_at: completion.completedAt,
    completed_by: completion.completedBy || record.completed_by,
    completion_note: completion.completionNote || '',
    completion_files: completion.completionFiles || [],
    ...(completion.actualHours != null ? {actual_hours: completion.actualHours} : {}),
    last_update_at: completion.completedAt,
  };
}
function patchList(items: unknown[], completion: OptimisticCompletion) {
  let matchedOpenTask = false;
  let changed = false;
  const next = items.map((item) => {
    if (
      !item ||
      typeof item !== 'object' ||
      String((item as CacheObject).id || '') !== completion.taskId
    ) {
      return item;
    }
    matchedOpenTask ||= String((item as CacheObject).status || '') !== 'done';
    changed = true;
    return completeRecord(item as CacheObject, completion);
  });
  return {value: changed ? next : items, changed, matchedOpenTask};
}
export function patchCompletedTaskCache<T>(current: T, completion: OptimisticCompletion): T {
  if (!current || typeof current !== 'object') return current;
  if (Array.isArray(current)) return patchList(current, completion).value as T;
  const source = current as CacheObject;
  if (String(source.id || '') === completion.taskId) {
    return completeRecord(source, completion) as T;
  }
  let changed = false;
  let matchedOpenTask = false;
  const next: CacheObject = {...source};
  for (const key of ['tasks', 'items'] as const) {
    if (!Array.isArray(source[key])) continue;
    const patched = patchList(source[key] as unknown[], completion);
    if (patched.changed) {
      next[key] = patched.value;
      changed = true;
      matchedOpenTask ||= patched.matchedOpenTask;
    }
  }
  if (Array.isArray(source.pages)) {
    const pages = source.pages.map((page) => patchCompletedTaskCache(page, completion));
    if (pages.some((page, index) => page !== (source.pages as unknown[])[index])) {
      next.pages = pages;
      changed = true;
    }
  }
  if (matchedOpenTask) {
    if (typeof source.open === 'number') next.open = Math.max(0, source.open - 1);
    if (typeof source.done === 'number') next.done = source.done + 1;
  }
  return (changed ? next : current) as T;
}
const COMPLETION_FIELDS = [
  'status',
  'completed_at',
  'completed_by',
  'completion_note',
  'completion_files',
  'actual_hours',
  'last_update_at',
] as const;
function sameValue(left: unknown, right: unknown): boolean {
  if (Object.is(left, right)) return true;
  if (
    (Array.isArray(left) && Array.isArray(right)) ||
    (left && right && typeof left === 'object' && typeof right === 'object')
  ) {
    return JSON.stringify(left) === JSON.stringify(right);
  }
  return false;
}
function rollbackRecord(
  current: CacheObject,
  before: CacheObject,
  optimistic: CacheObject,
): CacheObject {
  if (!COMPLETION_FIELDS.every((key) => sameValue(current[key], optimistic[key]))) return current;
  const next = {...current};
  for (const key of COMPLETION_FIELDS) {
    if (Object.prototype.hasOwnProperty.call(before, key)) next[key] = before[key];
    else delete next[key];
  }
  return next;
}
function recordById(value: unknown, taskId: string): CacheObject | undefined {
  if (!Array.isArray(value)) return undefined;
  return value.find(
    (item) => item && typeof item === 'object' && String((item as CacheObject).id || '') === taskId,
  ) as CacheObject | undefined;
}
export function rollbackCompletedTaskCache<T>(
  current: T,
  before: T,
  optimistic: T,
  taskId: string,
): T {
  if (
    !current ||
    !before ||
    !optimistic ||
    typeof current !== 'object' ||
    typeof before !== 'object' ||
    typeof optimistic !== 'object'
  ) {
    return current;
  }
  if (Array.isArray(current)) {
    const beforeTask = recordById(before, taskId);
    const optimisticTask = recordById(optimistic, taskId);
    if (!beforeTask || !optimisticTask) return current;
    let changed = false;
    const next = current.map((item) => {
      if (!item || typeof item !== 'object' || String((item as CacheObject).id || '') !== taskId)
        return item;
      const restored = rollbackRecord(item as CacheObject, beforeTask, optimisticTask);
      changed ||= restored !== item;
      return restored;
    });
    return (changed ? next : current) as T;
  }
  const source = current as CacheObject;
  const beforeObject = before as CacheObject;
  const optimisticObject = optimistic as CacheObject;
  if (
    String(source.id || '') === taskId &&
    String(beforeObject.id || '') === taskId &&
    String(optimisticObject.id || '') === taskId
  ) {
    return rollbackRecord(source, beforeObject, optimisticObject) as T;
  }
  let changed = false;
  let rolledBackTask = false;
  const next: CacheObject = {...source};
  for (const key of ['tasks', 'items'] as const) {
    if (
      !Array.isArray(source[key]) ||
      !Array.isArray(beforeObject[key]) ||
      !Array.isArray(optimisticObject[key])
    )
      continue;
    const restored = rollbackCompletedTaskCache(
      source[key],
      beforeObject[key],
      optimisticObject[key],
      taskId,
    );
    if (restored !== source[key]) {
      next[key] = restored;
      changed = true;
      rolledBackTask = true;
    }
  }
  if (
    Array.isArray(source.pages) &&
    Array.isArray(beforeObject.pages) &&
    Array.isArray(optimisticObject.pages)
  ) {
    const beforePages = beforeObject.pages as unknown[];
    const optimisticPages = optimisticObject.pages as unknown[];
    const pages = source.pages.map((page, index) =>
      rollbackCompletedTaskCache(page, beforePages[index], optimisticPages[index], taskId),
    );
    if (pages.some((page, index) => page !== (source.pages as unknown[])[index])) {
      next.pages = pages;
      changed = true;
      rolledBackTask = true;
    }
  }
  for (const key of rolledBackTask ? (['open', 'done'] as const) : []) {
    if (
      sameValue(source[key], optimisticObject[key]) &&
      !sameValue(beforeObject[key], optimisticObject[key])
    ) {
      next[key] = beforeObject[key];
      changed = true;
    }
  }
  return (changed ? next : current) as T;
}
