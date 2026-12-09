export type WorkbenchIssueRef = {
  repository: string;
  number: number;
};
export type WorkbenchTaskKind = 'development' | 'non_code';
export type WorkbenchTask = {
  id: string;
  revision: number;
  project_id: string;
  cycle_id: string;
  title: string;
  criteria: string;
  kind: WorkbenchTaskKind;
  issue: WorkbenchIssueRef | null;
  scope?: string;
  start_at?: string;
  due_at?: string;
  assignee?: {
    person_id?: string;
    github?: string;
    jclaw_username?: string;
  };
  url: string;
  version?: number;
  fetched_at?: string;
};
export function adaptWorkbenchTask(value: unknown): WorkbenchTask | undefined {
  if (!value || typeof value !== 'object') return undefined;
  const v = value as Record<string, unknown>;
  if (typeof v.id !== 'string' || !v.id) return undefined;
  const text = (k: string) => (typeof v[k] === 'string' ? (v[k] as string) : '');
  const kind: WorkbenchTaskKind = v.kind === 'non_code' ? 'non_code' : 'development';
  const issueRaw = v.issue as Record<string, unknown> | null | undefined;
  const issue =
    kind === 'development' &&
    issueRaw &&
    typeof issueRaw.repository === 'string' &&
    typeof issueRaw.number === 'number' &&
    issueRaw.number > 0
      ? {repository: issueRaw.repository, number: issueRaw.number}
      : null;
  return {
    id: v.id,
    revision: typeof v.revision === 'number' ? v.revision : 0,
    project_id: text('project_id'),
    cycle_id: text('cycle_id'),
    title: text('title'),
    criteria: text('criteria'),
    kind,
    issue,
    assignee:
      v.assignee && typeof v.assignee === 'object'
        ? (v.assignee as WorkbenchTask['assignee'])
        : undefined,
    url: text('url'),
    scope: text('scope') || undefined,
    start_at: text('start_at') || undefined,
    due_at: text('due_at') || undefined,
    version: typeof v.version === 'number' ? v.version : undefined,
    fetched_at: text('fetched_at') || undefined,
  };
}
export type EvidenceKind = 'pr' | 'commit' | 'test' | 'deployment' | 'document';
export const EVIDENCE_KINDS: EvidenceKind[] = ['pr', 'commit', 'test', 'deployment', 'document'];
export type WorkbenchEvidence =
  | {
      kind: 'pr' | 'test' | 'deployment';
      repository: string;
      number: number;
    }
  | {
      kind: 'commit';
      repository: string;
      sha: string;
    }
  | {
      kind: 'document';
      title: string;
      url: string;
    };
export type WorkbenchRefs = {
  issue_refs: WorkbenchIssueRef[];
  evidence: WorkbenchEvidence[];
};
export const REPO_PATTERN = /^[A-Za-z0-9_.-]{1,100}$/;
export const SHA_PATTERN = /^[0-9a-f]{40}$/;
export const MAX_ISSUE_REFS = 20;
export const MAX_EVIDENCE = 30;
export const MAX_DOC_TITLE_RUNES = 200;
export const MAX_DOC_URL = 2048;
const positiveInt = (n: unknown) => typeof n === 'number' && Number.isInteger(n) && n > 0;
function validDocUrl(link: string): boolean {
  if (!link || link.length > MAX_DOC_URL) return false;
  try {
    const u = new URL(link);
    return u.protocol === 'https:' && !!u.host && !u.username && !u.password;
  } catch {
    return false;
  }
}
export type RefsError =
  | {
      at: 'issue_refs';
      reason: 'too_many';
    }
  | {
      at: 'evidence';
      reason: 'too_many';
    }
  | {
      at: 'issue';
      index: number;
      reason: 'repo' | 'number';
    }
  | {
      at: 'evidence';
      index: number;
      reason: 'kind' | 'repo' | 'number' | 'sha' | 'title' | 'url';
    };
export function validateWorkbenchRefs(refs: WorkbenchRefs): RefsError[] {
  const errs: RefsError[] = [];
  if (refs.issue_refs.length > MAX_ISSUE_REFS) errs.push({at: 'issue_refs', reason: 'too_many'});
  if (refs.evidence.length > MAX_EVIDENCE) errs.push({at: 'evidence', reason: 'too_many'});
  refs.issue_refs.forEach((r, index) => {
    if (!REPO_PATTERN.test(r.repository || '')) errs.push({at: 'issue', index, reason: 'repo'});
    else if (!positiveInt(r.number)) errs.push({at: 'issue', index, reason: 'number'});
  });
  refs.evidence.forEach((e, index) => {
    switch (e.kind) {
      case 'pr':
      case 'test':
      case 'deployment':
        if (!REPO_PATTERN.test(e.repository || ''))
          errs.push({at: 'evidence', index, reason: 'repo'});
        else if (!positiveInt(e.number)) errs.push({at: 'evidence', index, reason: 'number'});
        return;
      case 'commit':
        if (!REPO_PATTERN.test(e.repository || ''))
          errs.push({at: 'evidence', index, reason: 'repo'});
        else if (!SHA_PATTERN.test(e.sha || '')) errs.push({at: 'evidence', index, reason: 'sha'});
        return;
      case 'document': {
        const title = (e.title || '').trim();
        if (!title || [...title].length > MAX_DOC_TITLE_RUNES)
          errs.push({at: 'evidence', index, reason: 'title'});
        else if (!validDocUrl((e.url || '').trim()))
          errs.push({at: 'evidence', index, reason: 'url'});
        return;
      }
      default:
        errs.push({at: 'evidence', index, reason: 'kind'});
    }
  });
  return errs;
}
export function adaptWorkbenchRefs(value: unknown): WorkbenchRefs | null {
  if (!value || typeof value !== 'object') return null;
  const v = value as Record<string, unknown>;
  const issues = Array.isArray(v.issue_refs) ? v.issue_refs : [];
  const evidence = Array.isArray(v.evidence) ? v.evidence : [];
  if (!issues.length && !evidence.length) return null;
  return {
    issue_refs: issues.filter((x) => x && typeof x === 'object') as WorkbenchIssueRef[],
    evidence: evidence.filter(
      (x) => x && typeof x === 'object' && EVIDENCE_KINDS.includes((x as WorkbenchEvidence).kind),
    ) as WorkbenchEvidence[],
  };
}
export function planItemWorkbenchTask(raw: any): WorkbenchTask | null {
  return adaptWorkbenchTask(raw?.workbench_task ?? raw?.metadata?.workbench_task) ?? null;
}
export function planItemWorkbenchRefs(raw: any): WorkbenchRefs | null {
  return adaptWorkbenchRefs(raw?.workbench_refs ?? raw?.metadata?.workbench_refs);
}
const GH = 'https://github.com/example-org';
export function workbenchEvidenceLink(e: WorkbenchEvidence): string | undefined {
  switch (e.kind) {
    case 'pr':
      return `${GH}/${e.repository}/pull/${e.number}`;
    case 'commit':
      return `${GH}/${e.repository}/commit/${e.sha}`;
    case 'test':
    case 'deployment':
      return undefined;
    case 'document':
      return validDocUrl(e.url) ? e.url : undefined;
  }
}
export function workbenchIssueLink(r: WorkbenchIssueRef): string {
  return `${GH}/${r.repository}/issues/${r.number}`;
}
export type FeedbackStatus = 'accepted' | 'needs_more' | 'rejected' | 'pending_recheck';
export type Decision = 'accepted' | 'needs_more' | 'rejected';
export type Alignment = 'aligned' | 'partial' | 'off_target' | '';
export type WorkbenchAcceptance = {
  id: string;
  item_id: string;
  item_revision: number;
  decision: Decision;
  alignment: Alignment;
  note: string;
  reviewed_at: string;
  current: boolean;
  url?: string;
};
export type WorkbenchFeedbackItem = {
  plan_item_id: string;
  export_id: string;
  work_date: string;
  exported_revision: number;
  status: FeedbackStatus;
  updated_after_review: boolean;
  latest: WorkbenchAcceptance;
  reviews: WorkbenchAcceptance[];
};
export type WorkbenchTaskAcceptance = {
  task_id: string;
  id: string;
  decision: Decision;
  note: string;
  reviewed_at: string;
  current: boolean;
  source?: 'employee' | string;
  root_work_id?: string;
  project_id?: string;
  cycle_id?: string;
  plan_item_ids?: string[];
};
export function matchTaskVerdict(
  tasks: WorkbenchTaskAcceptance[] | null | undefined,
  key: {
    taskId?: string;
    seriesId?: string;
    itemId?: string;
  },
): WorkbenchTaskAcceptance | null {
  const list = Array.isArray(tasks) ? tasks : [];
  if (key.taskId) return list.find((t) => t.task_id === key.taskId) || null;
  const series = key.seriesId || key.itemId || '';
  return (
    list.find(
      (t) =>
        !t.task_id &&
        (t.root_work_id
          ? t.root_work_id === series
          : Array.isArray(t.plan_item_ids) && !!key.itemId && t.plan_item_ids.includes(key.itemId)),
    ) || null
  );
}
export type WorkbenchFeedbackFeed = {
  enabled: boolean;
  available: boolean;
  message?: string;
  items: WorkbenchFeedbackItem[];
  tasks: WorkbenchTaskAcceptance[];
  version?: number;
  fetched_at?: string;
};
export type FeedbackView =
  | {
      kind: 'disabled';
    }
  | {
      kind: 'unavailable';
      message: string;
    }
  | {
      kind: 'empty';
    }
  | {
      kind: 'items';
      items: WorkbenchFeedbackItem[];
      taskVerdict: WorkbenchTaskAcceptance | null;
    };
export function feedbackView(
  feed: WorkbenchFeedbackFeed | null | undefined,
  opts: {
    failed?: boolean;
    taskId?: string;
    seriesId?: string;
    itemId?: string;
  } = {},
): FeedbackView | null {
  if (opts.failed) return {kind: 'unavailable', message: ''};
  if (!feed) return null;
  if (!feed.enabled) return {kind: 'disabled'};
  if (!feed.available) return {kind: 'unavailable', message: feed.message || ''};
  const items = Array.isArray(feed.items) ? feed.items : [];
  const taskVerdict = matchTaskVerdict(feed.tasks, opts);
  if (!items.length && !taskVerdict) return {kind: 'empty'};
  return {kind: 'items', items, taskVerdict};
}
export function feedbackTone(s: FeedbackStatus): 'green' | 'orange' | 'red' | 'gray' {
  return s === 'accepted'
    ? 'green'
    : s === 'needs_more'
      ? 'orange'
      : s === 'rejected'
        ? 'red'
        : 'gray';
}
export function feedbackLink(a: WorkbenchAcceptance | undefined): string | undefined {
  return a?.url && validDocUrl(a.url) ? a.url : undefined;
}
export function workbenchTaskOptionLabel(
  task: WorkbenchTask,
  kindLabel: (k: WorkbenchTaskKind) => string,
): string {
  const parts = [task.title || task.id, kindLabel(task.kind)];
  if (task.kind === 'development' && task.issue)
    parts.push(`${task.issue.repository}#${task.issue.number}`);
  return parts.join(' · ');
}
export function workbenchTaskMissing(
  value: WorkbenchTask | null | undefined,
  feed:
    | {
        available?: boolean;
        tasks?: WorkbenchTask[];
      }
    | null
    | undefined,
): boolean {
  if (!value || !feed || feed.available === false) return false;
  return !(feed.tasks || []).some((t) => t.id === value.id);
}
export function workbenchTaskLocked(opts: {
  saved: WorkbenchTask | null | undefined;
  source?: string;
  managerMode: boolean;
  missing: boolean;
  historyLocked?: boolean;
}): boolean {
  if (opts.missing || opts.historyLocked) return true;
  return !!opts.saved && opts.source === 'assigned' && !opts.managerMode;
}
export function planTaskPayload(
  task: WorkbenchTask | null,
  changed: boolean,
): Record<string, unknown> {
  if (!changed) return {};
  return task ? {workbench_task: {id: task.id}} : {workbench_task: null, workbench_goal: null};
}
export type WorkbenchGoalName = {
  project_id: string;
  cycle_id: string;
  project_name?: string;
  title?: string;
};
export function taskHierarchy(
  task: Pick<WorkbenchTask, 'project_id' | 'cycle_id'>,
  goals: WorkbenchGoalName[] | null | undefined,
  saved?: WorkbenchGoalName | null,
): {
  projectName: string;
  goalTitle: string;
  pending: boolean;
} {
  const same = (g?: WorkbenchGoalName | null) =>
    !!g && g.project_id === task.project_id && g.cycle_id === task.cycle_id;
  const hit = (goals || []).find(same) || (same(saved) ? saved! : null);
  const projectName = (hit?.project_name || '').trim();
  const goalTitle = (hit?.title || '').trim();
  return {projectName, goalTitle, pending: !projectName || !goalTitle};
}
export type TaskGroup = {
  key: string;
  projectName: string;
  goalTitle: string;
  pending: boolean;
  tasks: WorkbenchTask[];
};
export function groupWorkbenchTasks(
  tasks: WorkbenchTask[],
  goals: WorkbenchGoalName[] | null | undefined,
): TaskGroup[] {
  const groups = new Map<string, TaskGroup>();
  for (const task of tasks) {
    const key = JSON.stringify([task.project_id, task.cycle_id]);
    let g = groups.get(key);
    if (!g) {
      const h = taskHierarchy(task, goals);
      g = {key, projectName: h.projectName, goalTitle: h.goalTitle, pending: h.pending, tasks: []};
      groups.set(key, g);
    }
    g.tasks.push(task);
  }
  return [...groups.values()].sort((a, b) => Number(a.pending) - Number(b.pending));
}
export type TaskFieldState = 'loading' | 'error' | 'empty' | 'ready';
export function taskFieldState(q: {
  isLoading?: boolean;
  isError?: boolean;
  data?: {
    available?: boolean;
    tasks?: unknown[];
  } | null;
}): TaskFieldState {
  if (q.isError || q.data?.available === false) return 'error';
  if (!q.data) return q.isLoading ? 'loading' : 'error';
  return (q.data.tasks || []).length ? 'ready' : 'empty';
}
export function workbenchDay(v?: string): string {
  const m = /^(\d{4}-\d{2}-\d{2})/.exec((v || '').trim());
  return m ? m[1] : '';
}
export type DraftIssue = {
  repository: string;
  number: string;
};
export type DraftEv = {
  kind: EvidenceKind;
  repository: string;
  number: string;
  sha: string;
  title: string;
  url: string;
};
export function draftToRefs(issues: DraftIssue[], evidence: DraftEv[]): WorkbenchRefs {
  return {
    issue_refs: issues.map((r) => ({repository: r.repository.trim(), number: Number(r.number)})),
    evidence: evidence.map((e): WorkbenchEvidence => {
      if (e.kind === 'commit')
        return {kind: 'commit', repository: e.repository.trim(), sha: e.sha.trim()};
      if (e.kind === 'document')
        return {kind: 'document', title: e.title.trim(), url: e.url.trim()};
      return {kind: e.kind, repository: e.repository.trim(), number: Number(e.number)};
    }),
  };
}
export type ParsedRef =
  | {
      ok: true;
      type: 'evidence';
      value: WorkbenchEvidence;
    }
  | {
      ok: true;
      type: 'issue';
      value: WorkbenchIssueRef;
    }
  | {
      ok: false;
      reason: 'not_url' | 'not_https' | 'other_org' | 'bad_github';
    };
const GITHUB = /^https:\/\/(?:www\.)?github\.com\/([^/?#]+)\/([^/?#]+)((?:\/[^?#]*)?)(?:[?#].*)?$/i;
const ORG = 'example-org';
const NUM = /^[1-9][0-9]{0,14}$/;
const num = (s: string) => (NUM.test(s) ? Number(s) : 0);
function docTitle(url: URL): string {
  const seg = url.pathname.split('/').filter(Boolean).pop() || '';
  let title = seg;
  try {
    title = decodeURIComponent(seg);
  } catch {}
  title = title.trim() || url.hostname;
  return Array.from(title).slice(0, MAX_DOC_TITLE_RUNES).join('');
}
export function parseGithubRef(input: string): ParsedRef {
  const raw = String(input ?? '').trim();
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(raw)) return {ok: false, reason: 'not_url'};
  if (!/^https:\/\//i.test(raw)) return {ok: false, reason: 'not_https'};
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return {ok: false, reason: 'not_url'};
  }
  if (raw.length > MAX_DOC_URL) return {ok: false, reason: 'not_url'};
  const host = url.hostname.toLowerCase();
  if (host !== 'github.com' && host !== 'www.github.com') {
    return {
      ok: true,
      type: 'evidence',
      value: {kind: 'document', title: docTitle(url), url: url.toString()},
    };
  }
  const m = GITHUB.exec(raw);
  if (!m) return {ok: false, reason: 'bad_github'};
  const [, org, repository, rest] = m;
  if (org.toLowerCase() !== ORG) return {ok: false, reason: 'other_org'};
  if (!REPO_PATTERN.test(repository)) return {ok: false, reason: 'bad_github'};
  const parts = rest.split('/').filter(Boolean);
  const [a, b, c, d] = parts;
  if (a === 'pull') {
    if (!num(b)) return {ok: false, reason: 'bad_github'};
    if (c === 'commits' && d !== undefined) {
      const sha = d.toLowerCase();
      return SHA_PATTERN.test(sha)
        ? {ok: true, type: 'evidence', value: {kind: 'commit', repository, sha}}
        : {ok: false, reason: 'bad_github'};
    }
    return {ok: true, type: 'evidence', value: {kind: 'pr', repository, number: num(b)}};
  }
  if (a === 'commit') {
    const sha = (b || '').toLowerCase();
    return SHA_PATTERN.test(sha)
      ? {ok: true, type: 'evidence', value: {kind: 'commit', repository, sha}}
      : {ok: false, reason: 'bad_github'};
  }
  if (a === 'issues') {
    return num(b)
      ? {ok: true, type: 'issue', value: {repository, number: num(b)}}
      : {ok: false, reason: 'bad_github'};
  }
  if (a === 'actions' && b === 'runs') {
    return num(c)
      ? {ok: true, type: 'evidence', value: {kind: 'deployment', repository, number: num(c)}}
      : {ok: false, reason: 'bad_github'};
  }
  if (a === 'deployments' && b !== undefined && num(b)) {
    return {ok: true, type: 'evidence', value: {kind: 'deployment', repository, number: num(b)}};
  }
  return {
    ok: true,
    type: 'evidence',
    value: {kind: 'document', title: docTitle(url), url: url.toString()},
  };
}
export function evidenceKey(e: WorkbenchEvidence): string {
  if (e.kind === 'document') return `document|${e.url}`;
  if (e.kind === 'commit') return `commit|${e.repository.toLowerCase()}|${e.sha.toLowerCase()}`;
  return `${e.kind}|${e.repository.toLowerCase()}|${e.number}`;
}
export function issueKey(r: WorkbenchIssueRef): string {
  return `issue|${r.repository.toLowerCase()}|${r.number}`;
}
const draftEvKey = (e: DraftEv) =>
  e.kind === 'document'
    ? `document|${e.url.trim()}`
    : e.kind === 'commit'
      ? `commit|${e.repository.trim().toLowerCase()}|${e.sha.trim().toLowerCase()}`
      : `${e.kind}|${e.repository.trim().toLowerCase()}|${Number(e.number.trim())}`;
const draftIssueKey = (r: DraftIssue) =>
  `issue|${r.repository.trim().toLowerCase()}|${Number(r.number.trim())}`;
export type PasteResult = {
  issues: DraftIssue[];
  evidence: DraftEv[];
  notice: 'added' | 'dup' | 'task_issue' | 'bad';
};
export function applyPastedLink(
  draft: {
    issues: DraftIssue[];
    evidence: DraftEv[];
  },
  text: string,
  taskIssue?: WorkbenchIssueRef | null,
): PasteResult {
  const parsed = parseGithubRef(text);
  const same = {issues: draft.issues, evidence: draft.evidence};
  if (!parsed.ok) return {...same, notice: 'bad'};
  if (parsed.type === 'issue') {
    const key = issueKey(parsed.value);
    if (taskIssue && issueKey(taskIssue) === key) return {...same, notice: 'task_issue'};
    if (draft.issues.some((r) => draftIssueKey(r) === key)) return {...same, notice: 'dup'};
    return {
      ...same,
      issues: [
        ...draft.issues,
        {repository: parsed.value.repository, number: String(parsed.value.number)},
      ],
      notice: 'added',
    };
  }
  const e = parsed.value;
  if (draft.evidence.some((x) => draftEvKey(x) === evidenceKey(e))) return {...same, notice: 'dup'};
  const row: DraftEv = {
    kind: e.kind,
    repository: e.kind === 'document' ? '' : e.repository,
    number: e.kind === 'pr' || e.kind === 'test' || e.kind === 'deployment' ? String(e.number) : '',
    sha: e.kind === 'commit' ? e.sha : '',
    title: e.kind === 'document' ? e.title : '',
    url: e.kind === 'document' ? e.url : '',
  };
  return {...same, evidence: [...draft.evidence, row], notice: 'added'};
}
export function refsAfterPatch(
  response: unknown,
  sent: WorkbenchRefs | null,
): WorkbenchRefs | null {
  const item = (
    response as {
      item?: Record<string, unknown>;
    } | null
  )?.item;
  if (item && typeof item === 'object' && 'workbench_refs' in item)
    return adaptWorkbenchRefs(item.workbench_refs);
  return sent;
}
export type WorkbenchCandidate = {
  kind: 'pr' | 'commit' | 'deployment';
  repository: string;
  number?: number;
  sha?: string;
  title: string;
  url: string;
  at: string;
  dailyItemIds?: string[];
};
export type WorkbenchCandidatesFeed = {
  enabled: boolean;
  available: boolean;
  message?: string;
  candidates: WorkbenchCandidate[];
  reason?: string;
  retryable?: boolean;
  version?: number;
  fetched_at?: string;
  activity: ActivityCandidate[];
  activitySupported: boolean;
  activityTruncated?: boolean;
  candidateNotice?: string;
  stale?: boolean;
  truncated?: boolean;
  factsAsOf?: string;
};
export type ActivityCandidate = WorkbenchCandidate & {
  author?: string;
  basis: string;
};
function adaptOneCandidate(c: unknown): WorkbenchCandidate | null {
  if (!c || typeof c !== 'object') return null;
  const x = c as Record<string, unknown>;
  const kind = x.kind === 'pr' || x.kind === 'commit' || x.kind === 'deployment' ? x.kind : null;
  const repository = typeof x.repository === 'string' ? x.repository : '';
  if (!kind || !REPO_PATTERN.test(repository)) return null;
  const sha = typeof x.sha === 'string' ? x.sha.toLowerCase() : '';
  const number =
    typeof x.number === 'number' && Number.isInteger(x.number) && x.number > 0 ? x.number : 0;
  if (kind === 'commit' ? !SHA_PATTERN.test(sha) : !number) return null;
  return {
    kind,
    repository,
    ...(kind === 'commit' ? {sha} : {number}),
    title: typeof x.title === 'string' ? x.title : '',
    url: typeof x.url === 'string' ? x.url : '',
    at: typeof x.at === 'string' ? x.at : '',
    dailyItemIds: Array.isArray(x.daily_item_ids)
      ? [
          ...new Set(
            x.daily_item_ids.filter(
              (id): id is string => typeof id === 'string' && MARKER_ID.test(id),
            ),
          ),
        ].slice(0, 200)
      : undefined,
  };
}
export function adaptCandidatesFeed(raw: unknown): WorkbenchCandidatesFeed | null {
  if (!raw || typeof raw !== 'object') return null;
  const v = raw as Record<string, unknown>;
  const candidates = (Array.isArray(v.candidates) ? v.candidates : [])
    .map(adaptOneCandidate)
    .filter((x): x is WorkbenchCandidate => !!x);
  const activity: ActivityCandidate[] = [];
  for (const c of Array.isArray(v.activity_candidates) ? v.activity_candidates : []) {
    const x = (c || {}) as Record<string, unknown>;
    const basis = typeof x.basis === 'string' ? x.basis.trim() : '';
    if (x.candidate_only !== true || !basis) continue;
    const one = adaptOneCandidate(c);
    if (one)
      activity.push({
        ...one,
        basis,
        author: typeof x.author === 'string' && x.author ? x.author : undefined,
      });
  }
  return {
    enabled: v.enabled === true,
    available: v.available !== false,
    candidates,
    message: typeof v.message === 'string' ? v.message : undefined,
    reason: typeof v.reason === 'string' && v.reason ? v.reason : undefined,
    retryable: typeof v.retryable === 'boolean' ? v.retryable : undefined,
    version: typeof v.version === 'number' ? v.version : undefined,
    fetched_at: typeof v.fetched_at === 'string' ? v.fetched_at : undefined,
    activity,
    activitySupported: v.activity_supported === true,
    activityTruncated: v.activity_truncated === true || undefined,
    candidateNotice:
      typeof v.candidate_notice === 'string' && v.candidate_notice.trim()
        ? v.candidate_notice.trim()
        : undefined,
    stale: v.stale === true || undefined,
    truncated: v.truncated === true || undefined,
    factsAsOf: typeof v.facts_as_of === 'string' && v.facts_as_of ? v.facts_as_of : undefined,
  };
}
export type ActivityView =
  | {
      kind: 'hidden';
    }
  | {
      kind: 'not_wired';
    }
  | {
      kind: 'empty';
    }
  | {
      kind: 'items';
      items: {
        c: ActivityCandidate;
        key: string;
        already: boolean;
      }[];
    };
export function activityView(
  feed: WorkbenchCandidatesFeed | null | undefined,
  opts: {
    status?: number;
    failed?: boolean;
    refs?: WorkbenchRefs | null;
  },
): ActivityView {
  if (opts.status === 404 || opts.failed || !feed || !feed.enabled || !feed.available)
    return {kind: 'hidden'};
  if (!feed.activitySupported) return {kind: 'not_wired'};
  const facts = new Set(feed.candidates.map((c) => evidenceKey(candidateEvidence(c))));
  const have = new Set((opts.refs?.evidence || []).map(evidenceKey));
  const items = feed.activity
    .map((c) => ({c, key: evidenceKey(candidateEvidence(c))}))
    .filter((x) => !facts.has(x.key))
    .map((x) => ({...x, already: have.has(x.key)}));
  return items.length ? {kind: 'items', items} : {kind: 'empty'};
}
const MARKER_ID = /^[A-Za-z0-9_.:-]{1,128}$/;
export function devNotesText(input: {
  labels: {
    project: string;
    goal: string;
    task: string;
    criteria: string;
    plan: string;
    detail: string;
    deliverable: string;
    instruction: string;
    instructionTaskOnly: string;
  };
  projectName: string;
  goalTitle: string;
  task: Pick<WorkbenchTask, 'id' | 'title' | 'criteria'>;
  dailyItemId: string | null;
  planTitle: string;
  planDetail?: string;
  deliverable?: string;
}): string | null {
  const {labels: l, task, dailyItemId} = input;
  if (!MARKER_ID.test(task.id) || (dailyItemId !== null && !MARKER_ID.test(dailyItemId)))
    return null;
  const one = (v?: string) => (v || '').replace(/\s+/g, ' ').trim();
  const lines = [
    `${l.project}: ${one(input.projectName) || '-'}`,
    `${l.goal}: ${one(input.goalTitle) || '-'}`,
    `${l.task}: ${one(task.title) || task.id}`,
  ];
  if (one(task.criteria)) lines.push(`${l.criteria}: ${one(task.criteria)}`);
  lines.push(`${l.plan}: ${one(input.planTitle)}`);
  if (one(input.planDetail)) lines.push(`${l.detail}: ${one(input.planDetail)}`);
  if (one(input.deliverable)) lines.push(`${l.deliverable}: ${one(input.deliverable)}`);
  const markers = dailyItemId
    ? [`Workbench-Task: ${task.id}`, `Workbench-Plan: ${dailyItemId}`]
    : [`Workbench-Task: ${task.id}`];
  return [...lines, '', dailyItemId ? l.instruction : l.instructionTaskOnly, '', ...markers].join(
    '\n',
  );
}
export type WorkbenchDailyID = {
  available: boolean;
  daily_item_id?: string;
  work_date?: string;
  reason?: string;
};
export function devNotesMode(
  r: WorkbenchDailyID | null | undefined,
  failed: boolean,
):
  | {
      kind: 'daily';
      id: string;
    }
  | {
      kind: 'task_only';
    }
  | {
      kind: 'error';
    } {
  if (failed || !r) return {kind: 'error'};
  if (r.available && r.daily_item_id && MARKER_ID.test(r.daily_item_id))
    return {kind: 'daily', id: r.daily_item_id};
  if (!r.available && r.reason === 'not_synced') return {kind: 'task_only'};
  return {kind: 'error'};
}
export function candidateEvidence(c: WorkbenchCandidate): WorkbenchEvidence {
  return c.kind === 'commit'
    ? {kind: 'commit', repository: c.repository, sha: c.sha || ''}
    : {kind: c.kind, repository: c.repository, number: c.number || 0};
}
export type CandidateFailure =
  'identity' | 'forbidden' | 'not_found' | 'not_configured' | 'retryable';
const REASON_FAILURE: Record<string, CandidateFailure> = {
  binding_unconfirmed: 'identity',
  forbidden: 'forbidden',
  not_found: 'not_found',
  not_configured: 'not_configured',
  unavailable: 'retryable',
};
export function candidateFailure(reason: string | undefined): CandidateFailure {
  return (reason && REASON_FAILURE[reason]) || 'retryable';
}
export function candidateFailureRetryable(
  f: CandidateFailure,
  backendRetryable?: boolean,
): boolean {
  return typeof backendRetryable === 'boolean' ? backendRetryable : f === 'retryable';
}
export type CandidatesView =
  | {
      kind: 'hidden';
    }
  | {
      kind: 'unavailable';
      message: string;
      failure: CandidateFailure;
      retryable: boolean;
    }
  | {
      kind: 'empty';
    }
  | {
      kind: 'items';
      items: {
        c: WorkbenchCandidate;
        key: string;
        already: boolean;
      }[];
    };
export function candidatesView(
  feed: WorkbenchCandidatesFeed | null | undefined,
  opts: {
    status?: number;
    failed?: boolean;
    refs?: WorkbenchRefs | null;
  },
): CandidatesView {
  if (opts.status === 404) return {kind: 'hidden'};
  if (opts.failed) return {kind: 'unavailable', message: '', failure: 'retryable', retryable: true};
  if (!feed) return {kind: 'hidden'};
  if (!feed.enabled) return {kind: 'hidden'};
  if (!feed.available) {
    const failure = candidateFailure(feed.reason);
    return {
      kind: 'unavailable',
      message: feed.message || '',
      failure,
      retryable: candidateFailureRetryable(failure, feed.retryable),
    };
  }
  if (!feed.candidates.length) return {kind: 'empty'};
  const have = new Set((opts.refs?.evidence || []).map(evidenceKey));
  return {
    kind: 'items',
    items: feed.candidates.map((c) => {
      const key = evidenceKey(candidateEvidence(c));
      return {c, key, already: have.has(key)};
    }),
  };
}
export function mergeCandidates(
  refs: WorkbenchRefs | null | undefined,
  picked: WorkbenchCandidate[],
): WorkbenchRefs {
  const evidence = [...(refs?.evidence || [])];
  const seen = new Set(evidence.map(evidenceKey));
  for (const c of picked) {
    const e = candidateEvidence(c);
    const k = evidenceKey(e);
    if (seen.has(k)) continue;
    seen.add(k);
    evidence.push(e);
  }
  return {issue_refs: [...(refs?.issue_refs || [])], evidence};
}
export function automaticCompletionRefs(
  refs: WorkbenchRefs | null,
  feed: WorkbenchCandidatesFeed | null,
  dailyId?: string,
): WorkbenchRefs | null {
  if (
    !feed?.enabled ||
    !feed.available ||
    feed.stale ||
    feed.truncated ||
    !dailyId ||
    !MARKER_ID.test(dailyId)
  )
    return null;
  const picked = feed.candidates.filter(
    (c) => (c.kind === 'pr' || c.kind === 'commit') && c.dailyItemIds?.includes(dailyId),
  );
  const next = mergeCandidates(refs, picked);
  if (validateWorkbenchRefs(next).length || next.evidence.length === (refs?.evidence.length || 0))
    return null;
  return next;
}
