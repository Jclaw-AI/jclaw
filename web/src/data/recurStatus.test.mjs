import assert from 'node:assert/strict';
import test from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  recurStatus,
  recurRule,
  recurRuleText,
  recurStoppedLocally,
  monthDay,
} from './recurStatus.ts';
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
const read = async (rel) => strip(await readFile(new URL(`../${rel}`, import.meta.url), 'utf8'));
const t = (k, v) => {
  const dict = {
    'task.repeatRule.daily': '每天',
    'task.repeatRule.weekdays': '工作日',
    'task.repeatRule.weekly': '周{days}',
    'teamAtt.weekday.0': '日',
    'teamAtt.weekday.1': '一',
    'teamAtt.weekday.3': '三',
    'teamAtt.weekday.5': '五',
  };
  return (dict[k] || k).replace(/\{(\w+)\}/g, (_, n) => String(v?.[n] ?? ''));
};
const tEn = (k, v) => {
  const dict = {
    'task.repeatRule.weekly': 'Every {days}',
    'teamAtt.weekday.1': 'Mon',
    'teamAtt.weekday.3': 'Wed',
    'teamAtt.weekday.5': 'Fri',
  };
  return (dict[k] || k).replace(/\{(\w+)\}/g, (_, n) => String(v?.[n] ?? ''));
};
test('三态:新字段在 → active / stopped;★缺 recur_active(老后端)→ legacy,不能当成已停', () => {
  assert.deepEqual(
    recurStatus({
      recurring: true,
      recur_kind: 'daily',
      recur_active: true,
      recur_next_at: '2026-10-11',
    }),
    {kind: 'active', rule: {type: 'daily'}, nextAt: '2026-10-11'},
  );
  assert.deepEqual(
    recurStatus({
      recurring: true,
      recur_active: false,
      recur_stopped_at: '2026-10-09T18:20:00+09:00',
    }),
    {kind: 'stopped', stoppedAt: '2026-10-09'},
  );
  assert.deepEqual(recurStatus({recurring: true, recur_kind: 'daily'}), {kind: 'legacy'});
  assert.deepEqual(recurStatus({repeat_rule: 'weekdays'}), {kind: 'legacy'});
  assert.deepEqual(recurStatus({}), {kind: 'none'});
  assert.deepEqual(recurStatus(null), {kind: 'none'});
  assert.deepEqual(recurStatus({recur_active: false, recur_stopped_at: null}), {kind: 'none'});
  assert.deepEqual(recurStatus({recur_template_id: 'tpl1', recur_active: false}), {
    kind: 'stopped',
    stoppedAt: null,
  });
});
test('规则:recur_rule_label 优先,其次 recur_kind + recur_days,再其次老字段', () => {
  assert.deepEqual(recurRule({recur_rule_label: 'weekly:1,3,5'}), {
    type: 'weekly',
    days: [1, 3, 5],
  });
  assert.deepEqual(
    recurRule({recur_rule_label: 'weekly:0,1'}),
    {type: 'weekly', days: [1, 0]},
    '周日排最后',
  );
  assert.deepEqual(
    recurRule({recur_rule_label: 'weekly:7,5,5'}),
    {type: 'weekly', days: [5, 0]},
    '7 当周日、去重',
  );
  assert.deepEqual(recurRule({recur_rule_label: 'weekdays', recur_kind: 'daily'}), {
    type: 'weekdays',
  });
  assert.deepEqual(recurRule({recur_kind: 'weekly', recur_days: [5, 1, 3]}), {
    type: 'weekly',
    days: [1, 3, 5],
  });
  assert.deepEqual(recurRule({recurrence: 'daily'}), {type: 'daily'});
  assert.equal(recurRule({recur_rule_label: 'weekly:'}), null);
  assert.equal(recurRule({recur_rule_label: 'monthly'}), null);
});
test('规则文案:中文连写「周一三五」;英文逗号隔开;日期 MM/DD', () => {
  assert.equal(recurRuleText({type: 'weekly', days: [1, 3, 5]}, t), '周一三五');
  assert.equal(recurRuleText({type: 'weekly', days: [1, 3, 5]}, tEn), 'Every Mon, Wed, Fri');
  assert.equal(recurRuleText({type: 'daily'}, t), '每天');
  assert.equal(recurRuleText(null, t), '');
  assert.equal(monthDay('2026-10-09'), '10/09', 'MM/DD 补零');
  assert.equal(monthDay(null), '');
});
test('停止后就地变灰:本地覆盖成 stopped,已有的停止时间不被覆盖', () => {
  const active = {
    recurring: true,
    recur_kind: 'daily',
    recur_active: true,
    recur_next_at: '2026-10-11',
  };
  assert.deepEqual(recurStatus(recurStoppedLocally(active, '2026-10-10')), {
    kind: 'stopped',
    stoppedAt: '2026-10-10',
  });
  assert.deepEqual(recurStatus(recurStoppedLocally({recurring: true}, '2026-10-10')), {
    kind: 'stopped',
    stoppedAt: '2026-10-10',
  });
  assert.equal(
    recurStatus(
      recurStoppedLocally(
        {recur_active: false, recur_stopped_at: '2026-10-01T09:00:00+09:00', recurring: true},
        '2026-10-10',
      ),
    ).stoppedAt,
    '2026-10-01',
  );
});
test('适配:recur_active 只收 boolean —— 缺字段保持 undefined(否则老后端全显示成「已停止」)', async () => {
  const live = await read('data/live.ts');
  assert.match(
    live,
    /recur_active: typeof t\.recur_active === 'boolean' \? t\.recur_active : undefined/,
  );
});
test('后端 #1783 实际形状:week_done(计划项铺完本周自动停用)不能显示成「已停止」', () => {
  const active = {
    recur_template_id: 'tpl',
    recur_rule_label: 'weekdays',
    recur_active: true,
    recur_stopped_at: null,
    recur_next_at: '2026-10-13',
    recur_state: 'active',
  };
  assert.deepEqual(recurStatus(active), {
    kind: 'active',
    rule: {type: 'weekdays'},
    nextAt: '2026-10-13',
  });
  const stopped = {
    recur_template_id: 'tpl',
    recur_rule_label: 'daily',
    recur_active: false,
    recur_stopped_at: '2026-10-10T09:12:00+09:00',
    recur_next_at: null,
    recur_state: 'stopped',
  };
  assert.deepEqual(recurStatus(stopped), {kind: 'stopped', stoppedAt: '2026-10-10'});
  const weekDone = {
    recur_template_id: 'tpl',
    recur_rule_label: 'daily',
    recur_active: false,
    recur_stopped_at: null,
    recur_next_at: null,
    recur_state: 'week_done',
  };
  assert.deepEqual(recurStatus(weekDone), {kind: 'legacy'});
  assert.equal(recurStatus(recurStoppedLocally(weekDone, '2026-10-10')).kind, 'stopped');
});
