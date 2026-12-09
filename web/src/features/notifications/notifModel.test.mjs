import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {
  ApprovalOverrideCancelled,
  groupNotifSections,
  actionDoneLabelKey,
  categoryUnreadOf,
  decidedStatusKey,
  isApprovalOverrideCancelled,
  isApprovalOverrideError,
  mondayOfWeekOf,
  notifOpenLabelKey,
  notifOpenTarget,
  overrideApproversFromText,
  parsePlanWeekTarget,
  resolveNotifTitle,
  sendWithOverrideConfirm,
  showLoadMore,
} from './notifModel.ts';
const OVERRIDE_TEXT =
  '这一步的审批人是 张三、李四、王五、赵六、钱七、孙八、周九、吴十、郑十一，你不是。以管理员身份代批会记入流转记录（显示为「管理员代批」）——确认要代批请再次提交并带上确认标记';
function apiError(text, status = 200) {
  const e = new Error('操作失败，请稍后再试');
  e.status = status;
  e.payload = {error: text};
  return e;
}
test('越级确认错误：认 payload 原文，不被 apiJson 的通用 message 掩盖', () => {
  assert.ok(OVERRIDE_TEXT.length > 80);
  assert.equal(isApprovalOverrideError(apiError(OVERRIDE_TEXT)), true);
  assert.equal(isApprovalOverrideError({error: OVERRIDE_TEXT}), true);
  assert.equal(isApprovalOverrideError(OVERRIDE_TEXT), true);
  assert.equal(isApprovalOverrideError(apiError('这一步的审批人是 张三，你不是')), false);
  assert.equal(isApprovalOverrideError(apiError('already decided', 409)), false);
  assert.equal(isApprovalOverrideError(null), false);
});
test('越级：先发，服务端要求确认 → 确认后带 confirm_override 重发', async () => {
  const sent = [];
  const res = await sendWithOverrideConfirm(
    async (c) => {
      sent.push(c);
      if (!c) throw apiError(OVERRIDE_TEXT);
      return {ok: true};
    },
    {confirm: async (text) => text === OVERRIDE_TEXT},
  );
  assert.deepEqual(sent, [false, true]);
  assert.deepEqual(res, {ok: true});
});
test('越级：errors-as-200 回 {error} 也认', async () => {
  const sent = [];
  const res = await sendWithOverrideConfirm(
    async (c) => {
      sent.push(c);
      return c ? {ok: true} : {error: OVERRIDE_TEXT};
    },
    {confirm: async () => true},
  );
  assert.deepEqual(sent, [false, true]);
  assert.deepEqual(res, {ok: true});
});
test('越级：用户取消 → 抛 Cancelled，不重发', async () => {
  const sent = [];
  await assert.rejects(
    sendWithOverrideConfirm(
      async (c) => {
        sent.push(c);
        throw apiError(OVERRIDE_TEXT);
      },
      {confirm: async () => false},
    ),
    (e) => isApprovalOverrideCancelled(e) && e instanceof ApprovalOverrideCancelled,
  );
  assert.deepEqual(sent, [false]);
});
test('越级：详情接口已告知 override → 先确认，只发一次且带标记；取消则一次都不发', async () => {
  const sent = [];
  await sendWithOverrideConfirm(async (c) => sent.push(c), {
    known: true,
    confirm: async () => true,
  });
  assert.deepEqual(sent, [true]);
  const sent2 = [];
  await assert.rejects(
    sendWithOverrideConfirm(async (c) => sent2.push(c), {known: true, confirm: async () => false}),
    isApprovalOverrideCancelled,
  );
  assert.deepEqual(sent2, []);
});
test('越级：普通错误原样抛出、不弹确认；撤回(skip)不走确认', async () => {
  let asked = false;
  await assert.rejects(
    sendWithOverrideConfirm(
      async () => {
        throw apiError('已处理');
      },
      {confirm: async () => (asked = true)},
    ),
    (e) => e.payload.error === '已处理',
  );
  assert.equal(asked, false);
  const sent = [];
  await sendWithOverrideConfirm(async (c) => sent.push(c), {
    skip: true,
    known: true,
    confirm: async () => (asked = true),
  });
  assert.deepEqual(sent, [false]);
  assert.equal(asked, false);
});
test('处理结果文案：退回 ≠ 驳回 ≠ 批准', () => {
  assert.equal(actionDoneLabelKey('approve'), 'notif.approved');
  assert.equal(actionDoneLabelKey('return'), 'notif.returned');
  assert.equal(actionDoneLabelKey('reject'), 'notif.rejected');
  assert.equal(actionDoneLabelKey('review'), 'notif.reviewed');
  assert.equal(actionDoneLabelKey('weird'), 'notif.handled');
  assert.equal(decidedStatusKey('approved'), 'notif.statusApproved');
  assert.equal(decidedStatusKey('returned'), 'notif.statusReturned');
  assert.equal(decidedStatusKey('rejected'), 'notif.statusRejected');
  assert.equal(decidedStatusKey('withdrawn'), 'notif.statusWithdrawn');
});
test('语言包：zh-CN 批准=已批准；退回不显示成拒绝/驳回；四语言都有新 key', () => {
  const load = (l) =>
    JSON.parse(readFileSync(new URL(`../../i18n/locales/${l}.json`, import.meta.url), 'utf8'));
  const zh = load('zh-CN');
  assert.equal(zh['notif.approved'], '已批准');
  for (const l of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const m = load(l);
    for (const k of [
      'notif.returned',
      'notif.handled',
      'notif.statusReturned',
      'notif.statusWithdrawn',
      'approval.overrideConfirm',
      'approval.overrideConfirmGeneric',
      'approval.overrideConfirmTitle',
      'approval.overrideConfirmOk',
    ]) {
      assert.ok(m[k], `${l} 缺 ${k}`);
    }
    assert.notEqual(m['notif.returned'], m['notif.rejected'], `${l}: 已退回与已驳回不能同文`);
    assert.notEqual(
      m['notif.statusReturned'],
      m['notif.statusRejected'],
      `${l}: 被退回与被驳回不能同文`,
    );
    assert.doesNotMatch(m['notif.returned'], /拒绝|拒絕|驳回|駁回|却下|[Rr]eject/);
    assert.doesNotMatch(m['notif.statusReturned'], /拒绝|拒絕|驳回|駁回|却下|[Rr]eject/);
  }
});
test('标题：服务端 title 优先；本端没有新 key 时退回服务端 title，永不露裸 key', () => {
  const none = () => '';
  const dict = {'notif.kind.approval_requested.title': '待你审批'};
  const loc = (k) => dict[k] || '';
  assert.equal(
    resolveNotifTitle(
      {title: '已处理', title_key: 'notif.kind.approval_requested.done.title'},
      none,
    ),
    '已处理',
  );
  assert.equal(
    resolveNotifTitle(
      {
        title: '',
        title_key: 'notif.kind.approval_requested.done.title',
        kind: 'approval_requested',
      },
      loc,
    ),
    '待你审批',
  );
  assert.equal(
    resolveNotifTitle(
      {title: 'notif.kind.plan_submitted.week.title', kind: 'plan_submitted'},
      none,
    ),
    '',
  );
  assert.equal(resolveNotifTitle({title: 'notif.kind.approval_requested.title'}, loc), '待你审批');
});
test('分类未读：优先 category_unread_count，老后端回落全局', () => {
  assert.equal(categoryUnreadOf({unread_count: 9, category_unread_count: 2}), 2);
  assert.equal(categoryUnreadOf({unread_count: 9, category_unread_count: 0}), 0);
  assert.equal(categoryUnreadOf({unread_count: 9}), 9);
  assert.equal(categoryUnreadOf(undefined), 0);
});
test('待办视图不显示加载更多', () => {
  assert.equal(showLoadMore('todo', 'abc'), false);
  assert.equal(showLoadMore('all', 'abc'), true);
  assert.equal(showLoadMore('all', ''), false);
});
test('plan_week target 解析到用户 + 周一', () => {
  assert.deepEqual(parsePlanWeekTarget({type: 'plan_week', id: 'aki|2026-W42'}), {
    username: 'aki',
    monday: '2026-10-12',
  });
  assert.deepEqual(parsePlanWeekTarget({type: 'plan_week', id: 'aki|2026-10-15'}), {
    username: 'aki',
    monday: '2026-10-12',
  });
  assert.deepEqual(parsePlanWeekTarget({type: 'plan_week', id: 'aki|bad'}), {
    username: 'aki',
    monday: '',
  });
  assert.equal(parsePlanWeekTarget({type: 'task', id: '1'}), null);
  assert.equal(parsePlanWeekTarget({type: 'plan_week', id: '|2026-W42'}), null);
  assert.equal(mondayOfWeekOf('2026-W01'), '2025-12-29');
  assert.equal(mondayOfWeekOf('2020-W53'), '2020-12-28');
  assert.equal(mondayOfWeekOf('2027-W01'), '2027-01-04');
});
test('从越级确认文案取原应审批人', () => {
  assert.deepEqual(overrideApproversFromText(OVERRIDE_TEXT).slice(0, 2), ['张三', '李四']);
  assert.deepEqual(overrideApproversFromText('这一步的审批人是 aki，你不是。以管理员身份代批……'), [
    'aki',
  ]);
  assert.deepEqual(overrideApproversFromText('这一步的审批人是 本级审批人，你不是。'), []);
  assert.deepEqual(overrideApproversFromText('别的错误'), []);
});
const NONE = {type: 'none'};
const open = (item) => notifOpenTarget(item);
const label = (item) => {
  const o = notifOpenTarget(item);
  return o ? notifOpenLabelKey(o) : null;
};
test('notifOpenTarget: target none 的兜底落点', () => {
  assert.deepEqual(
    open({
      kind: 'plan_eod',
      category: 'plan',
      ref_type: 'digest',
      ref_id: 'plan_eod:alice:2026-10-13',
      target: NONE,
      payload: {date: '2026-10-13'},
    }),
    {kind: 'my_plan', monday: '2026-10-12'},
  );
  assert.equal(
    label({kind: 'plan_eod', category: 'plan', target: NONE, payload: {date: '2026-10-13'}}),
    'notif.open.plan',
  );
  for (const kind of ['daily_plan', 'daily_summary']) {
    const it = {
      kind,
      category: 'digest',
      ref_type: 'digest',
      target: NONE,
      payload: {due_today: [{id: 't1', title: 'x'}]},
    };
    assert.deepEqual(open(it), {kind: 'tasks'});
    assert.equal(label(it), 'notif.openTask');
  }
});
test('notifOpenTarget: ops 汇总没有落点按钮（含老数据里挂的假审批 target）', () => {
  assert.equal(
    open({
      kind: 'approval_effect_stuck',
      category: 'ops',
      ref_type: 'digest',
      ref_id: 'approval_effect_stuck:2026-10-13',
      target: NONE,
    }),
    null,
  );
  assert.equal(
    open({
      kind: 'approval_effect_stuck',
      category: 'ops',
      ref_type: 'digest',
      target: {type: 'approval', id: 'approval_effect_stuck:2026-09-22'},
    }),
    null,
  );
  assert.equal(
    open({kind: 'mystery', ref_type: 'digest', target: {type: 'approval', id: 'abc'}}),
    null,
  );
  assert.equal(open({kind: 'mystery', target: {type: 'approval', id: 'x:2026-09-22'}}), null);
  assert.equal(open({kind: 'mystery', category: 'task', target: NONE}), null);
  assert.equal(open({kind: 'mystery'}), null);
});
test('notifOpenTarget: 审批单无独立落点 / 整周计划', () => {
  const ap = {
    kind: 'approval_requested',
    category: 'approval',
    ref_type: 'approval',
    ref_id: 'ap-1',
    target: {type: 'approval', id: 'ap-1'},
  };
  assert.equal(open(ap), null);
  const pw = {kind: 'plan_week_submitted', target: {type: 'plan_week', id: 'bob|2026-W42'}};
  assert.deepEqual(open(pw), {kind: 'plan_week', username: 'bob', monday: '2026-10-12'});
  assert.equal(label(pw), 'notif.open.plan');
});
test('notifOpenTarget: plan target 打开那条任务，不再退回工作台写「打开」', () => {
  const it = {
    kind: 'plan_inserted',
    category: 'plan',
    target: {type: 'plan', id: 'p1', task_id: 't9'},
  };
  assert.deepEqual(open(it), {kind: 'task', id: 't9'});
  assert.equal(label(it), 'notif.openTask');
  assert.deepEqual(open({kind: 'plan_inserted', target: {type: 'plan', id: 't8'}}), {
    kind: 'task',
    id: 't8',
  });
  assert.deepEqual(open({kind: 'task_assigned', target: {type: 'task', id: 't7'}}), {
    kind: 'task',
    id: 't7',
  });
  assert.deepEqual(open({kind: 'task_overdue', target: NONE, payload: {task_id: 't6'}}), {
    kind: 'task',
    id: 't6',
  });
});
test('notifOpenTarget: 公告打开那一条', () => {
  const it = {
    kind: 'announcement_published',
    category: 'announcement',
    target: {type: 'announcement', id: 'ann-1'},
  };
  assert.deepEqual(open(it), {kind: 'announcement', id: 'ann-1'});
  assert.equal(label(it), 'notif.open.announcement');
});
test('notifOpenTarget: 未接来电 → 给主叫发消息；系统接线员不给', () => {
  const human = {
    kind: 'call_missed',
    category: 'call',
    target: {type: 'call', id: 'carol'},
    payload: {caller: 'carol', caller_name: 'Carol', at: '2026-10-13T01:00:00Z', room: 'dm-x'},
  };
  assert.deepEqual(open(human), {kind: 'dm', username: 'carol'});
  assert.equal(label(human), 'notif.open.message');
  assert.equal(
    open({
      kind: 'call_missed',
      category: 'call',
      target: NONE,
      payload: {caller: 'jclaw', room: 'jclaw-vr-123'},
    }),
    null,
  );
  assert.equal(
    open({kind: 'call_missed', category: 'call', target: {type: 'call', id: 'jclaw'}}),
    null,
  );
  assert.deepEqual(
    open({
      kind: 'call_missed',
      category: 'task',
      target: NONE,
      payload: {caller: 'dave', room: 'dm-y'},
    }),
    {kind: 'dm', username: 'dave'},
  );
  assert.equal(
    open({
      kind: 'call_missed',
      category: 'task',
      target: NONE,
      payload: {caller: 'jclaw', room: 'dm-y'},
    }),
    null,
  );
  assert.equal(
    open({
      kind: 'call_missed',
      category: 'task',
      target: NONE,
      payload: {caller: 'erin', room: 'jclaw-vr-9'},
    }),
    null,
  );
});
test('notifOpenTarget: 未知 target 类型兜底到工作台，文案才是通用「打开」', () => {
  const it = {kind: 'report_submitted', target: {type: 'report', id: 'u|2026-10-13'}};
  assert.deepEqual(open(it), {kind: 'workdesk'});
  assert.equal(label(it), 'notif.openTarget');
});
test('落点按钮文案 key 四语言齐全', () => {
  const keys = [
    'notif.open.plan',
    'notif.open.announcement',
    'notif.open.message',
    'notif.openTask',
    'notif.openTarget',
    'notif.cat.call',
    'notif.factCaller',
    'notif.factCallTime',
  ];
  for (const loc of ['zh-CN', 'zh-TW', 'ja-JP', 'en-US']) {
    const dict = JSON.parse(
      readFileSync(new URL(`../../i18n/locales/${loc}.json`, import.meta.url), 'utf8'),
    );
    for (const k of keys) assert.ok(dict[k], `${loc} 缺 ${k}`);
  }
});
test('工作台新目标 / 新派任务通知(后端 #1811):落到「安排计划」;工作台任务 id 绝不当 JClaw 任务去开', () => {
  const goal = notifOpenTarget({
    kind: 'plan_workbench_goal_open',
    ref_type: 'workbench_goal',
    ref_id: 'jclaw:2026:W41',
    target: {type: 'workbench_goal', id: 'jclaw:2026:W41'},
    payload: {
      project_id: 'jclaw',
      cycle_id: '2026:W41',
      project_name: 'JClaw',
      goal_title: '年底 Bug 修复',
      due_at: '2026-12-26',
    },
  });
  assert.deepEqual(goal, {
    kind: 'work_goal',
    project_id: 'jclaw',
    cycle_id: '2026:W41',
    project_name: 'JClaw',
    goal_title: '年底 Bug 修复',
    due_at: '2026-12-26',
  });
  assert.deepEqual(notifOpenTarget({target: {type: 'workbench_goal', id: 'jclaw:c2'}}), {
    kind: 'work_goal',
    project_id: 'jclaw',
    cycle_id: 'c2',
    project_name: '',
    goal_title: '',
    due_at: '',
  });
  const task = notifOpenTarget({
    kind: 'plan_workbench_task_assigned',
    ref_type: 'workbench_task',
    ref_id: 'T-130',
    target: {type: 'workbench_task', id: 'T-130'},
    payload: {
      task_id: 'T-130',
      task_title: '修复人员登录报错',
      project_id: 'jclaw',
      cycle_id: 'c1',
    },
  });
  assert.equal(task.kind, 'work_task');
  assert.equal(task.task_id, 'T-130');
  assert.equal(notifOpenLabelKey(goal), 'notif.open.workPlan');
  assert.equal(notifOpenLabelKey(task), 'notif.open.workPlan');
  assert.equal(
    notifOpenTarget({ref_type: 'workbench_task', ref_id: 'T-9', payload: {task_id: 'T-9'}}).kind,
    'work_task',
  );
  assert.deepEqual(notifOpenTarget({target: {type: 'workbench_goal', id: 'nocolon'}}), {
    kind: 'workdesk',
  });
  assert.deepEqual(notifOpenTarget({target: {type: 'task', id: 'abc'}}), {kind: 'task', id: 'abc'});
  const zh = JSON.parse(
    readFileSync(new URL('../../i18n/locales/zh-CN.json', import.meta.url), 'utf8'),
  );
  assert.equal(zh['notif.open.workPlan'], '安排计划');
});
test('接线:通知中心与 ?open_work_goal= / ?open_work_task= 深链都落到「我的计划」+ 预选表单', () => {
  const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
  const scr = strip(readFileSync(new URL('./NotificationsScreen.tsx', import.meta.url), 'utf8'));
  assert.match(
    scr,
    /case 'work_goal':\s*if \(onPlanWork\) return onPlanWork\(goalSelection\(o\)\);/,
  );
  assert.match(
    scr,
    /case 'work_task':\s*if \(onPlanWork\) return onPlanWork\(taskSelection\(o\)\);/,
  );
  const shell = strip(
    readFileSync(new URL('../../shell/DesktopShell.tsx', import.meta.url), 'utf8'),
  );
  assert.match(shell, /onPlanWork=\{openWorkPlan\}/);
  assert.match(
    shell,
    /function openWorkPlan\(sel: WorkSelection\) \{\s*if \(!sel \|\| !me\) return;\s*openPlanWeek\(me, ''\);\s*onPlanWork\(sel\);/,
  );
  assert.match(
    shell,
    /const sel = selectionFromDeepLink\(params\);\s*if \(sel\) openWorkPlan\(sel\);/,
  );
  assert.match(
    shell,
    /url\.searchParams\.delete\('open_work_goal'\);\s*url\.searchParams\.delete\('open_work_task'\);/,
    '开后清参数,刷新不重复弹',
  );
});
test('groupNotifSections: todo view groups by type in fixed order, unknown types last', () => {
  const items = [
    {id: 'a', category: 'task'},
    {id: 'b', category: 'approval'},
    {id: 'c', category: 'mystery'},
    {id: 'd', category: 'approval'},
  ];
  const sections = groupNotifSections(items, 'todo', () => 'x');
  assert.deepEqual(
    sections.map((s) => [s.key, s.items.map((i) => i.id)]),
    [
      ['approval', ['b', 'd']],
      ['task', ['a']],
      ['other', ['c']],
    ],
  );
});
test('groupNotifSections: other views group by day and keep item order', () => {
  const items = [
    {id: 'a', created_at: '2026-11-05T09:00:00+09:00'},
    {id: 'b', created_at: '2026-11-04T18:00:00+09:00'},
    {id: 'c', created_at: '2026-11-05T08:00:00+09:00'},
  ];
  const sections = groupNotifSections(items, 'all', (iso) => String(iso).slice(0, 10));
  assert.deepEqual(
    sections.map((s) => [s.key, s.items.map((i) => i.id)]),
    [
      ['2026-11-05', ['a', 'c']],
      ['2026-11-04', ['b']],
    ],
  );
});
test('groupNotifSections reflects changed content for the same ids', () => {
  const before = groupNotifSections([{id: 'a', category: 'task', title: '旧'}], 'todo', () => 'x');
  const after = groupNotifSections(
    [{id: 'a', category: 'approval', title: '新'}],
    'todo',
    () => 'x',
  );
  assert.equal(before[0].key, 'task');
  assert.equal(after[0].key, 'approval');
  assert.equal(after[0].items[0].title, '新');
});
test('NotificationsScreen groups every render instead of memoizing on ids', () => {
  const screen = readFileSync(new URL('./NotificationsScreen.tsx', import.meta.url), 'utf8');
  assert.match(screen, /const sections: Section\[\] = groupNotifSections\(shown, view, dayKey\)/);
  assert.doesNotMatch(screen, /shown\.map\(i => i\.id \+ \(i\.read_at/);
});
