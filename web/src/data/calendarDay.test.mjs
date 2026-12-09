import assert from 'node:assert/strict';
import test from 'node:test';
import {
  calendarDayDistance,
  calendarWeekday,
  mondayOfCalendarWeek,
  relativeDayKey,
  shiftCalendarDay,
} from './calendarDay.ts';
test('calendar navigation crosses month, year, and week boundaries', () => {
  assert.equal(shiftCalendarDay('2026-07-20', -1), '2026-07-19');
  assert.equal(shiftCalendarDay('2026-07-31', 1), '2026-08-01');
  assert.equal(shiftCalendarDay('2026-01-01', -1), '2025-12-31');
});
test('Monday boundaries map Sunday to the previous week', () => {
  assert.equal(calendarWeekday('2026-07-20'), 1);
  assert.equal(mondayOfCalendarWeek('2026-07-20'), '2026-07-20');
  assert.equal(mondayOfCalendarWeek('2026-07-19'), '2026-07-13');
});
test('relative labels are based on calendar days instead of host timezone', () => {
  assert.equal(calendarDayDistance('2026-07-18', '2026-07-20'), 2);
  assert.equal(relativeDayKey('2026-07-20', '2026-07-20'), 'day.today');
  assert.equal(relativeDayKey('2026-07-19', '2026-07-20'), 'day.yesterday');
  assert.equal(relativeDayKey('2026-07-18', '2026-07-20'), 'day.dayBefore');
  assert.equal(relativeDayKey('2026-07-17', '2026-07-20'), '');
});
