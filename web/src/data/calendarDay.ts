const DAY_MS = 24 * 60 * 60 * 1000;
function utcDate(ymd: string): Date {
  const [year, month, day] = ymd.slice(0, 10).split('-').map(Number);
  return new Date(Date.UTC(year, month - 1, day));
}
function formatUtcDate(date: Date): string {
  return `${date.getUTCFullYear()}-${String(date.getUTCMonth() + 1).padStart(2, '0')}-${String(date.getUTCDate()).padStart(2, '0')}`;
}
export function shiftCalendarDay(ymd: string, days: number): string {
  const date = utcDate(ymd);
  date.setUTCDate(date.getUTCDate() + days);
  return formatUtcDate(date);
}
export function calendarWeekday(ymd: string): number {
  return utcDate(ymd).getUTCDay();
}
export function calendarDayDistance(fromYmd: string, toYmd: string): number {
  return Math.round((utcDate(toYmd).getTime() - utcDate(fromYmd).getTime()) / DAY_MS);
}
export function mondayOfCalendarWeek(ymd: string): string {
  const weekday = calendarWeekday(ymd);
  return shiftCalendarDay(ymd, -(weekday === 0 ? 6 : weekday - 1));
}
export function relativeDayKey(date: string, today: string): string {
  const distance = calendarDayDistance(date, today);
  if (distance === 0) return 'day.today';
  if (distance === 1) return 'day.yesterday';
  if (distance === 2) return 'day.dayBefore';
  return '';
}
