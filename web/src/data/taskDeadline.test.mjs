import assert from 'node:assert/strict';
import test from 'node:test';
import {isTaskPastDue, planDeadlineMs} from './taskDeadline.ts';
const at = (s) => Date.parse(s);
test('日计划:没设 due_at → 计划日下班(东京 19:00)前都不逾期;slot_end 不参与', () => {
  const dl = planDeadlineMs({planDay: '2026-10-14'});
  assert.equal(dl, at('2026-10-14T19:00:00+09:00'));
  assert.equal(isTaskPastDue({closed: false, dueMs: dl}, at('2026-10-14T16:06:00+09:00')), false);
  assert.equal(isTaskPastDue({closed: false, dueMs: dl}, at('2026-10-14T18:59:59+09:00')), false);
  assert.equal(isTaskPastDue({closed: false, dueMs: dl}, at('2026-10-14T19:00:01+09:00')), true);
  assert.equal(at('2026-10-14T18:00:00+08:00'), dl);
});
test('日计划:有 due_at 按 due_at;延期 / 卡住的预计完成优先;拿不到日期不判逾期', () => {
  assert.equal(
    planDeadlineMs({planDay: '2026-10-14', dueAt: '2026-10-16T18:00:00+09:00'}),
    at('2026-10-16T18:00:00+09:00'),
  );
  assert.equal(
    planDeadlineMs({
      planDay: '2026-10-14',
      dueAt: '2026-10-16T18:00:00+09:00',
      expectedAt: '2026-10-17T12:00:00+09:00',
    }),
    at('2026-10-17T12:00:00+09:00'),
  );
  assert.equal(planDeadlineMs({}), undefined);
  assert.equal(planDeadlineMs({planDay: 'bad'}), undefined);
  assert.equal(isTaskPastDue({closed: false, dueMs: undefined}, Date.now()), false);
});
test('普通任务保留精确截止;已关闭的永不逾期', () => {
  const now = at('2026-07-28T03:00:00.000Z');
  assert.equal(isTaskPastDue({closed: false, dueMs: now - 1}, now), true);
  assert.equal(isTaskPastDue({closed: false, dueMs: now + 1}, now), false);
  assert.equal(isTaskPastDue({closed: true, dueMs: now - 1}, now), false);
});
test('接线:model.taskIsOverdue 的计划分支走 planDeadlineMs,不再用 slot_end', async () => {
  const {readFile} = await import('node:fs/promises');
  const s = (await readFile(new URL('./model.ts', import.meta.url), 'utf8')).replace(
    /^\s*\/\/.*$/gm,
    '',
  );
  const fn = s.slice(
    s.indexOf('export function taskIsOverdue'),
    s.indexOf('export function isoLocalDate'),
  );
  assert.match(fn, /planDeadlineMs\(\{planDay, dueAt: t\.due_at, expectedAt\}\)/);
  assert.doesNotMatch(fn, /slot_end/);
});
