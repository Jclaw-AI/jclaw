const JST_OFFSET_MS = 9 * 60 * 60 * 1000;
const MIN_TIMER_DELAY_MS = 1000;
export function jstDayKey(nowMs: number = Date.now()): string {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Tokyo',
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(new Date(nowMs));
  const value = (type: Intl.DateTimeFormatPartTypes) =>
    parts.find((part) => part.type === type)?.value || '';
  return `${value('year')}-${value('month')}-${value('day')}`;
}
export function jstMinutesNow(nowMs: number = Date.now()): number {
  const parts = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'Asia/Tokyo',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).formatToParts(new Date(nowMs));
  const value = (type: Intl.DateTimeFormatPartTypes) =>
    Number(parts.find((part) => part.type === type)?.value || 0);
  return value('hour') * 60 + value('minute');
}
export function millisecondsUntilNextJstDay(nowMs: number = Date.now()): number {
  const [year, month, day] = jstDayKey(nowMs).split('-').map(Number);
  const nextMidnightMs = Date.UTC(year, month - 1, day + 1) - JST_OFFSET_MS;
  return Math.max(MIN_TIMER_DELAY_MS, nextMidnightMs - nowMs + MIN_TIMER_DELAY_MS);
}
