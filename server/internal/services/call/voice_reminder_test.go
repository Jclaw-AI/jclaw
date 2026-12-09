package call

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

func TestEstimateSpeechDuration(t *testing.T) {
	cases := []struct {
		chars int
		want  time.Duration
	}{
		{0, 24 * time.Second},
		{-5, 24 * time.Second},
		{4, 8 * time.Second},
		{40, 14 * time.Second},
		{400, 70 * time.Second},
	}
	for _, c := range cases {
		if got := estimateSpeechDuration(c.chars); got != c.want {
			t.Errorf("estimateSpeechDuration(%d) = %v, want %v", c.chars, got, c.want)
		}
	}
}

func TestVoiceReminderScript(t *testing.T) {
	withTitle := voiceReminderScript("整理周报")
	if !strings.Contains(withTitle, "JClaw 自动任务提醒") {
		t.Errorf("fallback must announce it is an automated reminder: %q", withTitle)
	}
	if !strings.Contains(withTitle, "整理周报") {
		t.Errorf("fallback must mention the task title: %q", withTitle)
	}

	empty := voiceReminderScript("   ")
	if strings.TrimSpace(empty) == "" || !strings.Contains(empty, "JClaw 自动任务提醒") {
		t.Errorf("empty-title fallback should still be a valid script: %q", empty)
	}
}

func TestVoiceReminderChannelIDSeparatesAttempts(t *testing.T) {
	one := voiceReminderChannelID("task-1", "alice", "reminder-1", 1)
	two := voiceReminderChannelID("task-1", "alice", "reminder-1", 2)
	other := voiceReminderChannelID("task-1", "alice", "reminder-2", 1)
	if one == two || one == other || two == other {
		t.Fatalf("voice reminder rooms must be unique: %q %q %q", one, two, other)
	}
}

func TestReportVoiceReminderInviteResultIncludesReminderContext(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := &Service{config: Config{
		WorkerURL: srv.URL, InternalEventToken: "token",
		CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json"),
	}}
	_, err := svc.upsertRecordingSession(RecordingSession{
		SessionID: "session-1", Mode: "voice-reminder", Status: "ringing", RoomName: "room-1",
		CallSessionID: "call-1", TaskID: "task-1", ReminderID: "reminder-1",
		TriggerType: "due_soon", ReminderAttempt: 1, InvitedUsernames: []string{"alice"},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.reportVoiceReminderInviteResult(context.Background(), CallInvite{CallSessionID: "call-1", Room: "room-1"}, "no_response")
	if got["task_id"] != "task-1" || got["reminder_id"] != "reminder-1" || got["trigger_type"] != "due_soon" || got["outcome"] != "no_response" {
		t.Fatalf("callback payload=%#v", got)
	}
}
