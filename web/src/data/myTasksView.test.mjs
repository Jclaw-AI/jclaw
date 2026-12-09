import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdirSync, readFileSync, writeFileSync} from 'node:fs';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {dirname, join} from 'node:path';
import {build} from 'esbuild';
const here = dirname(fileURLToPath(import.meta.url));
const pkgRoot = join(here, '..', '..');
async function loadModel() {
  const entry = `export * from ${JSON.stringify(join(here, 'myTasksView.ts'))};\nexport {taskStatusTag, workflowTag} from ${JSON.stringify(join(here, 'model.ts'))};\n`;
  const outDir = join(pkgRoot, 'node_modules', '.cache', 'my-tasks-test');
  mkdirSync(outDir, {recursive: true});
  const out = join(outDir, `bundle-${process.pid}.cjs`);
  await build({
    stdin: {contents: entry, resolveDir: here, loader: 'ts'},
    bundle: true,
    platform: 'node',
    format: 'cjs',
    outfile: out,
    logLevel: 'silent',
    packages: 'external',
    alias: {'react-native': 'react-native-web'},
    loader: {'.ttf': 'empty', '.png': 'empty'},
  });
  return import(pathToFileURL(out).href);
}
const modelP = loadModel();
const jstToday = () => new Date(Date.now() + 9 * 3600e3).toISOString().slice(0, 10);
const ymThis = () => jstToday().slice(0, 7);
const ME = 'Taro';
const mk = (id, extra = {}) => ({
  id,
  message: `t${id}`,
  status: 'open',
  assignees: ['taro'],
  created_at: `${jstToday()}T01:00:00Z`,
  ...extra,
});
const prevMonthDay = (day) => {
  const [y, mo] = ymThis().split('-').map(Number);
  const d = new Date(Date.UTC(y, mo - 2, day));
  return d.toISOString().slice(0, 10);
};
const cancelOverdue = () =>
  mk('cancel-old', {
    due_at: `${ymThis()}-01T10:00:00+09:00`,
    started_at: `${prevMonthDay(28)}T10:00:00+09:00`,
    created_at: `${prevMonthDay(27)}T01:00:00Z`,
    pending_request: {type: 'cancel', status: 'pending', requested_by: 'taro'},
  });
test('根因:cancel/未知 pending_request.type 的逾期任务,标签不再 undefined、taskStatusTag 不抛', async () => {
  const m = await modelP;
  const now = Date.parse('2026-10-16T12:00:00+09:00');
  assert.equal(m.workflowTag(cancelOverdue()).label, '待审·取消');
  assert.equal(
    m.workflowTag(mk('x', {pending_request: {type: 'whatever_new_flow', status: 'pending'}})).label,
    '待审',
  );
  assert.doesNotThrow(() => m.taskStatusTag(cancelOverdue(), now));
  assert.equal(m.taskStatusTag(cancelOverdue(), now).label, '待审·取消');
  assert.equal(
    m.taskStatusTag(
      mk('a', {due_at: '2026-10-01T10:00:00+09:00', started_at: '2026-09-30T00:00:00Z'}),
      now,
    ).label,
    '逾期',
  );
  assert.equal(
    m.taskStatusTag(
      mk('b', {
        pending_request: {type: 'delay', status: 'pending'},
        due_at: '2026-10-01T10:00:00+09:00',
      }),
      now,
    ).label,
    '待审·延期',
  );
});
const COMBOS = [];
for (const timeRange of ['month', 'all'])
  for (const status of ['pending', 'all']) COMBOS.push({timeRange, status});
test('四种组合 × 有数据:每桶都能算出来,脏任务进「待审批/全部」,去重后 key 唯一', async () => {
  const m = await modelP;
  const tasks = [
    mk('open-now'),
    mk('done-now', {status: 'done'}),
    mk('cancelled-now', {status: 'cancelled'}),
    mk('pending-month', {
      created_at: `${ymThis()}-${jstToday().endsWith('-01') ? '02' : '01'}T01:00:00Z`,
      pending_request: {type: 'reschedule', status: 'pending'},
    }),
    cancelOverdue(),
    mk('null-assignee', {assignees: [null, 'TARO']}),
    mk('bad-plan-date', {plan_kind: 'daily', estimate_hours: 1, plan_date: 20261015}),
    mk('not-mine', {assignees: ['hanako']}),
    null,
  ];
  for (const c of COMBOS) {
    const b = m.buildMyTaskBuckets({
      tasks,
      me: ME,
      viewMode: 'received',
      timeRange: c.timeRange,
      customDate: '',
      actionableIds: new Set(),
      planPending: [mk('pending-month', {plan_status: 'plan_pending'})],
    });
    const shown = m.pickMyTaskBucket(b, c.status);
    assert.ok(shown.length > 0, `${c.timeRange}/${c.status} 应有数据`);
    assert.ok(!shown.some((t) => t.status === 'cancelled'), '已取消不显示');
    assert.ok(!shown.some((t) => t.id === 'not-mine'), '别人的任务不显示');
    const ids = shown.map((t) => t.id);
    assert.equal(
      new Set(ids).size,
      ids.length,
      `${c.timeRange}/${c.status} 不得有重复 key: ${ids}`,
    );
    if (c.status === 'pending')
      assert.deepEqual(ids.sort(), ['pending-month', 'cancel-old'].sort());
    if (c.timeRange === 'all' && c.status === 'all')
      assert.ok(
        ids.includes('cancel-old') &&
          ids.includes('null-assignee') &&
          ids.includes('bad-plan-date'),
      );
    for (const t of shown) assert.doesNotThrow(() => m.taskStatusTag(t));
  }
  const month = m.buildMyTaskBuckets({
    tasks,
    me: ME,
    timeRange: 'month',
    customDate: '',
    actionableIds: new Set(),
  });
  assert.ok(month.pending.some((t) => t.id === 'cancel-old'));
  const today = m.buildMyTaskBuckets({
    tasks,
    me: ME,
    timeRange: 'today',
    customDate: '',
    actionableIds: new Set(),
  });
  assert.ok(!today.all.some((t) => t.id === 'pending-month'));
});
test('四种组合 × 无数据 / 非数组 / 空审批箱:返回空桶而不是抛错', async () => {
  const m = await modelP;
  for (const c of COMBOS) {
    for (const tasks of [[], undefined, null, 'oops']) {
      const b = m.buildMyTaskBuckets({
        tasks,
        me: ME,
        timeRange: c.timeRange,
        customDate: '',
        actionableIds: undefined,
        planPending: undefined,
        subReviews: [null],
      });
      assert.deepEqual(m.pickMyTaskBucket(b, c.status), []);
    }
  }
});
test('脏字段防御:taskAssignees / planDateOf / uniqById', async () => {
  const m = await modelP;
  assert.deepEqual(m.taskAssignees({assignees: [null, '', 'a', 7]}), ['a', '7']);
  assert.deepEqual(m.taskAssignees({assignees: 'a,b'}), []);
  assert.deepEqual(m.taskAssignees(null), []);
  assert.equal(m.planDateOf({plan_date: 20261015}), '');
  assert.equal(m.planDateOf({plan_date: '2026-10-15'}), '2026-10-15');
  assert.deepEqual(
    m.uniqById([{id: 1}, {id: '1'}, null, {id: 2}]).map((x) => x.id),
    [1, 2],
  );
});
test('ErrorBoundary:捕获子树异常 → 显示标题+重试;重试后恢复渲染;resetKeys 变化自动恢复', async () => {
  const React = (await import('react')).default;
  const {renderToStaticMarkup} = await import('react-dom/server');
  const outDir = join(pkgRoot, 'node_modules', '.cache', 'my-tasks-test');
  const out = join(outDir, `eb-${process.pid}.cjs`);
  await build({
    stdin: {
      contents: `export {ErrorBoundary} from ${JSON.stringify(join(here, '..', 'components', 'ErrorBoundary.tsx'))};`,
      resolveDir: here,
      loader: 'ts',
    },
    bundle: true,
    platform: 'node',
    format: 'cjs',
    outfile: out,
    logLevel: 'silent',
    packages: 'external',
    alias: {'react-native': 'react-native-web'},
    loader: {'.ttf': 'empty', '.png': 'empty'},
  });
  const {ErrorBoundary} = await import(pathToFileURL(out).href);
  const Boom = () => {
    throw new Error('boom from list');
  };
  assert.deepEqual(ErrorBoundary.getDerivedStateFromError(new Error('x')).error.message, 'x');
  const ok = renderToStaticMarkup(
    React.createElement(
      ErrorBoundary,
      {title: 'T', retryLabel: 'R'},
      React.createElement('span', null, 'fine'),
    ),
  );
  assert.match(ok, /fine/);
  let retried = 0;
  const inst = new ErrorBoundary({
    title: 'タスク一覧の表示でエラー',
    retryLabel: '再試行',
    onRetry: () => {
      retried += 1;
    },
    children: React.createElement(Boom),
  });
  inst.setState = (patch) => {
    inst.state = {...inst.state, ...(typeof patch === 'function' ? patch(inst.state) : patch)};
  };
  inst.state = ErrorBoundary.getDerivedStateFromError(new Error('boom from list'));
  const html = renderToStaticMarkup(inst.render());
  assert.match(html, /タスク一覧の表示でエラー/);
  assert.match(html, /boom from list/);
  assert.match(html, /再試行/);
  inst.reset();
  assert.equal(retried, 1);
  assert.equal(inst.state.error, null);
  inst.state = ErrorBoundary.getDerivedStateFromError(new Error('again'));
  inst.props = {...inst.props, resetKeys: ['month', 'all']};
  inst.componentDidUpdate({...inst.props, resetKeys: ['week', 'all']});
  assert.equal(inst.state.error, null);
});
