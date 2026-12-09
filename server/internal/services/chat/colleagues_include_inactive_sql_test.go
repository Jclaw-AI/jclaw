package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestColleaguesIncludeInactiveReachesSQL(t *testing.T) {
	cols := []string{"username", "display_name", "email", "role", "department", "mattermost_user_id", "active", "status", "position", "role_names"}

	query := `(?s)CROSS JOIN viewer v.*` + regexp.QuoteMeta(`AND ($2::boolean OR (COALESCE(u.status, 'active') = 'active' AND ep.active))`)

	for _, tc := range []struct {
		name         string
		path         string
		wantArg      bool
		rows         func() *sqlmock.Rows
		wantHan      bool
		wantHanState string
	}{
		{
			name:    "opt-in",
			path:    "/api/colleagues?include_inactive=1&include_self=1",
			wantArg: true,
			rows: func() *sqlmock.Rows {
				return sqlmock.NewRows(cols).
					AddRow("han", "何伟", "", "member", "", "", false, "disabled", "", "{}").
					AddRow("kimura", "Kimura", "", "member", "", "mm-kimura", true, "active", "", "{}").
					AddRow("zck-zr", "zck", "", "member", "", "mm-zck", true, "active", "", "{}")
			},
			wantHan:      true,
			wantHanState: "disabled",
		},
		{
			name:    "default",
			path:    "/api/colleagues",
			wantArg: false,
			rows: func() *sqlmock.Rows {
				return sqlmock.NewRows(cols).
					AddRow("kimura", "Kimura", "", "member", "", "mm-kimura", true, "active", "", "{}").
					AddRow("zck-zr", "zck", "", "member", "", "mm-zck", true, "active", "", "{}")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectQuery(query).WithArgs("zck-zr", tc.wantArg).WillReturnRows(tc.rows())

			dir := t.TempDir()
			svc, err := New(Config{ChatFile: filepath.Join(dir, "chat.json"), EmployeesFile: filepath.Join(dir, "employees.json")})
			if err != nil {
				t.Fatal(err)
			}
			svc.people = NewSQLContactDirectory(db)

			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("X-JClaw-Username", "zck-zr")
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)
			if res.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
			var body struct {
				Members []struct {
					Username string `json:"username"`
					Active   bool   `json:"active"`
					Status   string `json:"status"`
				} `json:"members"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			var han *struct {
				Username string `json:"username"`
				Active   bool   `json:"active"`
				Status   string `json:"status"`
			}
			for i := range body.Members {
				if body.Members[i].Username == "han" {
					han = &body.Members[i]
				}
			}
			if tc.wantHan {
				if han == nil || han.Active || han.Status != tc.wantHanState {
					t.Fatalf("停用的 han 应以 active=false/status=disabled 返回: %s", res.Body.String())
				}
			} else if han != nil {
				t.Fatalf("默认不能返回停用的人: %s", res.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
