import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  adaptWorkbenchTask,
  planItemWorkbenchTask,
  planItemWorkbenchRefs,
  validateWorkbenchRefs,
  workbenchEvidenceLink,
  workbenchIssueLink,
  feedbackView,
  feedbackTone,
  feedbackLink,
  REPO_PATTERN,
  SHA_PATTERN,
  MAX_ISSUE_REFS,
  MAX_EVIDENCE,
} from './workbenchTask.ts';
const SHA40 = 'a'.repeat(40);
const devTask = {
  id: 'task-1',
  revision: 3,
  project_id: 'proj',
  cycle_id: 'c1',
  title: '服务端快照标题',
  criteria: '标准',
  kind: 'development',
  issue: {repository: 'jclaw-web', number: 12},
  url: 'https://wb.example/t/1',
};
test('① normItem 白名单透传 workbench_task 与 workbench_refs(plan.ts 接线)', async () => {
  const src = await readFile(new URL('./plan.ts', import.meta.url), 'utf8');
  const start = src.indexOf('export function normItem(');
  assert.ok(start >= 0, 'normItem not found');
  const body = src.slice(start, src.indexOf('\n}\n', start));
  assert.match(
    body,
    /\bworkbench_task:\s*planItemWorkbenchTask\(raw\)/,
    'normItem 必须透传 workbench_task',
  );
  assert.match(
    body,
    /\bworkbench_refs:\s*planItemWorkbenchRefs\(raw\)/,
    'normItem 必须透传 workbench_refs',
  );
});
test('① adaptTask(任务的白名单)也透传两字段 —— approved 计划项走 TaskDetailModal 吃的是它', async () => {
  const src = await readFile(new URL('./live.ts', import.meta.url), 'utf8');
  const start = src.indexOf('export function adaptTask(');
  assert.ok(start >= 0, 'adaptTask not found');
  const body = src.slice(start, src.indexOf('\n}\n', start));
  assert.match(
    body,
    /\bworkbench_task:\s*adaptWorkbenchTask\(t\.workbench_task\)/,
    'adaptTask 必须透传 workbench_task,否则 TaskDetailModal 拿不到任务快照',
  );
  assert.match(
    body,
    /\bworkbench_refs:\s*adaptWorkbenchRefs\(t\.workbench_refs\)/,
    'adaptTask 必须透传 workbench_refs,否则 TaskDetailModal 拿不到成果引用',
  );
  assert.match(body, /t = \{\s*\.\.\.md,\s*\.\.\.raw,/, 'adaptTask 依赖先把 metadata 展平进 t');
});
test('① 计划条目取任务:顶层优先、其次 metadata;缺失为 null', () => {
  assert.equal(planItemWorkbenchTask({workbench_task: devTask}).title, '服务端快照标题');
  assert.equal(planItemWorkbenchTask({metadata: {workbench_task: devTask}}).id, 'task-1');
  assert.equal(
    planItemWorkbenchTask({
      workbench_task: devTask,
      metadata: {workbench_task: {...devTask, title: '旧'}},
    }).title,
    '服务端快照标题',
    '顶层优先',
  );
  assert.equal(planItemWorkbenchTask({}), null);
  assert.equal(planItemWorkbenchTask(null), null);
  assert.equal(planItemWorkbenchTask({workbench_task: {title: '没有 id'}}), null);
});
test('任务快照:non_code 的 issue 一律置空(与后端一致),development 保留', () => {
  assert.deepEqual(adaptWorkbenchTask(devTask).issue, {repository: 'jclaw-web', number: 12});
  const nc = adaptWorkbenchTask({
    ...devTask,
    kind: 'non_code',
    issue: {repository: 'x', number: 1},
  });
  assert.equal(nc.kind, 'non_code');
  assert.equal(nc.issue, null, 'non_code 不该带 issue');
});
test('② 引用校验:合规的全过', () => {
  assert.deepEqual(
    validateWorkbenchRefs({
      issue_refs: [{repository: 'jclaw-web', number: 1}],
      evidence: [
        {kind: 'pr', repository: 'jclaw-web', number: 965},
        {kind: 'commit', repository: 'jclaw-web', sha: SHA40},
        {kind: 'test', repository: 'jclaw-web', number: 3},
        {kind: 'deployment', repository: 'gitops', number: 4},
        {kind: 'document', title: '设计文档', url: 'https://docs.example/a'},
      ],
    }),
    [],
  );
});
test('② 反证(任务书点名):39 位 sha / http / 带 / 的仓名 / 第 21 条 issue → 必须红', () => {
  const r = (issue_refs, evidence) => validateWorkbenchRefs({issue_refs, evidence});
  assert.deepEqual(r([], [{kind: 'commit', repository: 'r', sha: 'a'.repeat(39)}]), [
    {at: 'evidence', index: 0, reason: 'sha'},
  ]);
  assert.equal(r([], [{kind: 'commit', repository: 'r', sha: 'a'.repeat(41)}]).length, 1);
  assert.equal(r([], [{kind: 'commit', repository: 'r', sha: 'A'.repeat(40)}]).length, 1);
  assert.deepEqual(r([], [{kind: 'document', title: 't', url: 'http://docs.example/a'}]), [
    {at: 'evidence', index: 0, reason: 'url'},
  ]);
  for (const repo of ['example-org/jclaw-web', 'https://github.com/x/y', 'a b', '']) {
    assert.deepEqual(
      r([{repository: repo, number: 1}], []),
      [{at: 'issue', index: 0, reason: 'repo'}],
      repo,
    );
  }
  const twentyOne = Array.from({length: 21}, (_, i) => ({repository: 'r', number: i + 1}));
  assert.ok(r(twentyOne, []).some((e) => e.at === 'issue_refs' && e.reason === 'too_many'));
  const twenty = twentyOne.slice(0, 20);
  assert.deepEqual(r(twenty, []), [], '恰好 20 条应当通过');
});
test('② 其余边界与后端一致', () => {
  const r = (evidence) => validateWorkbenchRefs({issue_refs: [], evidence});
  for (const number of [0, -1, 1.5, '3', NaN]) {
    assert.equal(r([{kind: 'pr', repository: 'r', number}]).length, 1, `number=${number}`);
  }
  assert.deepEqual(r([{kind: 'issue', repository: 'r', number: 1}]), [
    {at: 'evidence', index: 0, reason: 'kind'},
  ]);
  assert.equal(r([{kind: 'document', title: '', url: 'https://a.example'}])[0].reason, 'title');
  assert.equal(r([{kind: 'document', title: 't', url: 'https://u:p@a.example'}])[0].reason, 'url');
  assert.equal(r([{kind: 'document', title: 't', url: 'not a url'}])[0].reason, 'url');
  assert.deepEqual(r([{kind: 'document', title: '😀'.repeat(200), url: 'https://a.example'}]), []);
  assert.equal(
    r([{kind: 'document', title: '😀'.repeat(201), url: 'https://a.example'}])[0].reason,
    'title',
  );
  const many = Array.from({length: MAX_EVIDENCE + 1}, (_, i) => ({
    kind: 'pr',
    repository: 'r',
    number: i + 1,
  }));
  assert.ok(r(many).some((e) => e.at === 'evidence' && e.reason === 'too_many'));
  assert.equal(REPO_PATTERN.source, '^[A-Za-z0-9_.-]{1,100}$');
  assert.equal(SHA_PATTERN.source, '^[0-9a-f]{40}$');
  assert.equal(MAX_ISSUE_REFS, 20);
});
test('② 逐条标红:返回全部错误,不在第一条就停', () => {
  const errs = validateWorkbenchRefs({
    issue_refs: [
      {repository: 'ok', number: 1},
      {repository: 'bad/repo', number: 1},
    ],
    evidence: [
      {kind: 'commit', repository: 'r', sha: 'short'},
      {kind: 'document', title: 't', url: 'http://x'},
    ],
  });
  assert.equal(errs.length, 3, '三条坏的都要报出来,界面才能逐条标红');
});
test('③ available:false 不渲染成空列表 —— 「读不到」≠「没有」', () => {
  assert.deepEqual(
    feedbackView({
      enabled: true,
      available: false,
      message: '工作台暂不可用',
      items: [],
      tasks: [],
    }),
    {kind: 'unavailable', message: '工作台暂不可用'},
  );
  assert.notEqual(
    feedbackView({enabled: true, available: false, items: [], tasks: []}).kind,
    'empty',
  );
  assert.equal(feedbackView(undefined, {failed: true}).kind, 'unavailable');
  assert.equal(feedbackView({enabled: true, available: true, items: [], tasks: []}).kind, 'empty');
  assert.equal(
    feedbackView({enabled: false, available: true, items: [], tasks: []}).kind,
    'disabled',
  );
  assert.equal(feedbackView(undefined), null);
});
test('反馈:有记录时带出整项结论;色调与链接', () => {
  const item = {
    plan_item_id: 'p1',
    status: 'needs_more',
    latest: {url: 'https://wb.example/r/1'},
    reviews: [],
  };
  const v = feedbackView(
    {
      enabled: true,
      available: true,
      items: [item],
      tasks: [{task_id: 'task-1', decision: 'accepted'}],
    },
    {taskId: 'task-1'},
  );
  assert.equal(v.kind, 'items');
  assert.equal(v.taskVerdict.decision, 'accepted');
  assert.equal(feedbackTone('accepted'), 'green');
  assert.equal(feedbackTone('needs_more'), 'orange');
  assert.equal(feedbackTone('rejected'), 'red');
  assert.equal(feedbackTone('pending_recheck'), 'gray');
  assert.equal(feedbackLink({url: 'https://wb.example/x'}), 'https://wb.example/x');
  for (const url of [
    'http://wb.example/x',
    'javascript:alert(1)',
    'https://u:p@wb.example/x',
    '',
  ]) {
    assert.equal(feedbackLink({url}), undefined, url);
  }
});
test('引用链接:PR/commit/issue 拼 example-org GitHub;test/deployment 不拼(没有统一路径)', () => {
  assert.equal(
    workbenchEvidenceLink({kind: 'pr', repository: 'jclaw-web', number: 9}),
    'https://github.com/example-org/jclaw-web/pull/9',
  );
  assert.equal(
    workbenchEvidenceLink({kind: 'commit', repository: 'r', sha: SHA40}),
    `https://github.com/example-org/r/commit/${SHA40}`,
  );
  assert.equal(workbenchEvidenceLink({kind: 'test', repository: 'r', number: 1}), undefined);
  assert.equal(workbenchEvidenceLink({kind: 'deployment', repository: 'r', number: 1}), undefined);
  assert.equal(
    workbenchEvidenceLink({kind: 'document', title: 't', url: 'https://a.example'}),
    'https://a.example',
  );
  assert.equal(
    workbenchEvidenceLink({kind: 'document', title: 't', url: 'http://a.example'}),
    undefined,
  );
  assert.equal(
    workbenchIssueLink({repository: 'r', number: 3}),
    'https://github.com/example-org/r/issues/3',
  );
});
import {
  workbenchTaskOptionLabel,
  workbenchTaskMissing,
  workbenchTaskLocked,
  planTaskPayload,
} from './workbenchTask.ts';
const kindLabel = (k) => (k === 'development' ? '开发' : '非代码');
test('B1 下拉文案:标题 · 类型 · repo#n;非代码没有 Issue 段', () => {
  assert.equal(
    workbenchTaskOptionLabel(devTask, kindLabel),
    '服务端快照标题 · 开发 · jclaw-web#12',
  );
  assert.equal(
    workbenchTaskOptionLabel({...devTask, kind: 'non_code', issue: null}, kindLabel),
    '服务端快照标题 · 非代码',
  );
});
test('B1 任务消失:目录读到了且找不到才算;读不到工作台时**不能**判消失', () => {
  const feed = {available: true, tasks: [devTask]};
  assert.equal(workbenchTaskMissing(devTask, feed), false);
  assert.equal(workbenchTaskMissing({...devTask, id: 'gone'}, feed), true);
  assert.equal(workbenchTaskMissing(devTask, {available: false, tasks: []}), false);
  assert.equal(workbenchTaskMissing(devTask, undefined), false, '还在加载也不能判消失');
  assert.equal(workbenchTaskMissing(null, feed), false, '没关联就谈不上消失');
});
test('B1 锁定:与目标字段同一条件;任务消失也锁', () => {
  const base = {saved: devTask, source: 'assigned', managerMode: false, missing: false};
  assert.equal(workbenchTaskLocked(base), true, '主管指派的,员工不能换');
  assert.equal(workbenchTaskLocked({...base, managerMode: true}), false, '主管自己可以换');
  assert.equal(workbenchTaskLocked({...base, source: 'self'}), false, '自己排的可以换');
  assert.equal(workbenchTaskLocked({...base, saved: null}), false, '还没关联就不锁');
  assert.equal(
    workbenchTaskLocked({...base, source: 'self', missing: true}),
    true,
    '任务消失:锁定、不清空',
  );
});
test('B1 提交:没改就不带;选了带 {id};解除带 null(连同目标)—— 客户端传的标题不发', () => {
  assert.deepEqual(planTaskPayload(devTask, false), {});
  assert.deepEqual(planTaskPayload(devTask, true), {workbench_task: {id: 'task-1'}});
  assert.deepEqual(planTaskPayload(null, true), {workbench_task: null, workbench_goal: null});
  assert.deepEqual(Object.keys(planTaskPayload(devTask, true).workbench_task), ['id']);
});
import {draftToRefs} from './workbenchTask.ts';
const ev = (o) => ({kind: 'pr', repository: '', number: '', sha: '', title: '', url: '', ...o});
test('B2 草稿转换:空串/乱填不被静默修正,交给校验拦', () => {
  const r1 = draftToRefs([{repository: 'r', number: ''}], []);
  assert.equal(r1.issue_refs.length, 1, '空编号那行不能被吞掉');
  assert.deepEqual(validateWorkbenchRefs(r1), [{at: 'issue', index: 0, reason: 'number'}]);
  assert.equal(
    validateWorkbenchRefs(draftToRefs([], [ev({repository: 'r', number: 'abc'})])).length,
    1,
  );
  assert.equal(
    validateWorkbenchRefs(draftToRefs([], [ev({repository: 'r', number: '3.5'})])).length,
    1,
  );
  assert.deepEqual(
    validateWorkbenchRefs(draftToRefs([{repository: ' jclaw-web ', number: ' 9 '}], [])),
    [],
  );
});
test('B2 草稿转换:按类型只取该类型的字段', () => {
  const sha = 'b'.repeat(40);
  const out = draftToRefs(
    [],
    [
      ev({kind: 'commit', repository: 'r', sha, number: '99', title: 'x'}),
      ev({kind: 'document', title: '文档', url: 'https://a.example', repository: 'r'}),
      ev({kind: 'test', repository: 'r', number: '5'}),
    ],
  ).evidence;
  assert.deepEqual(out[0], {kind: 'commit', repository: 'r', sha}, 'commit 不带 number/title');
  assert.deepEqual(
    out[1],
    {kind: 'document', title: '文档', url: 'https://a.example'},
    'document 不带 repository',
  );
  assert.deepEqual(out[2], {kind: 'test', repository: 'r', number: 5});
});
test('B3 两个详情都挂反馈区 —— approved 计划项走 TaskDetailModal,漏一个就有一半计划看不到评价', async () => {
  const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
  const plan = strip(
    await readFile(new URL('../features/plan/PlanItemDetailModal.tsx', import.meta.url), 'utf8'),
  );
  const task = strip(
    await readFile(new URL('../features/tasks/TaskDetailModal.tsx', import.meta.url), 'utf8'),
  );
  assert.match(plan, /<WorkbenchLoopSection\b/, 'PlanItemDetailModal 必须挂 WorkbenchLoopSection');
  assert.match(task, /<WorkbenchLoopSection\b/, 'TaskDetailModal 必须挂 WorkbenchLoopSection');
  for (const [name, src] of [
    ['PlanItemDetailModal', plan],
    ['TaskDetailModal', task],
  ]) {
    assert.match(
      src,
      /<WorkbenchLoopSection[\s\S]*?task=\{[^}]*workbench_task\}/,
      `${name} 没传 workbench_task`,
    );
    assert.match(
      src,
      /<WorkbenchLoopSection[\s\S]*?refs=\{[^}]*workbench_refs\}/,
      `${name} 没传 workbench_refs`,
    );
  }
});
import {EVIDENCE_KINDS} from './workbenchTask.ts';
test('C 组件里用到的每个 key 四语言都有 —— i18n:check 只核文件间一致,不核「代码用到的在不在」', async () => {
  const comps = [
    'WorkbenchTaskField',
    'WorkbenchRefsField',
    'WorkbenchLoopSection',
    'NewPlanModal',
  ];
  const used = new Set();
  for (const c of comps) {
    const src = await readFile(new URL(`../features/plan/${c}.tsx`, import.meta.url), 'utf8');
    for (const m of src.matchAll(/t\('((?:plan|common|detail)\.[A-Za-z0-9_.]+)'\)/g))
      used.add(m[1]);
  }
  for (const s of ['accepted', 'needs_more', 'rejected', 'pending_recheck'])
    used.add(`plan.wbStatus.${s}`);
  for (const a of ['aligned', 'partial', 'off_target']) used.add(`plan.wbAlign.${a}`);
  for (const k of EVIDENCE_KINDS) used.add(`plan.wbEv.${k}`);
  for (const r of ['too_many', 'repo', 'number', 'sha', 'title', 'url', 'kind'])
    used.add(`plan.wbErr.${r}`);
  assert.ok(used.size > 40, `只收集到 ${used.size} 个 key,收集逻辑可能坏了`);
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      await readFile(new URL(`../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    const missing = [...used].filter((k) => !dict[k]);
    assert.deepEqual(
      missing,
      [],
      `${loc} 缺这些 key —— 界面会显示裸 key:\n  ${missing.join('\n  ')}`,
    );
  }
});
import {matchTaskVerdict, feedbackView as fbView} from './workbenchTask.ts';
test('整项结论对回(#1815,32 §七):派发按 task_id;自建按 root_work_id 对 series_id,root 空看 plan_item_ids;不按标题猜', () => {
  const tasks = [
    {task_id: 'T-1', id: 'a1', decision: 'accepted', note: '', reviewed_at: '', current: true},
    {
      task_id: '',
      id: 'a2',
      decision: 'needs_more',
      note: '补测试',
      reviewed_at: '',
      current: true,
      source: 'employee',
      root_work_id: 'task-20261014-070345',
      plan_item_ids: ['p1', 'p2'],
    },
    {
      task_id: '',
      id: 'a3',
      decision: 'accepted',
      note: '',
      reviewed_at: '',
      current: false,
      source: 'employee',
      root_work_id: '',
      plan_item_ids: ['p9'],
    },
  ];
  assert.equal(matchTaskVerdict(tasks, {taskId: 'T-1'}).id, 'a1');
  assert.equal(matchTaskVerdict(tasks, {taskId: 'T-2'}), null, '有任务就只按任务找,不落到自建结论');
  assert.equal(matchTaskVerdict(tasks, {seriesId: 'task-20261014-070345', itemId: 'p2'}).id, 'a2');
  assert.equal(
    matchTaskVerdict(tasks, {itemId: 'task-20261014-070345'}).id,
    'a2',
    'series_id 缺省 = 自己的 id',
  );
  assert.equal(
    matchTaskVerdict(tasks, {seriesId: 'other', itemId: 'p9'}).id,
    'a3',
    'root 空时按 plan_item_ids',
  );
  assert.equal(
    matchTaskVerdict(tasks, {seriesId: 'other', itemId: 'p1'}),
    null,
    'root 有值就只认 root,不再看 plan_item_ids',
  );
  assert.equal(matchTaskVerdict(null, {itemId: 'p1'}), null);
});
test('当天没有日验收、但整项已有结论 → 显示结论,不是「尚无验收记录」(现场 issuecomment-6163039032)', () => {
  const feed = {
    enabled: true,
    available: true,
    items: [],
    tasks: [
      {
        task_id: '',
        id: 'a2',
        decision: 'needs_more',
        note: '',
        reviewed_at: '',
        current: true,
        source: 'employee',
        root_work_id: 'r1',
        plan_item_ids: ['p1'],
      },
    ],
  };
  const v = fbView(feed, {seriesId: 'r1', itemId: 'p1'});
  assert.equal(v.kind, 'items');
  assert.equal(v.taskVerdict.id, 'a2');
  assert.equal(fbView(feed, {seriesId: 'r2', itemId: 'p5'}).kind, 'empty');
});
test('automatic completion merges exact daily PRs and preserves documents and existing PRs', async () => {
  const {automaticCompletionRefs, adaptCandidatesFeed} = await import('./workbenchTask.ts');
  const raw = {
    enabled: true,
    available: true,
    candidates: [
      {kind: 'pr', repository: 'repo', number: 1, daily_item_ids: ['day1']},
      {kind: 'pr', repository: 'repo', number: 2, daily_item_ids: ['day2']},
      {kind: 'commit', repository: 'repo', sha: 'a'.repeat(40), daily_item_ids: ['day1']},
      {kind: 'pr', repository: 'repo', number: 3},
    ],
    activity_supported: true,
    activity_candidates: [
      {
        kind: 'pr',
        repository: 'repo',
        number: 4,
        candidate_only: true,
        basis: 'recent',
        daily_item_ids: ['day1'],
      },
    ],
  };
  const refs = {
    issue_refs: [{repository: 'repo', number: 9}],
    evidence: [{kind: 'document', url: 'https://example.com/report', title: 'report'}],
  };
  const next = automaticCompletionRefs(refs, adaptCandidatesFeed(raw), 'day1');
  assert.equal(next.evidence.length, 3);
  assert.deepEqual(next.issue_refs, refs.issue_refs);
  assert.equal(next.evidence[1].number, 1);
  assert.equal(next.evidence[2].sha, 'a'.repeat(40));
  assert.equal(automaticCompletionRefs(next, adaptCandidatesFeed(raw), 'day1'), null);
  assert.equal(
    automaticCompletionRefs(refs, adaptCandidatesFeed({...raw, available: false}), 'day1'),
    null,
  );
  assert.equal(
    automaticCompletionRefs(refs, adaptCandidatesFeed({...raw, stale: true}), 'day1'),
    null,
  );
  assert.equal(automaticCompletionRefs(refs, adaptCandidatesFeed(raw), 'other'), null);
});
