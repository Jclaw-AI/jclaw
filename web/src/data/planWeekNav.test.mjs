import assert from 'node:assert/strict';
import test, {mock} from 'node:test';
import {readFile} from 'node:fs/promises';
import {
  FOLLOW_CURRENT_WEEK,
  clearPlanPicked,
  msUntilNextJstMidnight,
  navigatePlanWeek,
  resolvePlanWeek,
  setPlanPicked,
} from './planWeekNav.ts';
import {jstDayKey as jstTodayYmd} from './dayClock.ts';
const jst = (ymd, hm = '00:00:00') => Date.parse(`${ymd}T${hm}+09:00`);
test('假时钟跨过周日 24:00(JST)：跟随模式自动从 W42 前移到 W43', () => {
  mock.timers.enable({apis: ['Date', 'setTimeout'], now: jst('2026-10-18', '23:59:30')});
  try {
    const nav = FOLLOW_CURRENT_WEEK;
    let today = jstTodayYmd();
    assert.equal(today, '2026-10-18');
    assert.equal(resolvePlanWeek(nav, today).monday, '2026-10-12');
    let fired = false;
    setTimeout(() => {
      fired = true;
      today = jstTodayYmd();
    }, msUntilNextJstMidnight(Date.now()));
    mock.timers.tick(29000);
    assert.equal(fired, false, '零点前不应触发');
    mock.timers.tick(2000);
    assert.equal(fired, true, '零点后 1s 内必须触发重算');
    assert.equal(today, '2026-10-19');
    const r = resolvePlanWeek(nav, today);
    assert.equal(r.monday, '2026-10-19');
    assert.equal(r.following, true);
  } finally {
    mock.timers.reset();
  }
});
test('睡眠跨了好几天（周五 → 下周一）也直接落到今天所在周，不依赖「昨天」对比', () => {
  const nav = navigatePlanWeek('2026-10-16', '2026-10-12', '2026-10-16');
  assert.deepEqual(nav, {mode: 'follow', picked: '2026-10-16'});
  assert.deepEqual(resolvePlanWeek(nav, '2026-10-16'), {
    monday: '2026-10-12',
    pickedDate: '2026-10-16',
    following: true,
  });
  assert.deepEqual(resolvePlanWeek(nav, '2026-10-19'), {
    monday: '2026-10-19',
    pickedDate: '',
    following: true,
  });
});
test('用户手动翻到别的周：跨天/跨周都不强行跳回', () => {
  const next = navigatePlanWeek('2026-10-16', '2026-10-19');
  assert.equal(next.mode, 'pinned');
  assert.equal(resolvePlanWeek(next, '2026-10-17').monday, '2026-10-19');
  const prev = navigatePlanWeek('2026-10-19', '2026-10-12');
  assert.equal(resolvePlanWeek(prev, '2026-10-20').monday, '2026-10-12');
  assert.equal(resolvePlanWeek(prev, '2026-10-26').monday, '2026-10-12');
});
test('翻回今天所在周（含点「当日」）恢复跟随', () => {
  const back = navigatePlanWeek('2026-10-19', '2026-10-19', '2026-10-19');
  assert.equal(back.mode, 'follow');
  assert.equal(resolvePlanWeek(back, '2026-10-26').monday, '2026-10-26');
  assert.equal(navigatePlanWeek('2026-10-25', '2026-10-19').mode, 'follow');
});
test('选中日的清除/设置不改变跟随/钉住', () => {
  const pinned = navigatePlanWeek('2026-10-19', '2026-10-26', '2026-10-28');
  assert.deepEqual(clearPlanPicked(pinned), {mode: 'pinned', monday: '2026-10-26', picked: ''});
  assert.deepEqual(setPlanPicked(FOLLOW_CURRENT_WEEK, '2026-10-21'), {
    mode: 'follow',
    picked: '2026-10-21',
  });
  assert.equal(clearPlanPicked(FOLLOW_CURRENT_WEEK), FOLLOW_CURRENT_WEEK);
});
test('msUntilNextJstMidnight 以 JST 计算，与本机时区无关', () => {
  assert.equal(msUntilNextJstMidnight(jst('2026-10-18', '23:59:59')), 2000);
  assert.equal(msUntilNextJstMidnight(jst('2026-10-19', '00:00:00')), 24 * 3600 * 1000 + 1000);
});
test('useCurrentJstDay：除零点定时器外还要每分钟兜底（睡眠期间单调时钟不走）', async () => {
  const src = await readFile(new URL('./useCurrentJstDay.ts', import.meta.url), 'utf8');
  assert.match(src, /setInterval\(/);
  assert.match(src, /clearInterval\(poll\)/);
});
