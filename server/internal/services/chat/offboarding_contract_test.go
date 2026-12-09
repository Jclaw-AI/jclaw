package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGroupMembersExposeInactiveEmployeeStatus(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	writeRoster := func(bobActive bool) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"alice":   map[string]any{"display_name": "Alice", "active": true},
			"bob":     map[string]any{"display_name": "Bob", "active": bobActive},
			"charlie": map[string]any{"display_name": "Charlie", "active": true},
		})
		if err != nil {
			t.Fatalf("marshal roster: %v", err)
		}
		if err := os.WriteFile(employeesFile, body, 0o600); err != nil {
			t.Fatalf("write roster: %v", err)
		}
	}
	writeRoster(true)

	svc, err := New(Config{ChatFile: filepath.Join(dir, "chat.json"), EmployeesFile: employeesFile})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := svc.Routes()
	createReq := httptest.NewRequest(http.MethodPost, "/api/chat/group", strings.NewReader(`{"usernames":["bob","charlie"]}`))
	createReq.Header.Set("X-JClaw-Username", "alice")
	createRes := httptest.NewRecorder()
	handler.ServeHTTP(createRes, createReq)
	var created struct {
		ChannelID string `json:"channel_id"`
	}
	if createRes.Code != http.StatusOK || json.Unmarshal(createRes.Body.Bytes(), &created) != nil || created.ChannelID == "" {
		t.Fatalf("create group status=%d body=%s", createRes.Code, createRes.Body.String())
	}

	writeRoster(false)
	membersReq := httptest.NewRequest(http.MethodGet, "/api/chat/members?channel_id="+created.ChannelID, nil)
	membersReq.Header.Set("X-JClaw-Username", "alice")
	membersRes := httptest.NewRecorder()
	handler.ServeHTTP(membersRes, membersReq)
	var payload struct {
		Members []struct {
			Username string `json:"username"`
			Active   bool   `json:"active"`
			Status   string `json:"status"`
		} `json:"members"`
	}
	if err := json.Unmarshal(membersRes.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode members: %v body=%s", err, membersRes.Body.String())
	}
	for _, member := range payload.Members {
		if member.Username == "bob" {
			if member.Active || member.Status != "disabled" {
				t.Fatalf("inactive member contract=%+v body=%s", member, membersRes.Body.String())
			}
			return
		}
	}
	t.Fatalf("bob missing from historical group members: body=%s", membersRes.Body.String())
}
