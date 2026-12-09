import type {Task} from './model';
import type {PlanItem} from './plan';
export function planItemFromTask(tk: Task): PlanItem {
  const t = tk as any;
  const source =
    tk.plan_source === 'self' || tk.plan_source === 'assigned' ? tk.plan_source : undefined;
  return {
    id: tk.id,
    title: tk.message || '',
    description: tk.details,
    plan_kind: t.plan_kind,
    value_level: t.value_level,
    quadrant: t.quadrant,
    estimate_hours: tk.estimate_hours,
    deliverable_expected: tk.deliverable_expected,
    deliverable_type: t.deliverable_type,
    recurrence: t.recurrence,
    plan_date: tk.plan_date,
    plan_status: t.plan_status,
    attachments: t.attachments as PlanItem['attachments'],
    workbench_goal: tk.workbench_goal ?? null,
    workbench_task: tk.workbench_task ?? null,
    workbench_refs: tk.workbench_refs ?? null,
    source,
    owner: (tk.assignees || [])[0],
  };
}
