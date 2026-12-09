import assert from 'node:assert/strict';
import test from 'node:test';
import {
  buildWorkDirectory,
  filterWorkDirectory,
  directoryState,
  selectionSummary,
  sameSelection,
} from './workbenchDirectory.ts';
const goal = (project_id, project_name, cycle_id, title, due_at = '') => ({
  project_id,
  project_name,
  cycle_id,
  title,
  goal: '',
  criteria: '',
  start_at: '',
  due_at,
  url: '',
});
const task = (id, project_id, cycle_id, title, extra = {}) => ({
  id,
  revision: 1,
  project_id,
  cycle_id,
  title,
  criteria: '',
  kind: 'development',
  issue: null,
  url: '',
  ...extra,
});
const goals = [
  goal('jclaw', 'JClaw 项目', 'c1', '日常 Bug 修复及运行维护', '2026-12-31'),
  goal('jclaw', 'JClaw 项目', 'c2', 'JClaw 新增需求开发及上线'),
  goal('fin', '财务系统', 'f1', '月结自动化'),
];
const tasks = [
  task('t1', 'jclaw', 'c1', '修复人员登录报错', {
    due_at: '2026-10-20',
    issue: {repository: 'web-app', number: 971},
  }),
  task('t2', 'jclaw', 'c1', '清理过期通知'),
  task('t9', 'gone', 'gx', '目标已不在目录里的任务'),
];
test('项目 → 目标 → 任务;零任务的目标照样列出;对不上目标的任务进 orphans 不丢', () => {
  const d = buildWorkDirectory(goals, tasks);
  assert.deepEqual(
    d.projects.map((p) => p.project_name),
    ['JClaw 项目', '财务系统'],
  );
  const jc = d.projects[0];
  assert.deepEqual(
    jc.goals.map((g) => [g.goal.title, g.tasks.map((t) => t.id)]),
    [
      ['日常 Bug 修复及运行维护', ['t1', 't2']],
      ['JClaw 新增需求开发及上线', []],
    ],
  );
  assert.deepEqual(
    d.orphans.map((t) => t.id),
    ['t9'],
  );
});
test('同一 (project_id, cycle_id) 重复返回只算一个目标;按 ID 精确匹配,不按标题猜', () => {
  const d = buildWorkDirectory(
    [...goals, goal('jclaw', 'JClaw 项目', 'c1', '日常 Bug 修复及运行维护')],
    [task('tx', 'jclaw', 'c3', '日常 Bug 修复及运行维护')],
  );
  assert.equal(d.projects[0].goals.length, 2);
  assert.deepEqual(
    d.orphans.map((t) => t.id),
    ['tx'],
  );
});
test('搜索:命中目标留下全部任务、空目标也能搜到;只命中任务时保留项目 / 目标上下文;命中项目留整个项目', () => {
  const d = buildWorkDirectory(goals, tasks);
  const byGoal = filterWorkDirectory(d, '新增需求');
  assert.deepEqual(
    byGoal.projects.map((p) => [p.project_name, p.goals.map((g) => g.goal.title)]),
    [['JClaw 项目', ['JClaw 新增需求开发及上线']]],
  );
  const byTask = filterWorkDirectory(d, '登录');
  assert.deepEqual(
    byTask.projects.map((p) => [
      p.project_name,
      p.goals.map((g) => [g.goal.title, g.tasks.map((t) => t.id)]),
    ]),
    [['JClaw 项目', [['日常 Bug 修复及运行维护', ['t1']]]]],
  );
  assert.equal(filterWorkDirectory(d, '财务').projects[0].goals.length, 1);
  assert.equal(filterWorkDirectory(d, 'web-app#971').projects[0].goals[0].tasks[0].id, 't1');
  assert.deepEqual(
    filterWorkDirectory(d, '已不在').orphans.map((t) => t.id),
    ['t9'],
  );
  const none = filterWorkDirectory(d, '不存在的词');
  assert.equal(none.projects.length + none.orphans.length, 0);
});
test('四种状态分开:首次读取 / 读取失败 / 确实没有目标 / 有内容(任务失败时目标照常可选)', () => {
  const empty = buildWorkDirectory([], []);
  const ok = {data: {available: true, goals: []}};
  const okT = {data: {available: true, tasks: []}};
  assert.equal(directoryState({isLoading: true}, {isLoading: true}, empty).state, 'loading');
  assert.equal(directoryState({isError: true}, okT, empty).state, 'error');
  assert.equal(directoryState({data: {available: false, goals: []}}, okT, empty).state, 'error');
  assert.equal(directoryState(ok, okT, empty).state, 'no_goals');
  const full = buildWorkDirectory(goals, []);
  const r = directoryState({data: {available: true, goals}}, {isError: true}, full);
  assert.deepEqual(r, {state: 'ready', tasksFailed: true});
  assert.equal(
    directoryState(
      {isLoading: false, data: {available: true, goals}},
      {isLoading: false, data: {available: true, tasks: []}},
      full,
    ).state,
    'ready',
  );
});
test('摘要:选目标 = 自建工作;选任务 = 项目 / 目标按 ID 取名,对不上留空(界面显示「信息待更新」)', () => {
  assert.deepEqual(selectionSummary({kind: 'goal', goal: goals[1]}, goals), {
    projectName: 'JClaw 项目',
    goalTitle: 'JClaw 新增需求开发及上线',
    taskTitle: '',
    selfBuilt: true,
    dueAt: '',
  });
  assert.deepEqual(selectionSummary({kind: 'task', task: tasks[0]}, goals), {
    projectName: 'JClaw 项目',
    goalTitle: '日常 Bug 修复及运行维护',
    taskTitle: '修复人员登录报错',
    selfBuilt: false,
    dueAt: '2026-10-20',
  });
  const s = selectionSummary({kind: 'task', task: tasks[2]}, goals);
  assert.equal(s.projectName + s.goalTitle, '');
  assert.equal(selectionSummary(null, goals), null);
});
test('同一选择判断:任务按 id,目标按 (project_id, cycle_id),任务与目标永不相等', () => {
  assert.ok(
    sameSelection({kind: 'task', task: tasks[0]}, {kind: 'task', task: {...tasks[0], title: 'x'}}),
  );
  assert.ok(
    sameSelection({kind: 'goal', goal: goals[0]}, {kind: 'goal', goal: {...goals[0], title: 'x'}}),
  );
  assert.ok(!sameSelection({kind: 'goal', goal: goals[0]}, {kind: 'task', task: tasks[0]}));
  assert.ok(sameSelection(null, null));
  assert.ok(!sameSelection(null, {kind: 'goal', goal: goals[0]}));
});
import {planWorkPayload, initialSelection, workLinkLocked} from './workbenchDirectory.ts';
test('保存载荷:任务只发 id;目标必须连同 workbench_task:null 一起发;日常事务两个都清;没改不发', () => {
  assert.deepEqual(planWorkPayload({kind: 'task', task: tasks[0]}, true), {
    workbench_task: {id: 't1'},
  });
  assert.deepEqual(planWorkPayload({kind: 'goal', goal: goals[1]}, true), {
    workbench_task: null,
    workbench_goal: {project_id: 'jclaw', cycle_id: 'c2'},
  });
  assert.deepEqual(planWorkPayload(null, true), {workbench_task: null, workbench_goal: null});
  assert.deepEqual(planWorkPayload({kind: 'goal', goal: goals[1]}, false), {});
  assert.ok(
    !JSON.stringify(planWorkPayload({kind: 'goal', goal: goals[0]}, true)).includes('2026-12-31'),
  );
});
test('初始选择:任务优先;只有目标 = 按目标自建;都没有 = 日常事务', () => {
  assert.equal(initialSelection({workbench_task: tasks[0], workbench_goal: goals[0]}).kind, 'task');
  assert.equal(initialSelection({workbench_goal: goals[1]}).kind, 'goal');
  assert.equal(initialSelection({}), null);
  assert.equal(initialSelection(null), null);
});
test('锁定:历史锁对任务和目标都生效;主管派发的关联执行人改不了,主管可以;自己建的随便改', () => {
  const g = {kind: 'goal', goal: goals[0]};
  assert.equal(
    workLinkLocked({saved: g, source: 'self', managerMode: false, historyLocked: true}),
    true,
  );
  assert.equal(workLinkLocked({saved: g, source: 'assigned', managerMode: false}), true);
  assert.equal(workLinkLocked({saved: g, source: 'assigned', managerMode: true}), false);
  assert.equal(workLinkLocked({saved: g, source: 'self', managerMode: false}), false);
  assert.equal(workLinkLocked({saved: null, source: 'assigned', managerMode: false}), false);
});
import {recentWork, onlyProject} from './workbenchDirectory.ts';
test('最近用过:按计划日期新→旧去重;只推荐目录里还在的,用目录里的最新对象;最多 3 个', () => {
  const d = buildWorkDirectory(goals, tasks);
  const items = [
    {
      plan_date: '2026-10-12',
      workbench_task: {...tasks[0], title: '旧快照标题'},
      workbench_goal: goals[0],
    },
    {plan_date: '2026-10-14', workbench_goal: goals[1]},
    {plan_date: '2026-10-13', workbench_task: tasks[0]},
    {plan_date: '2026-10-15', workbench_task: task('t-gone', 'jclaw', 'c1', '已退出目录')},
    {plan_date: '2026-10-15', workbench_goal: goal('x', 'X', 'gone', '已归档目标')},
    {plan_date: '2026-10-11'},
    {plan_date: '2026-10-10', workbench_goal: goals[2]},
    {plan_date: '2026-10-09', workbench_task: tasks[1]},
  ];
  const r = recentWork(items, d);
  assert.deepEqual(
    r.map((s) => (s.kind === 'task' ? s.task.id : s.goal.cycle_id)),
    ['c2', 't1', 'f1'],
  );
  assert.equal(r[1].task.title, '修复人员登录报错', '用目录里的最新标题,不用计划上的旧快照');
  assert.deepEqual(recentWork(null, d), []);
});
test('项目筛选:选一个项目只留它(不显示信息待更新的任务);空 = 全部', () => {
  const d = buildWorkDirectory(goals, tasks);
  assert.deepEqual(
    onlyProject(d, 'fin').projects.map((p) => p.project_id),
    ['fin'],
  );
  assert.equal(onlyProject(d, 'fin').orphans.length, 0);
  assert.equal(onlyProject(d, ''), d);
});
import {
  goalSelection,
  taskSelection,
  selectionFromDeepLink,
  resolveSelection,
} from './workbenchDirectory.ts';
test('最近用过:按目标自建的那种带来源计划 id(续做用);任务的不带', () => {
  const d = buildWorkDirectory(goals, tasks);
  const r = recentWork(
    [
      {id: 'p2', plan_date: '2026-10-14', workbench_goal: goals[1]},
      {id: 'p1', plan_date: '2026-10-13', workbench_task: tasks[0]},
    ],
    d,
  );
  assert.deepEqual(
    r.map((x) => [x.kind, x.fromItemId]),
    [
      ['goal', 'p2'],
      ['task', undefined],
    ],
  );
});
test('深链 / 通知:只给 ID 也能拼出选择;目标按第一个「:」拆;坏值返回 null', () => {
  const q = (o) => ({get: (k) => o[k] ?? null});
  const g = selectionFromDeepLink(q({open_work_goal: 'jclaw:c2'}));
  assert.deepEqual([g.kind, g.goal.project_id, g.goal.cycle_id], ['goal', 'jclaw', 'c2']);
  assert.equal(
    selectionFromDeepLink(q({open_work_goal: 'jclaw:2026:W41'})).goal.cycle_id,
    '2026:W41',
  );
  assert.equal(selectionFromDeepLink(q({open_work_goal: 'nocolon'})), null);
  assert.equal(selectionFromDeepLink(q({open_work_task: 't1'})).task.id, 't1');
  assert.equal(selectionFromDeepLink(q({})), null);
  assert.equal(goalSelection({project_id: '', cycle_id: 'x'}), null);
  assert.equal(taskSelection({task_id: ''}), null);
  assert.deepEqual(
    planWorkPayload(
      goalSelection({project_id: 'jclaw', cycle_id: 'c2', goal_title: '客户端名字'}),
      true,
    ),
    {workbench_task: null, workbench_goal: {project_id: 'jclaw', cycle_id: 'c2'}},
  );
});
test('显示时按目录补全:目录有就换成最新对象,没有就原样', () => {
  const d = buildWorkDirectory(goals, tasks);
  const g = resolveSelection(goalSelection({project_id: 'jclaw', cycle_id: 'c1'}), d);
  assert.equal(g.goal.title, '日常 Bug 修复及运行维护');
  assert.equal(resolveSelection(taskSelection({task_id: 't1'}), d).task.title, '修复人员登录报错');
  assert.equal(
    resolveSelection(taskSelection({task_id: 't9'}), d).task.title,
    '目标已不在目录里的任务',
  );
  const miss = taskSelection({task_id: 'zz'});
  assert.equal(resolveSelection(miss, d), miss);
  assert.equal(resolveSelection(null, d), null);
});
import {
  skipsApproval,
  selfAutoApprovedEditable,
  unlinkNeedsReapproval,
} from './workbenchDirectory.ts';
test('免主管审批(35-契约):只有员工本人选了工作台任务才提示;只选目标 / 不关联 / 主管代排都不提示', () => {
  assert.equal(skipsApproval({kind: 'task', task: tasks[0]}, false), true);
  assert.equal(skipsApproval({kind: 'goal', goal: goals[0]}, false), false);
  assert.equal(skipsApproval(null, false), false);
  assert.equal(skipsApproval({kind: 'task', task: tasks[0]}, true), false);
});
test('免审条目员工本人可编辑 / 删除:打标 + 非主管派 + 已审批 + 未结算 + 未锁 + 仍挂任务,缺一不可', () => {
  const ok = {
    auto_approved: 'workbench_task',
    source: 'self',
    plan_status: 'approved',
    status: 'open',
    workbench_task: {id: 't1'},
  };
  assert.equal(selfAutoApprovedEditable(ok), true);
  for (const bad of [
    {auto_approved: undefined},
    {source: 'assigned'},
    {plan_status: 'plan_pending'},
    {status: 'done'},
    {workbench_link_locked: true},
    {workbench_task: null},
  ]) {
    assert.equal(selfAutoApprovedEditable({...ok, ...bad}), false, JSON.stringify(bad));
  }
  assert.equal(selfAutoApprovedEditable(null), false);
  assert.equal(unlinkNeedsReapproval(ok, {kind: 'goal', goal: goals[0]}), true);
  assert.equal(unlinkNeedsReapproval(ok, null), true);
  assert.equal(unlinkNeedsReapproval(ok, {kind: 'task', task: tasks[1]}), false);
  assert.equal(unlinkNeedsReapproval({...ok, auto_approved: undefined}, null), false);
});
test('task selection fills blank or old default name, preserves user text and goal self-plan', async () => {
  const {titleForWork} = await import('./workbenchDirectory.ts');
  const a = {kind: 'task', task: {title: 'A'}},
    b = {kind: 'task', task: {title: 'B'}};
  assert.equal(titleForWork('', null, a), 'A');
  assert.equal(titleForWork('A', a, b), 'B');
  assert.equal(titleForWork('custom', a, b), 'custom');
  assert.equal(titleForWork('', null, {kind: 'goal', goal: {title: 'G'}}), '');
});
