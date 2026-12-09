import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  devNotesText,
  devNotesMode,
  adaptCandidatesFeed,
  activityView,
  workbenchTaskLocked,
} from './workbenchTask.ts';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
const labels = {
  project: '项目',
  goal: '目标',
  task: '任务',
  criteria: '验收要求',
  plan: '今天的计划',
  detail: '说明',
  deliverable: '预计交付物',
  instruction: '请把下面两行原样写进 PR 正文或 commit message,各占一行,不要放进代码块或引用里:',
  instructionTaskOnly: '这条计划还没同步到工作台,下面只有任务标识:',
};
const SHA = 'a'.repeat(40);
test('开发说明:最后两行是 Workbench-Task / Workbench-Plan,各占一行,不在引用或代码块里', () => {
  const text = devNotesText({
    labels,
    projectName: 'JClaw',
    goalTitle: '年底 Bug 修复与运行维护',
    task: {
      id: 'b9e25b8e-7610-4b6f-9b58-ec61961d8af9',
      title: '修复人员登录报错',
      criteria: '登录不再报错',
    },
    dailyItemId: 'task-20261010-124235-365858832.2026-10-14',
    planTitle: '排查登录\n报错原因',
    planDetail: '先复现',
    deliverable: '原因结论',
  });
  const lines = text.split('\n');
  assert.deepEqual(lines.slice(-2), [
    'Workbench-Task: b9e25b8e-7610-4b6f-9b58-ec61961d8af9',
    'Workbench-Plan: task-20261010-124235-365858832.2026-10-14',
  ]);
  assert.ok(!/```|^>/m.test(text), '不许出现代码围栏或引用符号');
  assert.ok(
    lines.includes('项目: JClaw') &&
      lines.includes('目标: 年底 Bug 修复与运行维护') &&
      lines.includes('任务: 修复人员登录报错'),
  );
  assert.ok(
    lines.includes('今天的计划: 排查登录 报错原因'),
    '计划里的换行压成空格,不能把标识挤到别的行',
  );
  assert.equal(
    lines.filter((l) => l.startsWith('Workbench-')).length,
    2,
    '只有一对标识,不留示例标记',
  );
});
test('开发说明:任务或日 ID 不合规(空 / 含空格换行)→ 不生成(否则工作台拒收)', () => {
  const base = {
    labels,
    projectName: 'P',
    goalTitle: 'G',
    task: {id: 'wt-1', title: 't', criteria: ''},
    planTitle: 'x',
  };
  assert.equal(devNotesText({...base, dailyItemId: ''}), null);
  assert.equal(devNotesText({...base, dailyItemId: 'a b'}), null);
  assert.equal(
    devNotesText({
      ...base,
      task: {...base.task, id: 'x\nWorkbench-Task: evil'},
      dailyItemId: 'p1.2026-10-14',
    }),
    null,
  );
  assert.ok(devNotesText({...base, dailyItemId: 'p1.2026-10-14'}));
});
test('开发说明:还没同步 → 只带任务标识一行,并说明不归到某一天(不拿计划 ID 顶替)', () => {
  const text = devNotesText({
    labels,
    projectName: 'P',
    goalTitle: 'G',
    task: {id: 'wt-1', title: 't', criteria: ''},
    dailyItemId: null,
    planTitle: 'x',
  });
  const lines = text.split('\n');
  assert.equal(lines.at(-1), 'Workbench-Task: wt-1');
  assert.ok(!text.includes('Workbench-Plan'), '没有日 ID 时不出 Workbench-Plan 行');
  assert.ok(lines.includes(labels.instructionTaskOnly));
});
test('日 ID 来源:只认后端导出 ID;还没同步 → 只带任务;读不到 / 接口未上线 → 不复制', () => {
  assert.deepEqual(devNotesMode({available: true, daily_item_id: 'task-1.2026-10-14'}, false), {
    kind: 'daily',
    id: 'task-1.2026-10-14',
  });
  assert.deepEqual(
    devNotesMode({available: false, reason: 'not_synced', work_date: '2026-10-16'}, false),
    {kind: 'task_only'},
  );
  assert.deepEqual(devNotesMode({available: false, reason: 'not_linked'}, false), {kind: 'error'});
  assert.deepEqual(devNotesMode(null, true), {kind: 'error'}, '读不到时不能退回复制计划 ID');
  assert.deepEqual(devNotesMode({available: true, daily_item_id: 'bad id'}, false), {
    kind: 'error',
  });
});
const feed = (extra = {}) =>
  adaptCandidatesFeed({
    enabled: true,
    available: true,
    candidates: [
      {
        kind: 'pr',
        repository: 'web-app',
        number: 972,
        title: '任务事实',
        url: 'https://x/972',
        at: '',
      },
    ],
    activity_supported: true,
    activity_candidates: [
      {
        kind: 'pr',
        repository: 'web-app',
        number: 972,
        title: '和事实重复',
        url: 'u',
        at: '',
        candidate_only: true,
        basis: 'bound_account_recent_activity',
      },
      {
        kind: 'pr',
        repository: 'web-app',
        number: 968,
        title: '近期 PR',
        url: 'u',
        at: '2026-10-09T23:00:00+09:00',
        author: 'example-user',
        candidate_only: true,
        basis: 'bound_account_recent_activity',
      },
      {
        kind: 'commit',
        repository: 'web-app',
        sha: SHA,
        title: '近期 commit',
        url: 'u',
        at: '',
        candidate_only: true,
        basis: 'bound_account_recent_activity',
      },
      {
        kind: 'pr',
        repository: 'web-app',
        number: 1,
        title: '没标候选',
        url: 'u',
        at: '',
        candidate_only: false,
        basis: 'b',
      },
      {
        kind: 'pr',
        repository: 'web-app',
        number: 2,
        title: '没有依据',
        url: 'u',
        at: '',
        candidate_only: true,
      },
    ],
    ...extra,
  });
test('近期候选:必须 candidate_only + basis;与明确事实分开;重复的不再列;已在引用的置灰;不预选', () => {
  const f = feed();
  assert.equal(f.activity.length, 3);
  assert.equal(f.activity[1].author, 'example-user');
  const v = activityView(f, {
    refs: {issue_refs: [], evidence: [{kind: 'commit', repository: 'web-app', sha: SHA}]},
  });
  assert.equal(v.kind, 'items');
  assert.deepEqual(
    v.items.map((x) => [x.c.number || x.c.sha.slice(0, 4), x.already]),
    [
      [968, false],
      ['aaaa', true],
    ],
  );
});
test('近期候选四种状态:未接通 ≠ 没有 ≠ 读不到', () => {
  assert.deepEqual(activityView(feed({activity_supported: undefined}), {}), {kind: 'not_wired'});
  assert.deepEqual(activityView(feed({activity_candidates: []}), {}), {kind: 'empty'});
  assert.deepEqual(
    activityView(feed({available: false}), {}),
    {kind: 'hidden'},
    '读不到时上面那栏已说明,不重复',
  );
  assert.deepEqual(activityView(null, {status: 404, failed: true}), {kind: 'hidden'});
  assert.deepEqual(
    activityView(
      feed({
        activity_candidates: [
          {
            kind: 'pr',
            repository: 'web-app',
            number: 972,
            title: '',
            url: 'u',
            at: '',
            candidate_only: true,
            basis: 'b',
          },
        ],
      }),
      {},
    ),
    {kind: 'empty'},
  );
});
test('导出锁定:后端给 workbench_link_locked → 锁(主管也改不了)', () => {
  assert.equal(
    workbenchTaskLocked({saved: null, managerMode: true, missing: false, historyLocked: true}),
    true,
  );
  assert.equal(workbenchTaskLocked({saved: null, managerMode: false, missing: false}), false);
});
