package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func taskVoiceTestService(t *testing.T, config Config) *Service {
	t.Helper()
	if config.TasksFile == "" {
		config.TasksFile = filepath.Join(t.TempDir(), "tasks.json")
	}
	if config.DueSoonCallBefore == 0 {
		config.DueSoonCallBefore = 5 * time.Minute
	}
	if config.DueSoonRetryBefore == 0 {
		config.DueSoonRetryBefore = 3 * time.Minute
	}
	if config.VoiceCoalesceWindow == 0 {
		config.VoiceCoalesceWindow = 30 * time.Minute
	}
	if config.VoiceSchedulerInterval == 0 {
		config.VoiceSchedulerInterval = 10 * time.Second
	}
	return &Service{config: config, tasks: NewFileTaskStore(config.TasksFile), voiceReminders: newMemoryTaskVoiceReminderStore()}
}

func TestStampTaskCreatorAuthorityUsesExactBossRoles(t *testing.T) {
	svc := taskVoiceTestService(t, Config{})
	boss := svc.stampTaskCreatorAuthority(context.Background(), TaskRecord{Creator: "aki"}, "member,boss")
	if got := stringFromAny(boss.Metadata["creator_authority"]); got != "boss" {
		t.Fatalf("boss authority = %q", got)
	}
	admin := svc.stampTaskCreatorAuthority(context.Background(), TaskRecord{Creator: "admin"}, "system_admin")
	if got := stringFromAny(admin.Metadata["creator_authority"]); got != "normal" {
		t.Fatalf("system_admin authority = %q, want normal", got)
	}
	spoofed := svc.stampTaskCreatorAuthority(context.Background(), TaskRecord{
		Creator: "member", Metadata: map[string]any{"creator_authority": "boss"},
	}, "member")
	if got := stringFromAny(spoofed.Metadata["creator_authority"]); got != "normal" {
		t.Fatalf("request-supplied creator authority was trusted: %q", got)
	}
}

func TestCreateTaskWithVoiceRemindersLooksUpBossCreatorAuthority(t *testing.T) {
	db := newWorkerAuthzTestDB(t)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u-aki', 'aki', 'active'), ('u-tanaka', 'tanaka', 'active')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r-boss', 'boss')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u-aki', 'r-boss')`)

	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true})
	svc.db = db
	created, err := svc.createTaskWithVoiceReminders(context.Background(), TaskRecord{
		ID: "task-boss-db-lookup", Title: "社长分派", Status: "open", Creator: "aki", Assignee: "tanaka",
		Metadata: map[string]any{"assignees": []string{"tanaka"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := stringFromAny(created.Metadata["creator_authority"]); got != "boss" {
		t.Fatalf("creator_authority = %q, want boss; task=%#v", got, created)
	}
	rows, err := svc.voiceReminders.ListTask(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("voice reminders=%#v, want none: 社长派单不再自动打电话,只在社长要求时打", rows)
	}
}

func TestTaskVoiceClaimStaleBefore(t *testing.T) {
	now := time.Date(2026, time.July, 14, 1, 2, 3, 0, time.UTC)
	want := time.Date(2026, time.July, 14, 1, 0, 3, 0, time.UTC)
	if got := taskVoiceClaimStaleBefore(now); !got.Equal(want) {
		t.Fatalf("taskVoiceClaimStaleBefore() = %s, want %s", got, want)
	}
}

func TestParseWorkerTimeAcceptsPostgresTimestamptzText(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "UTC hour offset", value: "2026-07-14 07:03:00+00", want: "2026-07-14T07:03:00Z"},
		{name: "fractional seconds", value: "2026-07-14 07:03:00.123456+00", want: "2026-07-14T07:03:00.123456Z"},
		{name: "compact minute offset", value: "2026-07-14 12:33:00+0530", want: "2026-07-14T07:03:00Z"},
		{name: "colon minute offset", value: "2026-07-14 16:03:00+09:00", want: "2026-07-14T07:03:00Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseWorkerTime(tt.value)
			if !ok {
				t.Fatalf("parseWorkerTime(%q) failed", tt.value)
			}
			want, err := time.Parse(time.RFC3339Nano, tt.want)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(want) {
				t.Fatalf("parseWorkerTime(%q) = %s, want %s", tt.value, got, want)
			}
		})
	}
}

func TestBossTaskCreateCallsOnlyWhenBossRequests(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile: filepath.Join(dir, "tasks.json"), PushDevicesFile: filepath.Join(dir, "push.json"),
		RemindersFile: filepath.Join(dir, "reminders.json"), PreferencesFile: filepath.Join(dir, "prefs.json"),
		SessionSecret: "test-secret", TaskVoiceEnabled: true,
		DueSoonCallBefore: 5 * time.Minute, DueSoonRetryBefore: 3 * time.Minute, VoiceCoalesceWindow: 30 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"社长任务","assignees":["alice","bob"]}`))
	addWorkerWebSession(t, req, "aki", "boss")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", res.Code, res.Body.String())
	}
	var body struct {
		Task TaskRecord `json:"task"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.voiceReminders.ListTask(context.Background(), body.Task.ID)
	if err != nil || len(rows) != 0 {
		t.Fatalf("voice reminders after create=%#v err=%v, want none until boss requests", rows, err)
	}
	remindReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+body.Task.ID+"/phone-remind", strings.NewReader(`{"request_key":"k1"}`))
	addWorkerWebSession(t, remindReq, "aki", "boss")
	remindRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(remindRes, remindReq)
	if remindRes.Code != http.StatusOK {
		t.Fatalf("phone-remind status=%d body=%s", remindRes.Code, remindRes.Body.String())
	}
	rows, err = svc.voiceReminders.ListTask(context.Background(), body.Task.ID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("voice reminders after request=%#v err=%v, want one per assignee", rows, err)
	}
	allowedReq := httptest.NewRequest(http.MethodGet, "/api/tasks/"+body.Task.ID+"/voice-reminders", nil)
	addWorkerWebSession(t, allowedReq, "alice", "member")
	allowedRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(allowedRes, allowedReq)
	if allowedRes.Code != http.StatusOK {
		t.Fatalf("assignee voice history status=%d body=%s", allowedRes.Code, allowedRes.Body.String())
	}
	deniedReq := httptest.NewRequest(http.MethodGet, "/api/tasks/"+body.Task.ID+"/voice-reminders", nil)
	addWorkerWebSession(t, deniedReq, "charlie", "member")
	deniedRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(deniedRes, deniedReq)
	if deniedRes.Code != http.StatusForbidden {
		t.Fatalf("unrelated viewer status=%d body=%s", deniedRes.Code, deniedRes.Body.String())
	}
}

func TestBossPlanInsertDoesNotAutoCall(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		TasksFile: filepath.Join(dir, "tasks.json"), PushDevicesFile: filepath.Join(dir, "push.json"),
		RemindersFile: filepath.Join(dir, "reminders.json"), PreferencesFile: filepath.Join(dir, "prefs.json"),
		SessionSecret: "test-secret", TaskVoiceEnabled: true,
		DueSoonCallBefore: 5 * time.Minute, DueSoonRetryBefore: 3 * time.Minute, VoiceCoalesceWindow: 30 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/plan/insert", strings.NewReader(`{
		"title":"社长插单",
		"target_user":"tanaka",
		"week_of":"2026-07-13",
		"plan_date":"2026-07-17",
		"deliverable_expected":"完成"
	}`))
	addWorkerWebSession(t, req, "aki", "boss")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("plan insert status=%d body=%s", res.Code, res.Body.String())
	}
	var body struct {
		Item map[string]any `json:"item"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	taskID := stringFromAny(body.Item["id"])
	if taskID == "" {
		t.Fatalf("missing inserted task id in body=%s", res.Body.String())
	}
	created, ok, err := svc.tasks.Get(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("inserted task %s was not persisted", taskID)
	}
	if got := stringFromAny(created.Metadata["creator_authority"]); got != "boss" {
		t.Fatalf("persisted creator_authority = %q, want boss; task=%#v", got, created)
	}
	rows, err := svc.voiceReminders.ListTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("voice reminders=%#v, want none: 社长插单不再自动打电话", rows)
	}
}

func TestVoiceCallResultRejectsReminderTaskMismatch(t *testing.T) {
	svc := taskVoiceTestService(t, Config{InternalEventToken: "token"})
	_, err := svc.tasks.Create(context.Background(), TaskRecord{ID: "task-1", Title: "Task", Status: "open", Metadata: map[string]any{"assignees": []string{"alice"}}})
	if err != nil {
		t.Fatal(err)
	}
	reminder, _, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{
		TaskID: "task-other", Target: "alice", TriggerType: voiceTriggerBossAssigned, ScheduleKey: "assignment",
		ScheduledAt: time.Now().UTC(), Status: "ringing", Attempt: 1, DedupeKey: "mismatch",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/internal/voice-call-result", strings.NewReader(`{"task_id":"task-1","reminder_id":"`+reminder.ID+`","target_username":"alice","outcome":"acknowledged"}`))
	req.Header.Set("Authorization", "Bearer token")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusConflict {
		t.Fatalf("mismatch status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestVoiceCallResultIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	svc := taskVoiceTestService(t, Config{
		TasksFile: filepath.Join(dir, "tasks.json"), TaskCommentsFile: filepath.Join(dir, "comments.jsonl"),
		InternalEventToken: "token", TaskVoiceEnabled: true,
	})
	_, err := svc.tasks.Create(context.Background(), TaskRecord{
		ID: "task-1", Title: "Task", Status: "open", Creator: "aki",
		Metadata: map[string]any{"assignees": []string{"alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	reminder, _, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{
		TaskID: "task-1", Target: "alice", TriggerType: voiceTriggerBossAssigned, ScheduleKey: "assignment",
		ScheduledAt: time.Now().UTC(), Status: "ringing", Attempt: 1, CallSessionID: "call-1", DedupeKey: "idempotent",
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"task_id":"task-1","reminder_id":"` + reminder.ID + `","call_session_id":"call-1","target_username":"alice","outcome":"no_response"}`
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/internal/voice-call-result", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer token")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
			t.Fatalf("callback %d status=%d body=%s", i+1, res.Code, res.Body.String())
		}
	}
	comments, err := svc.readTaskCommentsSnapshot("task-1")
	if err != nil || len(comments) != 1 {
		t.Fatalf("comments=%#v err=%v, want one result comment", comments, err)
	}
	rows, err := svc.voiceReminders.ListTask(context.Background(), "task-1")
	if err != nil || len(rows) != 2 {
		t.Fatalf("reminders=%#v err=%v, want original plus one retry", rows, err)
	}
}

func TestScheduleTaskVoiceRemindersUsesFiveMinuteWindowOnlyForPlanItems(t *testing.T) {
	now := time.Date(2026, 7, 14, 3, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true, DueSoonCallEnabled: true})
	task := TaskRecord{
		ID: "task-boss", Title: "确认合同", Status: "open", Creator: "aki", CreatedAt: now,
		DueAt:    now.Add(10 * time.Minute).Format(time.RFC3339),
		Metadata: map[string]any{"creator_authority": "boss", "assignees": []string{"alice", "bob"}},
	}
	if err := svc.scheduleTaskVoiceReminders(context.Background(), task, now); err != nil {
		t.Fatal(err)
	}
	rows, _ := svc.voiceReminders.ListTask(context.Background(), task.ID)
	if len(rows) != 0 {
		t.Fatalf("boss non-plan task reminders=%#v, want none (只在社长要求时打)", rows)
	}

	normal := TaskRecord{
		ID: "task-plan", Title: "提交报告", Status: "in_progress", Creator: "manager",
		CreatedAt: now, DueAt: now.Add(20 * time.Minute).Format("2006-01-02 15:04:05-07"),
		Metadata: map[string]any{"creator_authority": "normal", "assignees": []string{"alice"}, "plan_kind": "execute", "plan_status": "approved"},
	}
	if err := svc.scheduleTaskVoiceReminders(context.Background(), normal, now); err != nil {
		t.Fatal(err)
	}
	rows, _ = svc.voiceReminders.ListTask(context.Background(), normal.ID)
	if len(rows) != 1 || rows[0].TriggerType != voiceTriggerDueSoon || !rows[0].ScheduledAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("normal due reminder=%#v", rows)
	}

	legacy := TaskRecord{
		ID: "task-legacy", Title: "普通临期任务", Status: "open", Creator: "manager",
		CreatedAt: now, DueAt: now.Add(20 * time.Minute).Format(time.RFC3339),
		Metadata: map[string]any{"creator_authority": "normal", "assignees": []string{"alice"}},
	}
	if err := svc.scheduleTaskVoiceReminders(context.Background(), legacy, now); err != nil {
		t.Fatal(err)
	}
	rows, _ = svc.voiceReminders.ListTask(context.Background(), legacy.ID)
	if len(rows) != 0 {
		t.Fatalf("legacy due reminder=%#v, want none", rows)
	}
}

func TestDueSoonVoiceCallDisabledByDefault(t *testing.T) {
	now := time.Date(2026, 7, 14, 3, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true})
	bossTask := TaskRecord{
		ID: "task-boss-only", Title: "社长派单", Status: "open", Creator: "aki", CreatedAt: now,
		DueAt:    now.Add(20 * time.Minute).Format(time.RFC3339),
		Metadata: map[string]any{"creator_authority": "boss", "assignees": []string{"alice"}},
	}
	if err := svc.scheduleTaskVoiceReminders(context.Background(), bossTask, now); err != nil {
		t.Fatal(err)
	}
	rows, _ := svc.voiceReminders.ListTask(context.Background(), bossTask.ID)
	if len(rows) != 0 {
		t.Fatalf("boss reminders=%#v, want none", rows)
	}

	normalTask := TaskRecord{
		ID: "task-normal-no-due-call", Title: "普通临期任务", Status: "open", Creator: "manager",
		DueAt:    now.Add(20 * time.Minute).Format(time.RFC3339),
		Metadata: map[string]any{"creator_authority": "normal", "assignees": []string{"alice"}},
	}
	if err := svc.scheduleTaskVoiceReminders(context.Background(), normalTask, now); err != nil {
		t.Fatal(err)
	}
	rows, _ = svc.voiceReminders.ListTask(context.Background(), normalTask.ID)
	if len(rows) != 0 {
		t.Fatalf("due_soon reminders=%#v, want none when due soon calls are disabled", rows)
	}
}

func TestTaskVoiceSchedulerCancelsQueuedDueSoonWhenDisabled(t *testing.T) {
	now := time.Date(2026, 7, 14, 3, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true})
	_, err := svc.tasks.Create(context.Background(), TaskRecord{
		ID: "task-due-disabled", Title: "普通临期任务", Status: "open", Creator: "manager",
		DueAt:    now.Add(5 * time.Minute).Format(time.RFC3339),
		Metadata: map[string]any{"assignees": []string{"alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{
		TaskID: "task-due-disabled", Target: "alice", TriggerType: voiceTriggerDueSoon,
		ScheduleKey: now.Add(5 * time.Minute).Format(time.RFC3339), ScheduledAt: now,
		Status: "queued", Attempt: 1, DedupeKey: "task-due-disabled:alice:due_soon:due-key:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.runTaskVoiceSchedulerOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	got, ok, err := svc.voiceReminders.Get(context.Background(), created.ID)
	if err != nil || !ok {
		t.Fatalf("get reminder ok=%v err=%v", ok, err)
	}
	if got.Status != "cancelled" || got.LastError != "due_soon_voice_disabled" {
		t.Fatalf("due_soon reminder after scheduler=%#v, want cancelled due_soon_voice_disabled", got)
	}
}

func TestTaskVoiceSchedulerCancelsQueuedDueSoonForNonPlanTask(t *testing.T) {
	now := time.Date(2026, 7, 14, 3, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true, DueSoonCallEnabled: true})
	_, err := svc.tasks.Create(context.Background(), TaskRecord{
		ID: "task-legacy-due", Title: "普通临期任务", Status: "open", Creator: "manager",
		DueAt:    now.Add(5 * time.Minute).Format(time.RFC3339),
		Metadata: map[string]any{"assignees": []string{"alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{
		TaskID: "task-legacy-due", Target: "alice", TriggerType: voiceTriggerDueSoon,
		ScheduleKey: now.Add(5 * time.Minute).Format(time.RFC3339),
		ScheduledAt: now, Status: "queued", Attempt: 1, DedupeKey: "legacy-due",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.runTaskVoiceSchedulerOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	got, ok, err := svc.voiceReminders.Get(context.Background(), created.ID)
	if err != nil || !ok {
		t.Fatalf("get reminder ok=%v err=%v", ok, err)
	}
	if got.Status != "cancelled" || got.LastError != "not_plan_item" {
		t.Fatalf("due_soon reminder after scheduler=%#v, want cancelled not_plan_item", got)
	}
}

func TestReconcileDoesNotRequeueAllowlistCancelledBossCall(t *testing.T) {
	now := time.Date(2026, 7, 16, 3, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{
		TaskVoiceEnabled:       true,
		VoiceEscalateAllowlist: "sunqinxue",
	})
	task := TaskRecord{
		ID: "task-allowlist", Title: "社长派单", Status: "open", Creator: "aki", CreatedAt: now.Add(-time.Hour),
		Metadata: map[string]any{"creator_authority": "boss", "assignees": []string{"lisi"}},
	}
	if _, err := svc.tasks.Create(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if err := svc.createTaskVoiceReminder(context.Background(), task.ID, "lisi", voiceTriggerBossAssigned, phoneReminderScheduleKeyPrefix+"k1", now, 1); err != nil {
		t.Fatal(err)
	}
	if err := svc.runTaskVoiceSchedulerOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.voiceReminders.ListTask(context.Background(), task.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("reminders after allowlist cancel=%#v err=%v", rows, err)
	}
	if rows[0].Status != "cancelled" || rows[0].LastError != taskVoiceCancelTargetNotAllowlisted {
		t.Fatalf("reminder after allowlist cancel=%#v", rows[0])
	}

	svc.config.VoiceEscalateAllowlist = ""
	if err := svc.reconcileTaskVoiceReminders(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	rows, err = svc.voiceReminders.ListTask(context.Background(), task.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("reminders after reconcile=%#v err=%v", rows, err)
	}
	if rows[0].Status != "cancelled" || rows[0].LastError != taskVoiceCancelTargetNotAllowlisted {
		t.Fatalf("allowlist-cancelled reminder was requeued after allowlist opened: %#v", rows[0])
	}
}

func TestAllowlistCancelledDueSoonReminderCanRequeue(t *testing.T) {
	now := time.Date(2026, 7, 16, 4, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true})
	created, _, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{
		TaskID: "task-due", Target: "lisi", TriggerType: voiceTriggerDueSoon, ScheduleKey: "due-key",
		ScheduledAt: now, Status: "queued", Attempt: 1, DedupeKey: "task-due:lisi:due_soon:due-key:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.voiceReminders.Mark(context.Background(), created.ID, "cancelled", "", "", "", taskVoiceCancelTargetNotAllowlisted); err != nil {
		t.Fatal(err)
	}
	requeued, inserted, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{
		TaskID: "task-due", Target: "lisi", TriggerType: voiceTriggerDueSoon, ScheduleKey: "due-key",
		ScheduledAt: now.Add(time.Minute), Status: "queued", Attempt: 1, DedupeKey: "task-due:lisi:due_soon:due-key:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if inserted {
		t.Fatalf("duplicate due reminder inserted a new row: %#v", requeued)
	}
	if requeued.Status != "queued" || requeued.LastError != "" || !requeued.ScheduledAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("due_soon allowlist-cancelled reminder did not requeue: %#v", requeued)
	}
}

func TestTaskPatchDueAndAssigneesCancelsRemovedTargetCalls(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	svc := taskVoiceTestService(t, Config{
		SessionSecret: "test-secret", TaskVoiceEnabled: true, DueSoonCallEnabled: true,
	})
	createReq := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"确认合同","due_at":"`+now.Add(time.Hour).Format(time.RFC3339)+`","assignees":["alice","bob"]}`))
	addWorkerWebSession(t, createReq, "aki", "boss")
	createRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(createRes, createReq)
	if createRes.Code != http.StatusCreated || !strings.Contains(createRes.Body.String(), `"ok":true`) {
		t.Fatalf("create status=%d body=%s", createRes.Code, createRes.Body.String())
	}
	var created struct {
		Task TaskRecord `json:"task"`
	}
	if err := json.Unmarshal(createRes.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	task := created.Task

	newDue := now.Add(2 * time.Hour).Format(time.RFC3339)
	req := httptest.NewRequest(http.MethodPatch, "/api/tasks/"+task.ID,
		strings.NewReader(`{"due_at":"`+newDue+`","assignees":["bob","charlie"]}`))
	addWorkerWebSession(t, req, "aki", "boss")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("patch status=%d body=%s", res.Code, res.Body.String())
	}
	var patched struct {
		Task map[string]any `json:"task"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if got := stringFromAny(patched.Task["due_at"]); got != newDue {
		t.Fatalf("patched due_at=%q, want %q; body=%s", got, newDue, res.Body.String())
	}
	if got := normalizeWorkerUsernames(anyStrings(patched.Task["assignees"])); strings.Join(got, ",") != "bob,charlie" {
		t.Fatalf("patched assignees=%v, want [bob charlie]; body=%s", got, res.Body.String())
	}

	rows, err := svc.voiceReminders.ListTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	active := []TaskVoiceReminder{}
	activeByTrigger := map[string]int{}
	for _, row := range rows {
		if row.Status == "queued" || row.Status == "claimed" {
			active = append(active, row)
			activeByTrigger[row.TriggerType]++
			if row.Target == "alice" {
				t.Fatalf("removed target still has a pending call: %#v", row)
			}
		}
	}
	if len(active) != 2 || activeByTrigger[voiceTriggerBossAssigned] != 0 || activeByTrigger[voiceTriggerDueSoon] != 2 {
		t.Fatalf("active reminders=%#v, want only due-soon calls for bob and charlie; all rows=%#v", active, rows)
	}
}

func TestDueSoonRetryRunsAtThreeMinutesBeforeDeadline(t *testing.T) {
	now := time.Date(2026, 7, 14, 3, 0, 0, 0, time.UTC)
	dueAt := now.Add(5 * time.Minute)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true, DueSoonCallEnabled: true})
	reminder := TaskVoiceReminder{ID: "reminder-1", TaskID: "task-1", Target: "alice", TriggerType: voiceTriggerDueSoon, ScheduleKey: dueAt.Format(time.RFC3339), Attempt: 1}
	if err := svc.scheduleTaskVoiceRetry(context.Background(), reminder, map[string]any{
		"due_at": dueAt.Format(time.RFC3339), "plan_kind": "execute", "plan_status": "approved",
	}, now); err != nil {
		t.Fatal(err)
	}
	rows, _ := svc.voiceReminders.ListTask(context.Background(), "task-1")
	if len(rows) != 1 || rows[0].Attempt != 2 || !rows[0].ScheduledAt.Equal(dueAt.Add(-3*time.Minute)) {
		t.Fatalf("retry=%#v", rows)
	}
}

func TestTaskVoiceSchedulerDialsWithReminderContext(t *testing.T) {
	var payload map[string]any
	callServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&payload)
		writeJSON(w, http.StatusOK, map[string]any{"call_session_id": "call-123"})
	}))
	defer callServer.Close()

	now := time.Date(2026, 7, 14, 3, 0, 0, 0, time.UTC)
	svc := taskVoiceTestService(t, Config{TaskVoiceEnabled: true, CallServiceURL: callServer.URL, VoiceQuietStart: "22:00", VoiceQuietEnd: "10:00"})
	_, err := svc.tasks.Create(context.Background(), TaskRecord{ID: "task-1", Title: "准备资料", Status: "open", Creator: "aki", Metadata: map[string]any{"assignees": []string{"alice"}}, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := svc.voiceReminders.Create(context.Background(), TaskVoiceReminder{TaskID: "task-1", Target: "alice", TriggerType: voiceTriggerBossAssigned, ScheduleKey: "assignment", ScheduledAt: now, Status: "queued", Attempt: 1, DedupeKey: "dial-test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.runTaskVoiceSchedulerOnce(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	got, ok, _ := svc.voiceReminders.Get(context.Background(), created.ID)
	if !ok || got.Status != "ringing" || got.CallSessionID != "call-123" {
		t.Fatalf("reminder after dial=%#v", got)
	}
	if payload["reminder_id"] != created.ID || payload["trigger_type"] != voiceTriggerBossAssigned || payload["attempt"] != float64(1) {
		t.Fatalf("dial payload=%#v", payload)
	}
}

func TestNextVoiceAllowedTimeDefersToNineShanghai(t *testing.T) {
	svc := taskVoiceTestService(t, Config{VoiceQuietStart: "22:00", VoiceQuietEnd: "10:00"})
	now := time.Date(2026, 7, 14, 14, 30, 0, 0, time.UTC)
	next, quiet := svc.nextVoiceAllowedTime(now)
	want := time.Date(2026, 7, 15, 1, 0, 0, 0, time.UTC)
	if !quiet || !next.Equal(want) {
		t.Fatalf("next=%s quiet=%v want=%s", next, quiet, want)
	}
}

func TestNextVoiceAllowedTimeInvalidConfigFailsClosed(t *testing.T) {
	svc := taskVoiceTestService(t, Config{
		VoiceQuietStart: "bad", VoiceQuietEnd: "10:00", VoiceSchedulerInterval: 10 * time.Second,
	})
	now := time.Date(2026, 7, 14, 4, 0, 0, 0, time.UTC)
	next, quiet := svc.nextVoiceAllowedTime(now)
	if !quiet || !next.Equal(now.Add(10*time.Second)) {
		t.Fatalf("next=%s quiet=%v, want fail-closed retry at %s", next, quiet, now.Add(10*time.Second))
	}
}
