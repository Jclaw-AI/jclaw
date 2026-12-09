import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  adaptWorkbenchGoal,
  planItemWorkbenchGoal,
  workbenchGoalKey,
  workbenchGoalLink,
  workbenchGoalRef,
} from './workbenchGoal.ts';
const goal = {
  project_id: 'project',
  cycle_id: 'period1',
  project_name: '开发项目',
  title: '本期目标',
  goal: '真实目标',
  criteria: '验收条件',
  due_at: '2026-10-31',
  start_at: '',
  url: 'https://workbench.example/?project=project',
};
test('routine work stays unlinked and project writes send IDs, never copied goal text', () => {
  assert.equal(workbenchGoalRef(null), null);
  assert.equal(workbenchGoalKey(null), '');
  assert.deepEqual(workbenchGoalRef(goal), {project_id: 'project', cycle_id: 'period1'});
  assert.notEqual(workbenchGoalKey(goal), workbenchGoalKey({...goal, cycle_id: 'period2'}));
  assert.equal(workbenchGoalKey(goal), workbenchGoalKey({...goal, title: '修改标题'}));
});
test('saved goal survives task adaptation while malformed links are rejected', () => {
  assert.equal(adaptWorkbenchGoal(goal).goal, '真实目标');
  assert.equal(adaptWorkbenchGoal(null), undefined);
  assert.equal(adaptWorkbenchGoal({project_id: 'project'}), undefined);
  assert.equal(workbenchGoalLink(goal), goal.url);
  for (const url of [
    'javascript:alert(1)',
    'https://user:pass@example.test', // trufflehog:ignore (test fixture)
    '/relative',
    'http://example.test',
  ]) {
    assert.equal(workbenchGoalLink({...goal, url}), undefined);
  }
});
test('plan item keeps workbench_goal from top level or metadata, null when absent', () => {
  assert.equal(planItemWorkbenchGoal({id: '1', workbench_goal: goal}).goal, '真实目标');
  assert.equal(
    planItemWorkbenchGoal({id: '1', metadata: {workbench_goal: goal}}).cycle_id,
    'period1',
  );
  assert.equal(
    planItemWorkbenchGoal({
      id: '1',
      workbench_goal: goal,
      metadata: {workbench_goal: {...goal, goal: '旧'}},
    }).goal,
    '真实目标',
  );
  assert.equal(planItemWorkbenchGoal({id: '1'}), null);
  assert.equal(planItemWorkbenchGoal({id: '1', metadata: {}}), null);
  assert.equal(planItemWorkbenchGoal({id: '1', workbench_goal: {project_id: 'project'}}), null);
  assert.equal(planItemWorkbenchGoal(null), null);
});
test('normItem whitelist passes workbench_goal through (plan.ts wiring)', async () => {
  const src = await readFile(new URL('./plan.ts', import.meta.url), 'utf8');
  const start = src.indexOf('export function normItem(');
  assert.ok(start >= 0, 'normItem not found in plan.ts');
  const body = src.slice(start, src.indexOf('\n}\n', start));
  assert.match(
    body,
    /\bworkbench_goal:\s*planItemWorkbenchGoal\(raw\)/,
    'normItem 必须透传 workbench_goal,否则编辑预填/指派锁定/只读摘要/详情拿不到目标',
  );
});
