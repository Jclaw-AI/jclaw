package people

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmployeePutLifecycleReconcilesMattermostAndInvalidatesContacts(t *testing.T) {
	mmActive := true
	teamJoins := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mm-token" {
			t.Fatalf("MM authorization=%q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/api/v4/users/mm-alice/active":
			var body struct {
				Active bool `json:"active"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode MM active body: %v", err)
			}
			mmActive = body.Active
			writeJSON(w, http.StatusOK, map[string]any{"status": "OK"})
		case "/api/v4/teams/team-1/members":
			teamJoins++
			writeJSON(w, http.StatusCreated, map[string]any{"user_id": "mm-alice"})
		case "/api/v4/users/mm-alice/teams":

			writeJSON(w, http.StatusOK, []map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	cacheCalls := 0
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/assistant-cache/invalidate" || r.Header.Get("X-JClaw-Internal-Token") != "internal-token" {
			t.Fatalf("unexpected cache invalidation request path=%s token=%q", r.URL.Path, r.Header.Get("X-JClaw-Internal-Token"))
		}
		cacheCalls++
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer chat.Close()

	svc, err := New(Config{
		EmployeesFile:      filepath.Join(t.TempDir(), "employees.json"),
		SessionSecret:      "test-secret",
		MattermostAPIURL:   mm.URL,
		MattermostBotToken: "mm-token",
		MattermostTeamID:   "team-1",
		ChatURL:            chat.URL,
		InternalEventToken: "internal-token",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := svc.Routes()
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"alice","display_name":"Alice","mm_user_id":"mm-alice","active":true}`))
	if seed.Code != http.StatusCreated {
		t.Fatalf("seed status=%d body=%s", seed.Code, seed.Body.String())
	}

	offboard := httptest.NewRecorder()
	handler.ServeHTTP(offboard, newPeopleAdminRequest(t, http.MethodPut, "/api/employees/alice", `{"active":false}`))
	if offboard.Code != http.StatusOK || mmActive || cacheCalls != 1 || !strings.Contains(offboard.Body.String(), `"lifecycle_action":"offboarded"`) || !strings.Contains(offboard.Body.String(), `"mm_deactivated":true`) || !strings.Contains(offboard.Body.String(), `"contacts_cache_invalidated":true`) {
		t.Fatalf("offboard status=%d mmActive=%t cacheCalls=%d body=%s", offboard.Code, mmActive, cacheCalls, offboard.Body.String())
	}

	reactivate := httptest.NewRecorder()
	handler.ServeHTTP(reactivate, newPeopleAdminRequest(t, http.MethodPut, "/api/employees/alice", `{"active":true}`))
	if reactivate.Code != http.StatusOK || !mmActive || teamJoins != 1 || cacheCalls != 2 || !strings.Contains(reactivate.Body.String(), `"lifecycle_action":"reactivated"`) || !strings.Contains(reactivate.Body.String(), `"mm_activated":true`) {
		t.Fatalf("reactivate status=%d mmActive=%t joins=%d cacheCalls=%d body=%s", reactivate.Code, mmActive, teamJoins, cacheCalls, reactivate.Body.String())
	}
}

func TestMattermostSyncPreservesInactiveEmployee(t *testing.T) {
	deactivations := 0
	mm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/users":
			writeJSON(w, http.StatusOK, []map[string]any{{"id": "mm-former", "username": "former", "email": "former@example.com", "delete_at": 0}})
		case "/api/v4/users/mm-former/active":
			deactivations++
			writeJSON(w, http.StatusOK, map[string]any{"status": "OK"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mm.Close()

	svc, err := New(Config{EmployeesFile: filepath.Join(t.TempDir(), "employees.json"), SessionSecret: "test-secret", MattermostAPIURL: mm.URL, MattermostBotToken: "mm-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := svc.Routes()
	seed := httptest.NewRecorder()
	handler.ServeHTTP(seed, newPeopleAdminRequest(t, http.MethodPost, "/api/employees", `{"username":"former","display_name":"Former","mm_user_id":"mm-former","active":false}`))

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, newPeopleAdminRequest(t, http.MethodPost, "/api/employees/sync", ``))
	if res.Code != http.StatusOK || deactivations != 1 || !strings.Contains(res.Body.String(), `"preserved_inactive":1`) || !strings.Contains(res.Body.String(), "preserved inactive @former") {
		t.Fatalf("sync status=%d deactivations=%d body=%s", res.Code, deactivations, res.Body.String())
	}
	record, found, err := svc.store.Get(context.Background(), "former")
	if err != nil || !found || record.boolValueDefault("active", true) {
		t.Fatalf("record=%#v found=%t err=%v", record, found, err)
	}
}
