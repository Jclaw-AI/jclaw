package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func phoneRemindTestService(t *testing.T, config Config) *Service {
	t.Helper()
	config.SessionSecret = "test-secret"
	if config.VoiceQuietStart == "" {
		config.VoiceQuietStart, config.VoiceQuietEnd = "19:00", "10:00"
	}
	return taskVoiceTestService(t, config)
}

func postPhoneRemind(t *testing.T, svc *Service, taskID, user, roles, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/phone-remind", strings.NewReader(body))
	addWorkerWebSession(t, req, user, roles)
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	out := map[string]any{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	return res, out
}

func seedPhoneRemindTask(t *testing.T, svc *Service, id, status string, assignees ...string) {
	t.Helper()
	if _, err := svc.tasks.Create(context.Background(), TaskRecord{
		ID: id, Title: "确认合同", Status: status, Creator: "aki",
		Metadata: map[string]any{"assignees": assignees},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPhoneRemindRejectsNonBoss(t *testing.T) {
	svc := phoneRemindTestService(t, Config{TaskVoiceEnabled: true})
	seedPhoneRemindTask(t, svc, "task-1", "open", "alice")
	res, _ := postPhoneRemind(t, svc, "task-1", "alice", "member", `{}`)
	if res.Code != http.StatusForbidden {
		t.Fatalf("non-boss status=%d body=%s", res.Code, res.Body.String())
	}
	rows, _ := svc.voiceReminders.ListTask(context.Background(), "task-1")
	if len(rows) != 0 {
		t.Fatalf("non-boss request scheduled calls: %#v", rows)
	}
}

func TestPhoneRemindReportsMasterSwitchOff(t *testing.T) {
	svc := phoneRemindTestService(t, Config{TaskVoiceEnabled: false})
	seedPhoneRemindTask(t, svc, "task-1", "open", "alice")
	res, out := postPhoneRemind(t, svc, "task-1", "aki", "boss", `{}`)
	if res.Code != http.StatusServiceUnavailable || !strings.Contains(stringFromAny(out["error"]), "总开关") {
		t.Fatalf("switch-off status=%d body=%s, want 503 telling the boss no call will be made", res.Code, res.Body.String())
	}
}

func TestPhoneRemindCallsSelfAssignedBossTaskOnceAtRequestedTime(t *testing.T) {
	svc := phoneRemindTestService(t, Config{TaskVoiceEnabled: true})
	seedPhoneRemindTask(t, svc, "task-self", "open", "aki")
	at := time.Now().Add(2 * time.Hour).In(phoneReminderJST).Truncate(time.Minute)
	body := `{"request_key":"mcp-1","phone_at":"` + at.Format("2006-01-02 15:04") + `"}`
	for i := 0; i < 2; i++ {
		res, _ := postPhoneRemind(t, svc, "task-self", "aki", "boss", body)
		if res.Code != http.StatusOK {
			t.Fatalf("request %d status=%d body=%s", i+1, res.Code, res.Body.String())
		}
	}
	rows, _ := svc.voiceReminders.ListTask(context.Background(), "task-self")
	if len(rows) != 1 {
		t.Fatalf("rows=%#v, want exactly one call for aki", rows)
	}
	row := rows[0]
	if row.Target != "aki" || row.TriggerType != voiceTriggerBossAssigned || row.ScheduleKey != phoneReminderScheduleKeyPrefix+"mcp-1" || !row.ScheduledAt.Equal(at.UTC()) {
		t.Fatalf("row=%#v, want aki at %s (JST wall clock without offset)", row, at)
	}
}

func TestPhoneRemindInQuietHoursReportsDeferral(t *testing.T) {
	svc := phoneRemindTestService(t, Config{TaskVoiceEnabled: true})
	seedPhoneRemindTask(t, svc, "task-night", "open", "alice")
	tomorrow := time.Now().In(phoneReminderJST).AddDate(0, 0, 1)
	at := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 20, 0, 0, 0, phoneReminderJST)
	res, out := postPhoneRemind(t, svc, "task-night", "aki", "boss", `{"phone_at":"`+at.Format(time.RFC3339)+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	next := at.AddDate(0, 0, 1)
	want := time.Date(next.Year(), next.Month(), next.Day(), 10, 0, 0, 0, phoneReminderJST).Format(time.RFC3339)
	if got := stringFromAny(out["deferred_until"]); got != want || !strings.Contains(stringFromAny(out["note"]), "静默时段") {
		t.Fatalf("deferred_until=%q note=%q, want %s; body=%s", got, out["note"], want, res.Body.String())
	}
}

func TestPhoneRemindRejectsClosedTask(t *testing.T) {
	svc := phoneRemindTestService(t, Config{TaskVoiceEnabled: true})
	seedPhoneRemindTask(t, svc, "task-done", "done", "alice")
	res, _ := postPhoneRemind(t, svc, "task-done", "aki", "boss", `{}`)
	if res.Code != http.StatusConflict {
		t.Fatalf("done task status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestQuietWindowNineteenToTen(t *testing.T) {
	svc := phoneRemindTestService(t, Config{})
	at := func(h, m int) time.Time { return time.Date(2026, 10, 19, h, m, 0, 0, phoneReminderJST) }
	for _, c := range []struct {
		when  time.Time
		quiet bool
	}{{at(18, 59), false}, {at(19, 0), true}, {at(9, 59), true}, {at(10, 0), false}} {
		if _, quiet := svc.nextVoiceAllowedTime(c.when); quiet != c.quiet {
			t.Errorf("%s quiet=%v, want %v", c.when.Format("15:04"), quiet, c.quiet)
		}
	}
}

func TestVoiceReminderReasonForBossRequest(t *testing.T) {
	if got := voiceReminderReason(voiceTriggerBossAssigned, phoneReminderScheduleKeyPrefix+"k"); !strings.Contains(got, "社长要求电话提醒") {
		t.Fatalf("requested reason=%q", got)
	}
	if got := voiceReminderReason(voiceTriggerBossAssigned, "assignment"); strings.Contains(got, "社长要求电话提醒") {
		t.Fatalf("legacy assignment reason changed: %q", got)
	}
}

func bossQuietTestService(t *testing.T, config Config) *Service {
	t.Helper()
	db := newWorkerAuthzTestDB(t)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u-aki', 'aki', 'active'), ('u-alice', 'alice', 'active')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r-boss', 'boss')`)
	mustExecWorkerAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u-aki', 'r-boss')`)
	svc := phoneRemindTestService(t, config)
	svc.db = db
	return svc
}

func TestQuietHoursCallBossImmediatelyButDeferOthers(t *testing.T) {
	dialed := []string{}
	callServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		dialed = append(dialed, stringFromAny(payload["target_username"]))
		writeJSON(w, http.StatusOK, map[string]any{"call_session_id": "call-" + stringFromAny(payload["target_username"])})
	}))
	defer callServer.Close()
	svc := bossQuietTestService(t, Config{TaskVoiceEnabled: true, CallServiceURL: callServer.URL})
	night := time.Date(2026, 10, 20, 2, 57, 0, 0, phoneReminderJST)
	seedPhoneRemindTask(t, svc, "task-night", "open", "aki", "alice")
	for _, target := range []string{"aki", "alice"} {
		if err := svc.createTaskVoiceReminder(context.Background(), "task-night", target, voiceTriggerBossAssigned, phoneReminderScheduleKeyPrefix+"k", night.UTC(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.runTaskVoiceSchedulerOnce(context.Background(), night.UTC()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(dialed, ",") != "aki" {
		t.Fatalf("dialed=%v, want only aki during quiet hours", dialed)
	}
	rows, _ := svc.voiceReminders.ListTask(context.Background(), "task-night")
	tenAM := time.Date(2026, 10, 20, 10, 0, 0, 0, phoneReminderJST)
	for _, row := range rows {
		switch row.Target {
		case "aki":
			if row.Status != "ringing" {
				t.Fatalf("aki row=%#v, want ringing", row)
			}
		case "alice":
			if row.Status != "queued" || !row.ScheduledAt.Equal(tenAM.UTC()) {
				t.Fatalf("alice row=%#v, want queued until 10:00 JST", row)
			}
		}
	}
}

func TestPhoneRemindQuietNoteExemptsBossOnly(t *testing.T) {
	svc := bossQuietTestService(t, Config{TaskVoiceEnabled: true})
	tomorrow := time.Now().In(phoneReminderJST).AddDate(0, 0, 1)
	at := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 21, 0, 0, 0, phoneReminderJST).Format(time.RFC3339)

	seedPhoneRemindTask(t, svc, "task-boss-only", "open", "aki")
	res, out := postPhoneRemind(t, svc, "task-boss-only", "aki", "boss", `{"phone_at":"`+at+`"}`)
	if res.Code != http.StatusOK || out["deferred_until"] != nil {
		t.Fatalf("boss-only status=%d body=%s, want no deferral", res.Code, res.Body.String())
	}

	seedPhoneRemindTask(t, svc, "task-mixed", "open", "aki", "alice")
	res, out = postPhoneRemind(t, svc, "task-mixed", "aki", "boss", `{"phone_at":"`+at+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("mixed status=%d body=%s", res.Code, res.Body.String())
	}
	targets, _ := out["deferred_targets"].([]any)
	note := stringFromAny(out["note"])
	if len(targets) != 1 || targets[0] != "alice" || !strings.Contains(note, "社长本人不顺延") {
		t.Fatalf("mixed deferred_targets=%v note=%q, want only alice deferred", targets, note)
	}
}
