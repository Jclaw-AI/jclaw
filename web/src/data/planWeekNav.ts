import {mondayOfCalendarWeek} from './calendarDay.ts';
export type PlanWeekNav =
  | {
      mode: 'follow';
      picked: string;
    }
  | {
      mode: 'pinned';
      monday: string;
      picked: string;
    };
export const FOLLOW_CURRENT_WEEK: PlanWeekNav = {mode: 'follow', picked: ''};
export function resolvePlanWeek(
  nav: PlanWeekNav,
  today: string,
): {
  monday: string;
  pickedDate: string;
  following: boolean;
} {
  const currentMonday = mondayOfCalendarWeek(today);
  if (nav.mode === 'follow') {
    const picked =
      nav.picked && mondayOfCalendarWeek(nav.picked) === currentMonday ? nav.picked : '';
    return {monday: currentMonday, pickedDate: picked, following: true};
  }
  return {monday: nav.monday, pickedDate: nav.picked, following: false};
}
export function navigatePlanWeek(today: string, monday: string, picked = ''): PlanWeekNav {
  const target = mondayOfCalendarWeek(picked || monday);
  if (target === mondayOfCalendarWeek(today)) return {mode: 'follow', picked};
  return {mode: 'pinned', monday: target, picked};
}
export function clearPlanPicked(nav: PlanWeekNav): PlanWeekNav {
  return nav.picked ? {...nav, picked: ''} : nav;
}
export function setPlanPicked(nav: PlanWeekNav, picked: string): PlanWeekNav {
  return nav.picked === picked ? nav : {...nav, picked};
}
export function msUntilNextJstMidnight(nowMs: number): number {
  const JST = 9 * 3600 * 1000;
  const DAY = 24 * 3600 * 1000;
  const intoDay = (nowMs + JST) % DAY;
  return DAY - intoDay + 1000;
}
