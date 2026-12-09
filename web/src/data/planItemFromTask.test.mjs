import assert from 'node:assert/strict';
import test from 'node:test';
import {planItemFromTask} from './planItemFromTask.ts';
const goal = {project_id: 'p', cycle_id: 'c', title: '目标'};
const task = {id: 'task-1', title: '快照标题', kind: 'development'};
const refs = {issue_refs: [{repository: 'r', number: 1}], evidence: []};
test('任务详情点编辑:工作台目标 / 任务 / 引用 / 来源 / 负责人一个都不能丢', () => {
  const it = planItemFromTask({
    id: 't1',
    message: '标题',
    details: '说明',
    assignees: ['zck-zr'],
    plan_source: 'assigned',
    workbench_goal: goal,
    workbench_task: task,
    workbench_refs: refs,
  });
  assert.equal(it.id, 't1');
  assert.equal(it.title, '标题');
  assert.deepEqual(it.workbench_goal, goal, '漏了 → 已关联目标显示「不关联」');
  assert.deepEqual(it.workbench_task, task, '漏了 → 已关联任务显示「不关联」,保存时可能被清掉');
  assert.deepEqual(it.workbench_refs, refs, '漏了 → 编辑时成果引用区是空的');
  assert.equal(it.source, 'assigned', '漏了 → 主管指派的锁永远不生效');
  assert.equal(it.owner, 'zck-zr');
});
test('字段缺失时是 null/undefined,不是凭空编出来的值', () => {
  const it = planItemFromTask({id: 't2', message: 'x'});
  assert.equal(it.workbench_goal, null);
  assert.equal(it.workbench_task, null);
  assert.equal(it.workbench_refs, null);
  assert.equal(it.source, undefined);
  assert.equal(it.owner, undefined);
});
test('来源只认 self / assigned,别的值不透传', () => {
  assert.equal(planItemFromTask({id: 'a', plan_source: 'self'}).source, 'self');
  assert.equal(planItemFromTask({id: 'a', plan_source: 'admin'}).source, undefined);
  assert.equal(planItemFromTask({id: 'a', plan_source: ''}).source, undefined);
});
