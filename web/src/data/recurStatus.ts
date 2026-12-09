import type {Task} from './model';
export type RecurRule =
  | {
      type: 'daily';
    }
  | {
      type: 'weekdays';
    }
  | {
      type: 'weekly';
      days: number[];
    };
export type RecurStatus =
  | {
      kind: 'none';
    }
  | {
      kind: 'legacy';
    }
  | {
      kind: 'active';
      rule: RecurRule | null;
      nextAt: string | null;
    }
  | {
      kind: 'stopped';
      stoppedAt: string | null;
    };
type RecurFields = Pick<
  Task,
  | 'recurring'
  | 'recur_kind'
  | 'repeat_rule'
  | 'recurrence'
  | 'recur_template_id'
  | 'recur_active'
  | 'recur_stopped_at'
  | 'recur_next_at'
  | 'recur_rule_label'
  | 'recur_days'
  | 'recur_state'
>;
const isSimple = (s?: string) => s === 'daily' || s === 'weekdays';
function legacyRecurring(t: RecurFields): boolean {
  return (
    t.recurring === true ||
    isSimple(t.recur_kind) ||
    isSimple(t.repeat_rule) ||
    isSimple(t.recurrence)
  );
}
function normDays(raw: unknown): number[] {
  const list = Array.isArray(raw) ? raw : typeof raw === 'string' ? raw.split(/[,\s]+/) : [];
  const set = new Set<number>();
  for (const x of list) {
    const str = typeof x === 'number' ? '' : String(x).trim();
    if (typeof x !== 'number' && !/^\d$/.test(str)) continue;
    const n = typeof x === 'number' ? x : Number(str);
    if (Number.isInteger(n) && n >= 0 && n <= 7) set.add(n === 7 ? 0 : n);
  }
  return [...set].sort((a, b) => (a === 0 ? 7 : a) - (b === 0 ? 7 : b));
}
export function recurRule(t: RecurFields): RecurRule | null {
  const label =
    typeof t.recur_rule_label === 'string' ? t.recur_rule_label.trim().toLowerCase() : '';
  if (label === 'daily' || label === 'weekdays') return {type: label};
  if (label.startsWith('weekly')) {
    const days = normDays(label.slice('weekly'.length).replace(/^:/, ''));
    return days.length ? {type: 'weekly', days} : null;
  }
  const kind =
    [t.recur_kind, t.repeat_rule, t.recurrence].find((v) => typeof v === 'string' && v) || '';
  if (kind === 'daily' || kind === 'weekdays') return {type: kind};
  if (kind === 'weekly') {
    const days = normDays(t.recur_days);
    return days.length ? {type: 'weekly', days} : null;
  }
  return null;
}
export function recurStatus(t: RecurFields | null | undefined): RecurStatus {
  if (!t) return {kind: 'none'};
  if (t.recur_state === 'week_done' && t.recur_active === false) return {kind: 'legacy'};
  if (typeof t.recur_active === 'boolean') {
    if (!t.recur_active && !t.recur_stopped_at && !legacyRecurring(t) && !t.recur_template_id)
      return {kind: 'none'};
    return t.recur_active
      ? {kind: 'active', rule: recurRule(t), nextAt: dateOnly(t.recur_next_at)}
      : {kind: 'stopped', stoppedAt: dateOnly(t.recur_stopped_at)};
  }
  return legacyRecurring(t) ? {kind: 'legacy'} : {kind: 'none'};
}
export function recurStoppedLocally(t: RecurFields, nowJstDate: string): RecurFields {
  return {
    ...t,
    recur_active: false,
    recur_state: 'stopped',
    recur_stopped_at: t.recur_stopped_at || nowJstDate,
    recur_next_at: null,
  };
}
function dateOnly(v: unknown): string | null {
  if (typeof v !== 'string') return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(v.trim());
  return m ? `${m[1]}-${m[2]}-${m[3]}` : null;
}
export function monthDay(ymd: string | null): string {
  if (!ymd) return '';
  const [, m, d] = ymd.split('-');
  return `${m}/${d}`;
}
export function recurRuleText(
  rule: RecurRule | null,
  t: (k: string, v?: Record<string, string | number>) => string,
): string {
  if (!rule) return '';
  if (rule.type !== 'weekly') return t(`task.repeatRule.${rule.type}`);
  const names = rule.days.map((d) => t(`teamAtt.weekday.${d}`));
  const days = names.join(names.every((n) => Array.from(n).length === 1) ? '' : ', ');
  return t('task.repeatRule.weekly', {days});
}
