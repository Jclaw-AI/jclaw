import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {isPlanTask, taskAwaitingAccept, taskInProgress} from './taskLifecycle.ts';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
const inserted = {
  id: 'p1',
  status: 'open',
  plan_kind: 'routine',
  estimate_hours: 2,
  plan_status: 'approved',
  source: 'assigned',
  workbench_task: {id: 'T-1'},
};
const legacy = {id: 't1', status: 'open'};
test('已审批的计划项(没写接收 / 开始时间)= 进行中,不是待接受;与卡片标签同一口径', async () => {
  assert.equal(isPlanTask(inserted), true);
  assert.equal(taskInProgress(inserted), true);
  assert.equal(taskAwaitingAccept(inserted), false);
  const model = await read('data/model.ts');
  assert.match(
    model,
    /if \(isPlan\) \{[\s\S]*?if \(t\.plan_status === 'approved'\)\s*return \{label: '进行中'/,
  );
});
test('待审 / 退回的计划项:既不是进行中也不是待接受(它们显示待审 / 已退回)', () => {
  for (const ps of ['plan_pending', 'returned', 'draft']) {
    const t = {...inserted, plan_status: ps};
    assert.equal(taskInProgress(t), false, ps);
    assert.equal(taskAwaitingAccept(t), false, ps);
  }
});
test('普通任务照旧:没接收 = 待接受;接收或开始后 = 进行中', () => {
  assert.equal(taskAwaitingAccept(legacy), true);
  assert.equal(taskInProgress(legacy), false);
  assert.equal(taskInProgress({...legacy, accepted_at: '2026-10-14T09:00:00+09:00'}), true);
  assert.equal(taskAwaitingAccept({...legacy, started_at: '2026-10-14T09:00:00+09:00'}), false);
  assert.equal(isPlanTask({estimate_hours: 0}), true);
});
test('接线:统计条 / 员工总览 / 通知提醒三处都改用同一口径,不再只看 accepted_at / started_at', async () => {
  for (const rel of ['features/plan/MyPlanView.tsx', 'features/overview/StaffTaskOverview.tsx']) {
    const s = await read(rel);
    assert.match(s, /active\.filter\(taskInProgress\)/, rel);
    assert.match(s, /active\.filter\(taskAwaitingAccept\)/, rel);
    assert.doesNotMatch(s, /!t0?\.started_at && !t0?\.accepted_at/, rel);
  }
  const n = await read('features/notifications/NotificationsScreen.tsx');
  assert.match(
    n,
    /if \(taskAwaitingAccept\(tk\)\) reasons\.push\(t\('notif\.alertPendingAccept'\)\);/,
  );
  assert.doesNotMatch(n, /if \(!tk\.accepted_at\) reasons\.push/);
});
