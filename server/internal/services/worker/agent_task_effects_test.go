package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestTaskAgentCommentNotificationKeepsMobileDestination(t *testing.T) {
	n := taskAgentFeedNotification("action-1", TaskRecord{ID: "task-1", Title: "客户回访"}, "alice", feedTaskComment, "资料已经补齐", []string{"manager"})
	if n.Push == nil || n.Push.Kind != "task-comment" || n.Push.URL != taskFeedURL("task-1") || n.Push.Data["task_id"] != "task-1" || !strings.Contains(n.Push.Body, "资料已经补齐") || n.DedupeKey != "action-1" {
		t.Fatalf("comment notification lost its mobile action: %+v", n)
	}
}

func TestAgentCommentMirrorRetriesBeforeSendAndPostsOnce(t *testing.T) {
	var gets, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			if gets.Add(1) == 1 {
				w.WriteHeader(503)
				w.Write([]byte(`{"error":"temporary unavailable"}`))
				return
			}
			w.Write([]byte(`{"posts":{}}`))
			return
		}
		posts.Add(1)
		var payload map[string]any
		json.NewDecoder(r.Body).Decode(&payload)
		if payload["root_id"] != "root-1" || payload["channel_id"] != "channel-1" {
			t.Errorf("wrong thread %+v", payload)
		}
		w.Write([]byte(`{"id":"post-1","channel_id":"channel-1"}`))
	}))
	defer server.Close()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Service{db: db, config: Config{MattermostAPIURL: server.URL, MattermostBotToken: "fixture-only"}}
	task := TaskRecord{ID: "task-1", Metadata: map[string]any{"source_channel_id": "channel-1", "source_post_id": "root-1"}}
	comment := map[string]any{"id": "comment-1", "author_username": "alice", "body": "资料已齐"}
	if err = s.mirrorAgentTaskCommentOnce(context.Background(), task, comment); err == nil || gets.Load() != 1 || posts.Load() != 0 {
		t.Fatalf("first GET failure: gets=%d posts=%d err=%v", gets.Load(), posts.Load(), err)
	}

	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	mock.ExpectExec("UPDATE task_comments.*sending").WithArgs("comment-1").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE task_comments.*to_jsonb").WithArgs("comment-1", "synced").WillReturnResult(sqlmock.NewResult(0, 1))
	if err = s.mirrorAgentTaskCommentOnce(context.Background(), task, comment); err != nil {
		t.Fatal(err)
	}
	mock.ExpectExec("UPDATE task_comments.*sending").WithArgs("comment-1").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT COALESCE").WithArgs("comment-1").WillReturnRows(sqlmock.NewRows([]string{"state"}).AddRow("synced"))
	if err = s.mirrorAgentTaskCommentOnce(context.Background(), task, comment); err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 1 {
		t.Fatalf("posts=%d", posts.Load())
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentCommentMirrorDoesNotRepeatUncertainPost(t *testing.T) {
	for _, response := range []struct {
		name string
		code int
		body string
	}{
		{"server_error", 503, `{}`},
		{"missing_receipt", 200, `{}`},
		{"wrong_destination", 200, `{"id":"post-1","channel_id":"different-channel"}`},
	} {
		t.Run(response.name, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodGet {
					w.Write([]byte(`{"posts":{}}`))
					return
				}
				posts.Add(1)
				w.WriteHeader(response.code)
				w.Write([]byte(response.body))
			}))
			defer server.Close()
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			s := &Service{db: db, config: Config{MattermostAPIURL: server.URL, MattermostBotToken: "fixture-only"}}
			task := TaskRecord{ID: "task-1", Metadata: map[string]any{"source_channel_id": "channel-1", "source_post_id": "root-1"}}
			comment := map[string]any{"id": "comment-1", "author_username": "alice", "body": "test"}
			mock.ExpectExec("UPDATE task_comments.*sending").WithArgs("comment-1").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE task_comments.*to_jsonb").WithArgs("comment-1", "needs_review").WillReturnResult(sqlmock.NewResult(0, 1))
			if err = s.mirrorAgentTaskCommentOnce(context.Background(), task, comment); err == nil {
				t.Fatal("uncertain send reported success")
			}
			mock.ExpectExec("UPDATE task_comments.*sending").WithArgs("comment-1").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT COALESCE").WithArgs("comment-1").WillReturnRows(sqlmock.NewRows([]string{"state"}).AddRow("needs_review"))
			if err = s.mirrorAgentTaskCommentOnce(context.Background(), task, comment); err == nil {
				t.Fatal("uncertain replay reported success")
			}
			if posts.Load() != 1 {
				t.Fatalf("uncertain message sent %d times", posts.Load())
			}
			if err = mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type failingDeleteReminderStore struct{ TaskVoiceReminderStore }

func (failingDeleteReminderStore) CancelPending(context.Context, string, string, string) error {
	return errors.New("synthetic storage failure")
}

func TestTaskAgentDeleteCancelsOnlyItsPendingRemindersAndRetriesFailure(t *testing.T) {
	hash := strings.Repeat("a", 64)
	job := taskEffectJob{ID: "task-agent:" + hash, TaskID: "deleted-task", EventType: "TASK_AGENT_ACTION:" + hash, Payload: map[string]any{"action_hash": hash, "actor": "alice", "action": "delete", "task": TaskRecord{ID: "deleted-task"}}}
	store := newMemoryTaskVoiceReminderStore()
	store.rows = map[string]TaskVoiceReminder{
		"due":   {ID: "due", TaskID: "deleted-task", TriggerType: voiceTriggerDueSoon, Status: "queued"},
		"boss":  {ID: "boss", TaskID: "deleted-task", TriggerType: voiceTriggerBossAssigned, Status: "claimed"},
		"done":  {ID: "done", TaskID: "deleted-task", TriggerType: voiceTriggerDueSoon, Status: "acknowledged"},
		"other": {ID: "other", TaskID: "other-task", TriggerType: voiceTriggerDueSoon, Status: "queued"},
	}
	s := &Service{voiceReminders: store}
	for i := 0; i < 2; i++ {
		if err := s.executeTaskAgentEffect(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"due": "cancelled", "boss": "cancelled", "done": "acknowledged", "other": "queued"} {
		if store.rows[id].Status != want {
			t.Fatalf("%s=%s want=%s", id, store.rows[id].Status, want)
		}
	}
	s.voiceReminders = failingDeleteReminderStore{}
	if err := s.executeTaskAgentEffect(context.Background(), job); err == nil {
		t.Fatal("delete cancellation storage error was swallowed")
	}
}

func TestClearedDeadlineCancelsStaleReminderAcrossRetriesAndScheduler(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	service := taskVoiceTestService(t, Config{TaskVoiceEnabled: true, DueSoonCallEnabled: true})
	current := TaskRecord{ID: "clear-due", Title: "核对合同", Status: "open", Creator: "alice", Assignee: "alice", Metadata: map[string]any{"assignees": []string{"alice"}, "plan_kind": "execute", "plan_status": "approved"}}
	if _, err := service.tasks.Create(ctx, current); err != nil {
		t.Fatal(err)
	}
	reminders := service.voiceReminders.(*memoryTaskVoiceReminderStore)
	reminders.rows = map[string]TaskVoiceReminder{
		"stale": {ID: "stale", TaskID: current.ID, Target: "alice", TriggerType: voiceTriggerDueSoon, Status: "claimed", ScheduledAt: now},
		"other": {ID: "other", TaskID: "other-task", Target: "alice", TriggerType: voiceTriggerDueSoon, Status: "queued", ScheduledAt: now.Add(time.Hour)},
	}
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service.db = db
	service.feed = NewSQLNotificationFeedStore(db)
	hash := strings.Repeat("b", 64)

	stale := current
	stale.DueAt = now.Add(time.Minute).Format(time.RFC3339)
	job := taskEffectJob{ID: "task-agent:" + hash, TaskID: current.ID, EventType: "TASK_AGENT_ACTION:" + hash, Payload: map[string]any{"action_hash": hash, "actor": "alice", "action": "edit", "due_changed": true, "task": stale}}
	for i := 0; i < 2; i++ {
		if err := service.executeTaskAgentEffect(ctx, job); err != nil {
			t.Fatal(err)
		}
		if err := service.runTaskVoiceSchedulerOnce(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	if reminders.rows["stale"].Status != "cancelled" || reminders.rows["other"].Status != "queued" || len(reminders.rows) != 2 {
		t.Fatalf("stale reminder resurrected or unrelated changed: %+v", reminders.rows)
	}
	if err = mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
