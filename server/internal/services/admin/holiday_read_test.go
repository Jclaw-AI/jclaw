package admin

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHolidayCalendarRequiresSessionAndCanonicalPermission(t *testing.T) {
	holidayFile := filepath.Join(t.TempDir(), "holidays.json")
	if err := os.WriteFile(holidayFile, []byte(`{"holidays":[
		{"date":"2026-10-01","country":"JP","name":"Published","name_en":"Published EN","status":"approved","source":"provider"},
		{"date":"2026-10-02","country":"JP","name":"Draft","status":"pending","source":"manual"},
		{"date":"2026-10-03","country":"JP","name":"Rejected","status":"rejected","source":"manual"}
	]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`CREATE TABLE users (id text PRIMARY KEY, username text NOT NULL, mattermost_user_id text, status text NOT NULL)`,
		`CREATE TABLE roles (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE permissions (id text PRIMARY KEY, key text NOT NULL)`,
		`CREATE TABLE user_roles (user_id text NOT NULL, role_id text NOT NULL)`,
		`CREATE TABLE role_permissions (role_id text NOT NULL, permission_id text NOT NULL)`,
		`CREATE TABLE user_permission_overrides (user_id text NOT NULL, permission_id text NOT NULL, effect text NOT NULL)`,
		`INSERT INTO users (id,username,status) VALUES ('u1','holiday-reader','active')`,
		`INSERT INTO roles (id,key) VALUES ('r1','member')`,
		`INSERT INTO permissions (id,key) VALUES ('p1','admin.holidays.read'),('p2','admin.system.write')`,
		`INSERT INTO user_roles (user_id,role_id) VALUES ('u1','r1')`,
		`INSERT INTO role_permissions (role_id,permission_id) VALUES ('r1','p1')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("seed authz: %v", err)
		}
	}
	service := &Service{db: db, config: Config{SessionSecret: "test-secret", HolidaysFile: holidayFile}}
	called := 0
	handler := service.holidayCalendarOnly(func(w http.ResponseWriter, r *http.Request) {
		called++
		permissionDB := service.db
		service.db = nil
		defer func() { service.db = permissionDB }()
		service.handleHolidayCalendar(w, r)
	})

	request := func(method string, signed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/holidays/calendar", strings.NewReader("{"))
		if signed {
			addAdminTestSession(t, req, "holiday-reader", "system_user member")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	if res := request(http.MethodGet, false); res.Code != http.StatusUnauthorized || called != 0 {
		t.Fatalf("anonymous status=%d called=%d body=%s", res.Code, called, res.Body.String())
	}
	if res := request(http.MethodGet, true); res.Code != http.StatusOK || called != 1 {
		t.Fatalf("allowed status=%d called=%d body=%s", res.Code, called, res.Body.String())
	} else {
		for _, forbidden := range []string{"Draft", "Rejected", "pending", "rejected", "source", "name_en", "provider", "manual"} {
			if strings.Contains(res.Body.String(), forbidden) {
				t.Fatalf("member calendar leaked %q: %s", forbidden, res.Body.String())
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO user_permission_overrides (user_id,permission_id,effect) VALUES ('u1','p1','deny')`); err != nil {
		t.Fatal(err)
	}
	if res := request(http.MethodGet, true); res.Code != http.StatusForbidden || called != 1 || !strings.Contains(res.Body.String(), "admin.holidays.read required") {
		t.Fatalf("revoked status=%d called=%d body=%s", res.Code, called, res.Body.String())
	}
}

func TestHolidayAdminRootRetainsManagementResponse(t *testing.T) {
	holidayFile := filepath.Join(t.TempDir(), "holidays.json")
	if err := os.WriteFile(holidayFile, []byte(`{"holidays":[{"date":"2026-10-02","country":"JP","name":"Draft","name_en":"Draft EN","status":"pending","source":"manual"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{SessionSecret: "test-secret", HolidaysFile: holidayFile})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/holidays", nil)
	addAdminTestSession(t, req, "admin", "system_user system_admin")
	res := httptest.NewRecorder()
	service.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("admin holiday root status=%d body=%s", res.Code, res.Body.String())
	}
	for _, required := range []string{`"name_en":"Draft EN"`, `"source":"manual"`, `"status":"pending"`, `"pending":1`} {
		if !strings.Contains(res.Body.String(), required) {
			t.Fatalf("admin root lost management field %q: %s", required, res.Body.String())
		}
	}
}

func TestHolidayReadDTOExcludesStorageMetadata(t *testing.T) {
	result := holidayCalendarDTO([]map[string]any{{
		"date": "2026-10-01", "country": "jp", "name": "National Day", "status": "approved",
		"source": "internal-provider", "added_at": "sensitive", "updated_at": "sensitive", "provider_payload": "sensitive",
	}, {
		"date": "2026-10-02", "country": "JP", "name": "Draft", "name_en": "Draft", "status": "pending", "source": "manual",
	}, {
		"date": "2026-10-03", "country": "JP", "name": "Rejected", "status": "rejected",
	}, {
		"date": "invalid", "country": "JP", "name": "Invalid", "status": "approved",
	}, {
		"date": "2026-10-04", "country": "JP", "name": "Unknown", "status": "unknown",
	}, {
		"date": "2026-10-10", "country": "JP", "name": "Makeup workday", "status": "approved", "holiday_type": "makeup_workday",
	}})
	if len(result.Holidays) != 1 || result.Holidays[0].Country != "JP" || result.Stats.Total != 1 {
		t.Fatalf("holiday DTO=%+v", result)
	}
	body := httptest.NewRecorder()
	writeJSON(body, http.StatusOK, result)
	if result.Stats.Approved != 1 {
		t.Fatalf("calendar stats include hidden or invalid records: %+v", result.Stats)
	}
	for _, forbidden := range []string{"source", "added_at", "updated_at", "provider_payload", "name_en", "internal-provider", "sensitive", "Draft", "Rejected", "Invalid", "Unknown", "Makeup workday", "pending", "rejected", "unknown"} {
		if strings.Contains(body.Body.String(), forbidden) {
			t.Fatalf("holiday DTO leaked %q: %s", forbidden, body.Body.String())
		}
	}
}
