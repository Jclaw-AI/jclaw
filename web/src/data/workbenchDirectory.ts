import type {WorkbenchGoal} from './workbenchGoal';
import type {WorkbenchTask} from './workbenchTask';
export type WorkSelection =
  | {
      kind: 'goal';
      goal: WorkbenchGoal;
    }
  | {
      kind: 'task';
      task: WorkbenchTask;
    }
  | null;
export type DirGoal = {
  key: string;
  goal: WorkbenchGoal;
  tasks: WorkbenchTask[];
};
export type DirProject = {
  project_id: string;
  project_name: string;
  goals: DirGoal[];
};
export type WorkDirectory = {
  projects: DirProject[];
  orphans: WorkbenchTask[];
};
const goalKey = (project_id: string, cycle_id: string) => JSON.stringify([project_id, cycle_id]);
export function buildWorkDirectory(goals: WorkbenchGoal[], tasks: WorkbenchTask[]): WorkDirectory {
  const projects = new Map<string, DirProject>();
  const byKey = new Map<string, DirGoal>();
  for (const goal of goals) {
    const key = goalKey(goal.project_id, goal.cycle_id);
    if (byKey.has(key)) continue;
    let p = projects.get(goal.project_id);
    if (!p) {
      p = {project_id: goal.project_id, project_name: goal.project_name, goals: []};
      projects.set(goal.project_id, p);
    }
    if (!p.project_name && goal.project_name) p.project_name = goal.project_name;
    const g: DirGoal = {key, goal, tasks: []};
    p.goals.push(g);
    byKey.set(key, g);
  }
  const orphans: WorkbenchTask[] = [];
  for (const task of tasks) {
    const g = byKey.get(goalKey(task.project_id, task.cycle_id));
    if (g) g.tasks.push(task);
    else orphans.push(task);
  }
  return {projects: [...projects.values()], orphans};
}
const norm = (s: string | undefined) => (s || '').toLowerCase();
const taskHay = (t: WorkbenchTask) =>
  [t.title, t.id, t.issue ? `${t.issue.repository}#${t.issue.number}` : ''].map(norm).join(' ');
export function filterWorkDirectory(dir: WorkDirectory, query: string): WorkDirectory {
  const q = query.trim().toLowerCase();
  if (!q) return dir;
  const projects: DirProject[] = [];
  for (const p of dir.projects) {
    if (norm(p.project_name).includes(q)) {
      projects.push(p);
      continue;
    }
    const goals: DirGoal[] = [];
    for (const g of p.goals) {
      if (norm(g.goal.title).includes(q)) {
        goals.push(g);
        continue;
      }
      const tasks = g.tasks.filter((t) => taskHay(t).includes(q));
      if (tasks.length) goals.push({...g, tasks});
    }
    if (goals.length) projects.push({...p, goals});
  }
  return {projects, orphans: dir.orphans.filter((t) => taskHay(t).includes(q))};
}
export function directoryIsEmpty(dir: WorkDirectory): boolean {
  return !dir.projects.length && !dir.orphans.length;
}
export type DirectoryState = 'loading' | 'error' | 'no_goals' | 'ready';
type Q<T> = {
  isLoading?: boolean;
  isError?: boolean;
  data?: T | null;
};
export function directoryState(
  goalsQ: Q<{
    available?: boolean;
    goals?: unknown[];
  }>,
  tasksQ: Q<{
    available?: boolean;
    tasks?: unknown[];
  }>,
  dir: WorkDirectory,
): {
  state: DirectoryState;
  tasksFailed: boolean;
} {
  const goalsFailed =
    !!goalsQ.isError || goalsQ.data?.available === false || (!goalsQ.data && !goalsQ.isLoading);
  const tasksFailed =
    !!tasksQ.isError || tasksQ.data?.available === false || (!tasksQ.data && !tasksQ.isLoading);
  if (!directoryIsEmpty(dir)) return {state: 'ready', tasksFailed};
  if ((goalsQ.isLoading && !goalsQ.data) || (tasksQ.isLoading && !tasksQ.data))
    return {state: 'loading', tasksFailed: false};
  if (goalsFailed || tasksFailed) return {state: 'error', tasksFailed};
  return {state: 'no_goals', tasksFailed};
}
export function selectionSummary(
  sel: WorkSelection,
  goals: WorkbenchGoal[],
  savedGoal?: WorkbenchGoal | null,
): {
  projectName: string;
  goalTitle: string;
  taskTitle: string;
  selfBuilt: boolean;
  dueAt: string;
} | null {
  if (!sel) return null;
  if (sel.kind === 'goal') {
    return {
      projectName: sel.goal.project_name,
      goalTitle: sel.goal.title,
      taskTitle: '',
      selfBuilt: true,
      dueAt: sel.goal.due_at,
    };
  }
  const t = sel.task;
  const same = (g?: WorkbenchGoal | null) =>
    !!g && g.project_id === t.project_id && g.cycle_id === t.cycle_id;
  const g = goals.find(same) || (same(savedGoal) ? savedGoal! : null);
  return {
    projectName: g?.project_name || '',
    goalTitle: g?.title || '',
    taskTitle: t.title || t.id,
    selfBuilt: false,
    dueAt: t.due_at || '',
  };
}
export function sameSelection(a: WorkSelection, b: WorkSelection): boolean {
  if (!a || !b) return !a && !b;
  if (a.kind === 'task' && b.kind === 'task') return a.task.id === b.task.id;
  if (a.kind === 'goal' && b.kind === 'goal')
    return a.goal.project_id === b.goal.project_id && a.goal.cycle_id === b.goal.cycle_id;
  return false;
}
export function planWorkPayload(sel: WorkSelection, changed: boolean): Record<string, unknown> {
  if (!changed) return {};
  if (!sel) return {workbench_task: null, workbench_goal: null};
  if (sel.kind === 'task') return {workbench_task: {id: sel.task.id}};
  return {
    workbench_task: null,
    workbench_goal: {project_id: sel.goal.project_id, cycle_id: sel.goal.cycle_id},
  };
}
export function initialSelection(
  item?: {
    workbench_task?: WorkbenchTask | null;
    workbench_goal?: WorkbenchGoal | null;
  } | null,
): WorkSelection {
  if (item?.workbench_task) return {kind: 'task', task: item.workbench_task};
  if (item?.workbench_goal) return {kind: 'goal', goal: item.workbench_goal};
  return null;
}
export function workLinkLocked(opts: {
  saved: WorkSelection;
  source?: string;
  managerMode: boolean;
  historyLocked?: boolean;
}): boolean {
  if (opts.historyLocked) return true;
  return !!opts.saved && opts.source === 'assigned' && !opts.managerMode;
}
export type RecentWork = Exclude<WorkSelection, null> & {
  fromItemId?: string;
};
export function recentWork(
  items:
    | Array<{
        id?: string;
        plan_date?: string;
        workbench_task?: WorkbenchTask | null;
        workbench_goal?: WorkbenchGoal | null;
      }>
    | null
    | undefined,
  dir: WorkDirectory,
  limit = 3,
): RecentWork[] {
  const goals = new Map<string, WorkbenchGoal>();
  const tasks = new Map<string, WorkbenchTask>();
  for (const p of dir.projects)
    for (const g of p.goals) {
      goals.set(g.key, g.goal);
      for (const t of g.tasks) tasks.set(t.id, t);
    }
  for (const t of dir.orphans) tasks.set(t.id, t);
  const out: RecentWork[] = [];
  const sorted = [...(items || [])].sort((a, b) =>
    (b.plan_date || '').localeCompare(a.plan_date || ''),
  );
  for (const it of sorted) {
    let sel: RecentWork | null = null;
    if (it.workbench_task) {
      const t = tasks.get(it.workbench_task.id);
      if (t) sel = {kind: 'task', task: t};
    } else if (it.workbench_goal) {
      const g = goals.get(goalKey(it.workbench_goal.project_id, it.workbench_goal.cycle_id));
      if (g) sel = it.id ? {kind: 'goal', goal: g, fromItemId: it.id} : {kind: 'goal', goal: g};
    }
    if (!sel || out.some((o) => sameSelection(o, sel))) continue;
    out.push(sel);
    if (out.length >= limit) break;
  }
  return out;
}
export function onlyProject(dir: WorkDirectory, projectId: string): WorkDirectory {
  if (!projectId) return dir;
  return {projects: dir.projects.filter((p) => p.project_id === projectId), orphans: []};
}
export function goalSelection(g: {
  project_id: string;
  cycle_id: string;
  project_name?: string;
  goal_title?: string;
  due_at?: string;
}): WorkSelection {
  if (!g.project_id || !g.cycle_id) return null;
  return {
    kind: 'goal',
    goal: {
      project_id: g.project_id,
      cycle_id: g.cycle_id,
      project_name: g.project_name || '',
      title: g.goal_title || '',
      goal: '',
      criteria: '',
      start_at: '',
      due_at: g.due_at || '',
      url: '',
    },
  };
}
export function taskSelection(t: {
  task_id: string;
  task_title?: string;
  project_id?: string;
  cycle_id?: string;
  due_at?: string;
}): WorkSelection {
  if (!t.task_id) return null;
  return {
    kind: 'task',
    task: {
      id: t.task_id,
      revision: 0,
      project_id: t.project_id || '',
      cycle_id: t.cycle_id || '',
      title: t.task_title || '',
      criteria: '',
      kind: 'development',
      issue: null,
      url: '',
      due_at: t.due_at || undefined,
    },
  };
}
export function selectionFromDeepLink(params: {get(name: string): string | null}): WorkSelection {
  const g = (params.get('open_work_goal') || '').trim();
  if (g) {
    const i = g.indexOf(':');
    return i > 0 ? goalSelection({project_id: g.slice(0, i), cycle_id: g.slice(i + 1)}) : null;
  }
  const t = (params.get('open_work_task') || '').trim();
  return t ? taskSelection({task_id: t}) : null;
}
export function resolveSelection(sel: WorkSelection, dir: WorkDirectory): WorkSelection {
  if (!sel) return sel;
  if (sel.kind === 'goal') {
    const key = goalKey(sel.goal.project_id, sel.goal.cycle_id);
    for (const p of dir.projects)
      for (const g of p.goals) if (g.key === key) return {kind: 'goal', goal: g.goal};
    return sel;
  }
  for (const p of dir.projects)
    for (const g of p.goals)
      for (const t of g.tasks) if (t.id === sel.task.id) return {kind: 'task', task: t};
  const o = dir.orphans.find((t) => t.id === sel.task.id);
  return o ? {kind: 'task', task: o} : sel;
}
export function skipsApproval(sel: WorkSelection, managerMode: boolean): boolean {
  return !managerMode && sel?.kind === 'task';
}
type AutoItem = {
  auto_approved?: string;
  source?: string;
  plan_status?: string;
  status?: string;
  workbench_link_locked?: boolean;
  workbench_task?: unknown;
};
export function selfAutoApprovedEditable(it: AutoItem | null | undefined): boolean {
  if (!it) return false;
  return (
    it.auto_approved === 'workbench_task' &&
    it.source !== 'assigned' &&
    it.plan_status === 'approved' &&
    (it.status || 'open') === 'open' &&
    !it.workbench_link_locked &&
    !!it.workbench_task
  );
}
export function unlinkNeedsReapproval(
  it: AutoItem | null | undefined,
  sel: WorkSelection,
): boolean {
  return selfAutoApprovedEditable(it) && sel?.kind !== 'task';
}
export function titleForWork(
  current: string,
  previous: WorkSelection,
  next: WorkSelection,
): string {
  if (next?.kind !== 'task') return current;
  return !current.trim() || (previous?.kind === 'task' && current === previous.task.title)
    ? next.task.title
    : current;
}
