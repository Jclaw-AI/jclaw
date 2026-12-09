export type Task = {
  id: string;
  message: string;
  details?: string;
  status?: string;
  assignees?: string[];
  created_by?: string;
  created_at?: string;
  due_at?: string;
  plan_date?: string;
  estimate_hours?: number;
  source_type?: string;
  pool_status?: string;
  department?: string;
  priority?: string;
  repeat_rule?: string;
  slot_start?: string;
  slot_end?: string;
  display_slot_label?: string;
  generated_by?: string;
  planner_generated_at?: string;
  progress_state?: 'normal' | 'delayed' | 'blocked';
};
export type TasksResponse = {
  total: number;
  open: number;
  done: number;
  tasks: Task[];
};
export type TaskVoiceReminder = {
  id: string;
  task_id: string;
  target_username: string;
  trigger_type: 'boss_assigned' | 'due_soon';
  scheduled_at: string;
  status:
    | 'queued'
    | 'claimed'
    | 'ringing'
    | 'answered'
    | 'acknowledged'
    | 'no_answer'
    | 'failed'
    | 'unreachable'
    | 'exhausted'
    | 'cancelled';
  attempt: number;
  call_session_id?: string;
  outcome?:
    | 'acknowledged'
    | 'in_progress'
    | 'deferred'
    | 'extension'
    | 'completed_claim'
    | 'declined'
    | 'no_response';
  summary?: string;
  last_error?: string;
  acknowledged_at?: string;
  created_at: string;
  updated_at: string;
};
export type TaskVoiceRemindersResponse = {
  reminders: TaskVoiceReminder[];
  total: number;
};
export type PublishTaskInput = {
  message: string;
  details?: string;
  assignees: string[];
  due_at?: string;
  plan_date?: string;
  estimate_hours?: number;
  department?: string;
  estimated_hours?: number;
  parent_id?: string;
  note?: string;
  attachments?: FileAttachment[];
  priority?: string;
  repeat_rule?: 'daily' | 'weekdays';
};
export type SummaryTaskCreateInput = {
  summary_item_id: string;
  destination: 'assigned' | 'self' | 'pool';
  assignee?: string;
  plan_date?: string;
  due_at?: string;
  estimate_hours?: number;
  priority?: string;
  parent_id?: string;
  title: string;
  details?: string;
  idempotency_key: string;
  department?: string;
};
export type FileAttachment = {
  file_id: string;
  name: string;
  mime: string;
  url: string;
};
export type ReminderInput = {
  content: string;
  when_iso?: string;
  target?: string;
  repeat?: 'none' | 'daily' | 'weekly';
  attachments?: FileAttachment[];
};
