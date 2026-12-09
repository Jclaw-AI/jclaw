import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  adaptWorkbenchTask,
  groupWorkbenchTasks,
  taskHierarchy,
  taskFieldState,
  planTaskPayload,
  workbenchDay,
} from './workbenchTask.ts';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
const goals = [
  {
    project_id: 'jclaw',
    cycle_id: 'g-bugfix',
    project_name: 'JClaw',
    title: '年底 Bug 修复与运行维护',
  },
  {project_id: 'jclaw', cycle_id: 'g-ai', project_name: 'JClaw', title: 'AI 助手'},
];
const task = (id, cycle, extra = {}) =>
  adaptWorkbenchTask({
    id,
    project_id: 'jclaw',
    cycle_id: cycle,
    title: id,
    kind: 'development',
    issue: null,
    ...extra,
  });
test('适配:无 Issue 的开发任务合法;任务自己的 scope / start_at / due_at 保留', () => {
  const x = adaptWorkbenchTask({
    id: 'wt-login',
    project_id: 'jclaw',
    cycle_id: 'g-bugfix',
    title: '修复人员登录报错',
    kind: 'development',
    issue: null,
    scope: 'stage',
    start_at: '2026-10-13',
    due_at: '2026-10-16',
  });
  assert.deepEqual(
    [x.kind, x.issue, x.scope, x.start_at, x.due_at],
    ['development', null, 'stage', '2026-10-13', '2026-10-16'],
  );
  assert.equal(workbenchDay('2026-10-16T18:00:00+09:00'), '2026-10-16');
  assert.equal(workbenchDay(undefined), '');
});
test('名字按 (project_id, cycle_id) 精确匹配:不按标题猜、不取第一个目标;对不上 = 信息待更新', () => {
  assert.deepEqual(taskHierarchy({project_id: 'jclaw', cycle_id: 'g-ai'}, goals), {
    projectName: 'JClaw',
    goalTitle: 'AI 助手',
    pending: false,
  });
  assert.deepEqual(taskHierarchy({project_id: 'jclaw', cycle_id: 'g-404'}, goals), {
    projectName: '',
    goalTitle: '',
    pending: true,
  });
  assert.equal(taskHierarchy({project_id: 'other', cycle_id: 'g-ai'}, goals).pending, true);
  const saved = {
    project_id: 'jclaw',
    cycle_id: 'g-404',
    project_name: 'JClaw',
    title: '已归档目标',
  };
  assert.deepEqual(taskHierarchy({project_id: 'jclaw', cycle_id: 'g-404'}, null, saved), {
    projectName: 'JClaw',
    goalTitle: '已归档目标',
    pending: false,
  });
  assert.equal(taskHierarchy({project_id: 'jclaw', cycle_id: 'g-ai'}, null, saved).pending, true);
});
test('下拉按「项目 → 目标」分组;对不上名字的组排在后面', () => {
  const groups = groupWorkbenchTasks(
    [task('a1', 'g-ai'), task('b1', 'g-bugfix'), task('x1', 'g-404'), task('b2', 'g-bugfix')],
    goals,
  );
  assert.deepEqual(
    groups.map((g) => [g.goalTitle, g.pending, g.tasks.map((t) => t.id)]),
    [
      ['AI 助手', false, ['a1']],
      ['年底 Bug 修复与运行维护', false, ['b1', 'b2']],
      ['', true, ['x1']],
    ],
  );
});
test('四种状态长得不同:读取中 / 失败(不是「没有任务」)/ 确实没派发 / 正常', () => {
  assert.equal(taskFieldState({isLoading: true}), 'loading');
  assert.equal(taskFieldState({isError: true}), 'error');
  assert.equal(taskFieldState({data: {enabled: true, available: false, tasks: []}}), 'error');
  assert.equal(taskFieldState({data: {enabled: true, available: true, tasks: []}}), 'empty');
  assert.equal(taskFieldState({data: {enabled: true, available: true, tasks: [{}]}}), 'ready');
});
test('保存载荷:没改关联不发(老记录的目标不被清);选任务只发 id;解除连同目标一起清', () => {
  const x = task('wt-login', 'g-bugfix');
  assert.deepEqual(planTaskPayload(x, false), {});
  assert.deepEqual(planTaskPayload(null, false), {});
  assert.deepEqual(planTaskPayload(x, true), {workbench_task: {id: 'wt-login'}});
  assert.deepEqual(planTaskPayload(null, true), {workbench_task: null, workbench_goal: null});
});
test('常驻入口(#971 issuecomment-6147232579):计划页「你所属项目的任务及目标」点目标 / 任务 → 同一个新建计划表单,归属预选', async () => {
  const view = await read('features/plan/MyPlanView.tsx');
  assert.match(
    view,
    /!demo && onPlanWork \? <WorkDirectoryPanel onPlan=\{onPlanWork\} \/>/,
    '计划页常驻目录(演示模式不挂)',
  );
  const shell = await read('shell/DesktopShell.tsx');
  assert.equal((shell.match(/onPlanWork=\{onPlanWork\}/g) || []).length, 1, '「我的计划」接上');
  assert.match(shell, /presetWork=\{planPresetWork\}/, '预选传给同一个 NewPlanModal,不另做表单');
  assert.match(
    shell,
    /onClose=\{\(\) => \{[^}]*setPlanPresetWork\(null\)/,
    '关闭即清预选,下次新建不串',
  );
  const modal = await read('features/plan/NewPlanModal.tsx');
  assert.match(
    modal,
    /const preset = !editItem && presetWork \? presetWork : null;\s*setWork\(preset \|\| initialSelection\(editItem\)\);\s*setTaskChanged\(!!preset\);/,
    '预选算「改过」才会随保存提交;编辑时忽略预选',
  );
  const picker = await read('features/plan/WorkbenchWorkPicker.tsx');
  const panel = picker.slice(picker.indexOf('export function WorkDirectoryPanel'));
  assert.match(panel, /showNone=\{false\}/, '常驻目录不放「不关联」(那是表单里的选项)');
  assert.ok(panel.indexOf('useState(') < panel.indexOf('return null;'), 'hooks 在提前 return 之前');
});
test('只显示与本人相关(#971 issuecomment-6157291143):目标下没有本人任务时说「暂无派给你的任务」,不说整个目标没任务', async () => {
  const {readFile} = await import('node:fs/promises');
  for (const [loc, must] of [
    ['zh-CN', '派给你'],
    ['zh-TW', '派給你'],
    ['ja-JP', 'あなた'],
    ['en-US', 'to you'],
  ]) {
    const d = JSON.parse(
      await readFile(new URL(`../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    assert.ok(d['plan.wwGoalNoTasks'].includes(must), `${loc}: ${d['plan.wwGoalNoTasks']}`);
  }
  const picker = await read('features/plan/WorkbenchWorkPicker.tsx');
  assert.match(picker, /recentWork\(recentFrom, d\.dir\)/);
  assert.doesNotMatch(picker, /getTasks\(|listTasks\(|\/api\/tasks/, '不从别处拉任务补进目录');
});
