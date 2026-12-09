const JST_OFFSET_MS = 9 * 60 * 60 * 1000;
const DAY_MS = 24 * 60 * 60 * 1000;
export function jstDayRangeMillis(ymd: string): {
  from: number;
  to: number;
} | null {
  const [year, month, day] = String(ymd || '')
    .split('-')
    .map(Number);
  if (!year || !month || !day) return null;
  const from = Date.UTC(year, month - 1, day) - JST_OFFSET_MS;
  return {from, to: from + DAY_MS - 1};
}
export function jstDayKey(at: number = Date.now()): string {
  const wall = new Date(at + JST_OFFSET_MS);
  return `${wall.getUTCFullYear()}-${String(wall.getUTCMonth() + 1).padStart(2, '0')}-${String(wall.getUTCDate()).padStart(2, '0')}`;
}
export function jstStartOfTodayMillis(now: number = Date.now()): number {
  return (
    jstDayRangeMillis(jstDayKey(now)) as {
      from: number;
    }
  ).from;
}
