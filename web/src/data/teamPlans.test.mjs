import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {
  splitTeamWeekItems,
  teamPlanQueryKey,
  teamPlanWeekPath,
  TEAM_PLAN_REFETCH_MS,
} from './teamPlans.ts';
test('scope=all 的扁平 items 按 owner 拆给每个人（大小写不敏感、去掉已取消、丢弃名单外）', () => {
  const items = [
    {id: '1', owner: 'alice', status: 'todo'},
    {id: '2', owner: 'Bob', status: 'done'},
    {id: '3', owner: 'alice', status: 'cancelled'},
    {id: '4', owner: 'mallory', status: 'todo'},
    {id: '5', owner: '', status: 'todo'},
  ];
  const by = splitTeamWeekItems(items, ['alice', 'bob', 'carol']);
  assert.deepEqual([...by.keys()], ['alice', 'bob', 'carol']);
  assert.deepEqual(
    by.get('alice').map((i) => i.id),
    ['1'],
  );
  assert.deepEqual(
    by.get('bob').map((i) => i.id),
    ['2'],
  );
  assert.deepEqual(by.get('carol'), []);
  assert.deepEqual(splitTeamWeekItems(undefined, ['x']).get('x'), []);
});
test('团队键挂在 plan-week 前缀下（广义失效/乐观更新都覆盖到），路径带 scope=all', () => {
  assert.deepEqual(teamPlanQueryKey('2026-W43'), ['plan-week', '2026-W43', '*']);
  assert.equal(teamPlanWeekPath('2026-W43'), '/api/plan/week?week_of=2026-W43&scope=all');
  assert.equal(TEAM_PLAN_REFETCH_MS, 60000);
});
test('useTeamPlans 不再逐人并发查询；一次查询、前台 60s、后台停', () => {
  const src = readFileSync(new URL('./plan.ts', import.meta.url), 'utf8');
  const body = src.slice(
    src.indexOf('export function useTeamPlans'),
    src.indexOf('export function usePlanRetro'),
  );
  assert.ok(body.length > 0);
  assert.doesNotMatch(body, /useQueries\(/);
  assert.doesNotMatch(body, /users\.map\(u => \(\{\s*queryKey/);
  assert.match(src, /queryKey: teamPlanQueryKey\(weekOf\)/);
  assert.match(src, /getPlanWeekTeam\(weekOf\)/);
  assert.match(body, /useTeamWeekQuery\(weekOf, on, true\)/);
  assert.match(
    src,
    /refetchInterval: on && poll \? TEAM_PLAN_REFETCH_MS : false,\s*refetchIntervalInBackground: false/,
  );
  assert.doesNotMatch(
    src,
    /useQueries\(|import \{[^}]*useQueries/,
    'plan.ts 里不应再有逐人并发查询',
  );
});
test('scope=all 不带容量/象限分布：前端按 worker planWeekAgg 同口径补算', async () => {
  const {aggregateWeekItems} = await import('./teamPlans.ts');
  const agg = aggregateWeekItems([
    {estimate_hours: 2, quadrant: 'core', status: 'todo'},
    {estimate_hours: '1.5', plan_kind: 'initiative', value_level: 'high'},
    {estimate_hours: 3, plan_kind: 'routine'},
    {estimate_hours: 9, quadrant: 'core', status: 'cancelled'},
  ]);
  assert.equal(agg.planned_hours, 6.5);
  assert.deepEqual(agg.distribution.core, {count: 1, hours: 2});
  assert.deepEqual(agg.distribution.growth, {count: 1, hours: 1.5});
  assert.deepEqual(agg.distribution.chore, {count: 1, hours: 3});
  assert.deepEqual(agg.distribution.explore, {count: 0, hours: 0});
});
