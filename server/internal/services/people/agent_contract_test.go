package people

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	_ "modernc.org/sqlite"
)

func TestPeopleAgentContractIsValidOpenAPI(t *testing.T) {
	body, err := peopleAgentCatalog.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	document, err := openapi3.NewLoader().LoadFromData(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := document.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "查询组织架构") {
		t.Fatalf("people-directory production disambiguation metadata is missing: %s", body)
	}
	if operation := document.Paths.Value("/api/agent-actions/people/search").Get; operation == nil || operation.OperationID != "find_person" {
		t.Fatalf("find_person operation=%+v", operation)
	}
	if document.Paths.Value("/api/agent-actions/people/profiles/{username}") != nil || document.Paths.Value("/api/me/employee-profiles") != nil {
		t.Fatal("people profile reads must not be published")
	}
	for _, forbidden := range []string{"人员画像", "employee-profile", "employee-daily-report"} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("people contract still exposes %q", forbidden)
		}
	}
}

func TestAgentPeopleSearchReturnsOnlySafeActiveStaffFields(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"alice":{"username":"alice","display_name":"Alice","department":"销售部","role":"manager","active":true,"email":"alice@example.com","password":"secret"},
		"bob":{"username":"bob","display_name":"张三","department":"销售部","role":"member","active":true,"email":"bob@example.com","token":"secret"},
		"former":{"username":"former","display_name":"离职员工","department":"销售部","active":false},
		"robot":{"username":"robot","display_name":"机器人","role":"bot","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{Environment: "development", EmployeesFile: employeesFile, SessionSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/agent-actions/people/search?department=销售部&limit=20", nil)
	addPeopleSession(t, req, "alice", "system_user")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var payload struct {
		People []map[string]any `json:"people"`
		Count  int              `json:"count"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 2 || len(payload.People) != 2 {
		t.Fatalf("payload=%+v", payload)
	}
	for _, person := range payload.People {
		if len(person) != 4 || person["username"] == "former" || person["username"] == "robot" {
			t.Fatalf("unsafe person payload=%+v", person)
		}
		for _, sensitive := range []string{"email", "password", "token", "mattermost_user_id"} {
			if _, found := person[sensitive]; found {
				t.Fatalf("sensitive field %s leaked in %+v", sensitive, person)
			}
		}
	}
}

func TestTestPrincipalPeopleAPIsExposeOnlyItsCohort(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"employee":{"username":"employee","display_name":"Employee","department":"Production","principal_type":"employee","active":true},
		"qa-one":{"username":"qa-one","display_name":"QA One","department":"QA","principal_type":"test","test_cohort":"manual-qa","active":true},
		"qa-two":{"username":"qa-two","display_name":"QA Two","department":"QA","principal_type":"test","test_cohort":"manual-qa","active":true},
		"qa-other":{"username":"qa-other","display_name":"QA Other","department":"Other QA","principal_type":"test","test_cohort":"other","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{Environment: "development", EmployeesFile: employeesFile, SessionSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	handler := svc.Routes()

	searchReq := httptest.NewRequest(http.MethodGet, "/api/agent-actions/people/search?limit=20", nil)
	addPeopleSession(t, searchReq, "qa-one", "system_user")
	searchRes := httptest.NewRecorder()
	handler.ServeHTTP(searchRes, searchReq)
	if searchRes.Code != http.StatusOK || strings.Contains(searchRes.Body.String(), "Employee") || strings.Contains(searchRes.Body.String(), "QA Other") ||
		!strings.Contains(searchRes.Body.String(), "QA One") || !strings.Contains(searchRes.Body.String(), "QA Two") {
		t.Fatalf("test search leaked outside cohort: status=%d body=%s", searchRes.Code, searchRes.Body.String())
	}

	departmentsReq := httptest.NewRequest(http.MethodGet, "/api/me/departments", nil)
	addPeopleSession(t, departmentsReq, "qa-one", "system_user")
	departmentsRes := httptest.NewRecorder()
	handler.ServeHTTP(departmentsRes, departmentsReq)
	if departmentsRes.Code != http.StatusOK || strings.Contains(departmentsRes.Body.String(), "Production") || strings.Contains(departmentsRes.Body.String(), "Other QA") ||
		!strings.Contains(departmentsRes.Body.String(), `"QA"`) {
		t.Fatalf("test department catalog leaked outside cohort: status=%d body=%s", departmentsRes.Code, departmentsRes.Body.String())
	}

	adminReq := httptest.NewRequest(http.MethodGet, "/api/employees", nil)
	addPeopleSession(t, adminReq, "qa-one", "system_admin")
	adminRes := httptest.NewRecorder()
	handler.ServeHTTP(adminRes, adminReq)
	if adminRes.Code != http.StatusForbidden || strings.Contains(adminRes.Body.String(), "Employee") {
		t.Fatalf("test principal reached employee admin API: status=%d body=%s", adminRes.Code, adminRes.Body.String())
	}
}

func TestAgentPeopleSearchMatchesNameForms(t *testing.T) {
	dir := t.TempDir()
	employeesFile := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employeesFile, []byte(`{
		"aki":{"username":"aki","display_name":"片山 一真","department":"営業","active":true},
		"akira":{"username":"akira","display_name":"木村 晃","department":"営業","active":true},
		"morita":{"username":"morita","display_name":"森田","department":"営業","active":true},
		"kimura":{"username":"kimura","display_name":"陳子明","department":"開発","active":true}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{Environment: "development", EmployeesFile: employeesFile, SessionSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	search := func(q string) []string {
		req := httptest.NewRequest(http.MethodGet, "/api/agent-actions/people/search?q="+url.QueryEscape(q), nil)
		addPeopleSession(t, req, "morita", "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		var payload struct {
			People []map[string]any `json:"people"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &payload)
		out := []string{}
		for _, person := range payload.People {
			out = append(out, person["username"].(string))
		}
		return out
	}
	for _, q := range []string{"片山一真", "片山 一真", "片山一真", "片山さん", "一真", "ＡＫＩ", "aki"} {
		if got := search(q); len(got) != 1 || got[0] != "aki" {
			t.Errorf("q=%q → %v, want [aki]", q, got)
		}
	}
	for _, q := range []string{"小陈", "子明", "陈子明"} {
		if got := search(q); len(got) != 1 || got[0] != "kimura" {
			t.Errorf("q=%q → %v, want [kimura]", q, got)
		}
	}
	if got := search("営業"); len(got) != 3 {
		t.Errorf("department search → %v", got)
	}
}
