package people

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	mmsync "github.com/Jclaw-AI/jclaw/server/internal/services/mattermost"
)

var cogrpTargetCompany = "cogrp_x"

type fakeGroupClient struct {
	mu       sync.Mutex
	channels map[string][]mmsync.GroupChannel
	members  map[string][]string
	removed  []string
}

func (f *fakeGroupClient) UserGroupChannels(_ context.Context, userID string) ([]mmsync.GroupChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mmsync.GroupChannel(nil), f.channels[userID]...), nil
}

func (f *fakeGroupClient) ChannelMemberIDs(_ context.Context, channelID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.members[channelID]...), nil
}

func (f *fakeGroupClient) RemoveChannelMember(_ context.Context, channelID, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, channelID+":"+userID)
	return nil
}

func TestCompanyGroupsPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed mixed-group test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	if err := platformauthz.SeedDefaults(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cogrp_%')`,
			`DELETE FROM employee_profiles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'cogrp_%')`,
			`DELETE FROM users WHERE username LIKE 'cogrp_%'`,
			`DELETE FROM departments WHERE name LIKE 'cogrp_%'`,
			`DELETE FROM companies WHERE code = 'cogrp_x'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	exec(`INSERT INTO companies (code, name, kind, mm_team_id) VALUES ('cogrp_x', '子公司X', 'subsidiary', 'team-x')`)
	exec(`INSERT INTO departments (key, name) VALUES ('cogrp_a', 'cogrp_a'), ('cogrp_b', 'cogrp_b')`)
	for _, u := range []struct{ name, dept, role string }{
		{"cogrp_root", "cogrp_b", "super_admin"}, {"cogrp_boss", "cogrp_b", "boss"},
		{"cogrp_a1", "cogrp_a", "member"}, {"cogrp_a2", "cogrp_a", "member"}, {"cogrp_b1", "cogrp_b", "member"},
	} {
		exec(`INSERT INTO users (username, display_name, status, principal_type, mattermost_user_id) VALUES ($1, $1, 'active', 'employee', 'mm-' || $1)`, u.name)
		exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
			SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username = $1 AND d.key = $2`, u.name, u.dept)
		exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = $1 AND r.key = $2`, u.name, u.role)
	}

	groups := map[string]struct {
		kind    string
		members []string
	}{
		"g1": {"P", []string{"cogrp_a1", "cogrp_b1"}},
		"g2": {"P", []string{"cogrp_a1", "cogrp_a2"}},
		"g3": {"P", []string{"cogrp_a1", "cogrp_boss"}},
		"g4": {"G", []string{"cogrp_a1", "cogrp_b1"}},
		"g5": {"P", []string{"cogrp_a2", "cogrp_b1", "cogrp_boss"}},
		"g6": {"P", []string{"cogrp_b1", "cogrp_boss"}},
	}
	fake := &fakeGroupClient{channels: map[string][]mmsync.GroupChannel{}, members: map[string][]string{}}
	for id, group := range groups {
		for _, member := range group.members {
			fake.channels["mm-"+member] = append(fake.channels["mm-"+member], mmsync.GroupChannel{ID: id, Name: id, DisplayName: "群" + id, Type: group.kind})
			fake.members[id] = append(fake.members[id], "mm-"+member)
		}
	}
	teams := &fakeTeamClient{teams: map[string][]string{}}
	svc, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, MattermostTeamID: "team-hq", EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	svc.groupClientOverride = fake
	svc.teamClientOverride = teams
	call := func(method, target, body string) (int, string) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "cogrp_root", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	type groupView struct {
		ChannelID string   `json:"channel_id"`
		Remove    []string `json:"remove"`
		Remaining int      `json:"remaining"`
		Removable bool     `json:"removable"`
		ReadOnly  bool     `json:"read_only"`
	}
	byID := func(list []groupView) map[string]groupView {
		out := map[string]groupView{}
		for _, item := range list {
			out[item.ChannelID] = item
		}
		return out
	}

	code, body := call(http.MethodPost, "/api/admin/companies/"+cogrpTargetCompany+"/assign-preview", `{"department_ids":["cogrp_a"]}`)
	var preview struct {
		Groups []groupView `json:"groups"`
	}
	_ = json.Unmarshal([]byte(body), &preview)
	got := byID(preview.Groups)
	if code != http.StatusOK || strings.Join(got["g1"].Remove, ",") != "cogrp_a1" || got["g1"].Remaining != 1 || !got["g1"].Removable {
		t.Errorf("预览应列出 g1 移出 a1、剩 1 人: %d %s", code, body)
	}
	if strings.Join(got["g5"].Remove, ",") != "cogrp_a2" || got["g5"].Remaining != 2 {
		t.Errorf("预览应列出 g5 移出 a2、剩 2 人(boss 不移): %s", body)
	}
	if g4, ok := got["g4"]; !ok || g4.Removable || !g4.ReadOnly {
		t.Errorf("多人私信 g4 应列出,removable=false、read_only=true: %s", body)
	}
	if got["g1"].ReadOnly {
		t.Errorf("私有频道 g1 是移出人,不是变只读: %s", body)
	}
	for _, untouched := range []string{"g2", "g3", "g6"} {
		if _, ok := got[untouched]; ok {
			t.Errorf("对照:%s 不应出现在预览里(整部门同进 / view_all 豁免 / 无人换公司): %s", untouched, body)
		}
	}
	if len(fake.removed) != 0 {
		t.Errorf("预览不许动 MM: %v", fake.removed)
	}

	counts := func(target, departments string, service *Service) map[string]any {
		t.Helper()
		service.companyResolver().Invalidate()
		r := httptest.NewRequest(http.MethodPost, "/api/admin/companies/"+target+"/assign-preview", strings.NewReader(`{"department_ids":[`+departments+`]}`))
		r.Header.Set("Content-Type", "application/json")
		addPeopleSession(t, r, "cogrp_root", "system_user")
		res := httptest.NewRecorder()
		service.Routes().ServeHTTP(res, r)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return out
	}
	moveA := counts(cogrpTargetCompany, `"cogrp_a"`, svc)
	if moveA["groups_count"] != float64(3) {
		t.Errorf("groups_count 应为 3(g1 / g4 / g5): %v", moveA["groups_count"])
	}
	before, _ := moveA["hidden_from_count"].(float64)

	exec(`INSERT INTO users (username, display_name, status, principal_type) VALUES ('cogrp_extra', 'cogrp_extra', 'active', 'employee'), ('cogrp_extraboss', 'cogrp_extraboss', 'active', 'employee')`)
	exec(`INSERT INTO employee_profiles (user_id, department_id, department, active, directory_visible)
		SELECT u.id, d.id, d.name, true, true FROM users u, departments d WHERE u.username IN ('cogrp_extra', 'cogrp_extraboss') AND d.key = 'cogrp_b'`)
	exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'cogrp_extraboss' AND r.key = 'boss'`)
	after, _ := counts(cogrpTargetCompany, `"cogrp_a"`, svc)["hidden_from_count"].(float64)
	if after != before+1 {
		t.Errorf("hidden_from_count:多一个本部在职员工应 +1、持 view_all 的不计: before=%v after=%v", before, after)
	}

	zero := counts("hq", `"cogrp_b"`, svc)
	if _, ok := zero["groups_count"]; !ok || zero["groups_count"] != float64(0) || zero["hidden_from_count"] != float64(0) {
		t.Errorf("同公司重挂:groups_count 与 hidden_from_count 都应为 0 且字段存在: %v", zero)
	}
	if groups, ok := zero["groups"].([]any); !ok || len(groups) != 0 {
		t.Errorf("groups 恒为数组: %v", zero["groups"])
	}

	noMM, err := New(Config{SessionSecret: "test-secret", DatabaseURL: url, EmployeesFile: t.TempDir() + "/employees.json"})
	if err != nil {
		t.Fatal(err)
	}
	unknown := counts(cogrpTargetCompany, `"cogrp_a"`, noMM)
	if value, ok := unknown["groups_count"]; !ok || value != nil || unknown["groups_note"] == "" {
		t.Errorf("读不到 MM 时 groups_count 应为 null 且 groups_note 说明原因: %v", unknown)
	}

	if code, body := call(http.MethodPut, "/api/admin/departments/cogrp_a", `{"company_code":"`+cogrpTargetCompany+`"}`); code != http.StatusOK {
		t.Fatalf("部门换公司: %d %s", code, body)
	}
	sort.Strings(fake.removed)
	if strings.Join(fake.removed, ",") != "g1:mm-cogrp_a1,g5:mm-cogrp_a2" {
		t.Errorf("只应从 g1 移出 a1、从 g5 移出 a2(g4 是多人私信不执行;g2/g3/g6 不动;boss 永不移出): %v", fake.removed)
	}

	fake.removed = nil
	if code, body := call(http.MethodPut, "/api/employees/cogrp_a2", `{"department_key":"cogrp_b"}`); code != http.StatusOK || !strings.Contains(body, `"mm_groups"`) {
		t.Fatalf("员工换部门: %d %s", code, body)
	}
	if strings.Join(fake.removed, ",") != "g2:mm-cogrp_a2" {
		t.Errorf("单个员工换公司:只应从 g2 移出 a2: %v", fake.removed)
	}
}
