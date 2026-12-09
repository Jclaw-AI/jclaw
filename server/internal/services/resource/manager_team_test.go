package resource

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestResourceManagerReadsCompanyTeam(t *testing.T) {
	svc, err := New(Config{ResourcesFile: filepath.Join(t.TempDir(), "resources.json"), SessionSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	svc.boundary = newResourceCompanyBoundary()

	svc.teamReadAllOverride = func(username string) bool { return username == "bob" }
	handler := svc.Routes()
	call := func(user, roles, method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		addResourceWebSession(t, req, user, roles)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	ids := map[string]string{}
	for _, seed := range []struct{ user, title, visibility string }{
		{"alice", "三井 a团队", "team"},
		{"alice", "三井 a私有", "private"},
		{"sam", "三井 s团队", "team"},
		{"sam", "三井 s私有", "private"},
	} {
		res := call(seed.user, "member", http.MethodPost, "/api/resources", `{"title":"`+seed.title+`","category":"note","visibility":"`+seed.visibility+`"}`)
		if res.Code != http.StatusCreated {
			t.Fatalf("seed %s: %d %s", seed.title, res.Code, res.Body.String())
		}
		var created struct {
			Resource struct {
				ID string `json:"id"`
			} `json:"resource"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &created)
		ids[seed.title] = created.Resource.ID
	}
	type view struct {
		titles   map[string]bool
		withheld float64
		byType   map[string]any
	}
	list := func(user, roles string) view {
		res := call(user, roles, http.MethodGet, "/api/resources?q=%E4%B8%89%E4%BA%95", "")
		if res.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", user, res.Code, res.Body.String())
		}
		var payload struct {
			Resources []struct {
				Title string `json:"title"`
			} `json:"resources"`
			Withheld float64        `json:"withheld_count"`
			ByType   map[string]any `json:"withheld_by_type"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		v := view{titles: map[string]bool{}, withheld: payload.Withheld, byType: payload.ByType}
		for _, r := range payload.Resources {
			v.titles[r.Title] = true
		}
		return v
	}

	bob := list("bob", "member")
	if !bob.titles["三井 a团队"] {
		t.Errorf("部长应读得到本公司的 team 资料: %v", bob.titles)
	}
	if bob.titles["三井 s团队"] {
		t.Errorf("部长不应读得到别家公司的 team 资料: %v", bob.titles)
	}
	if bob.titles["三井 a私有"] || bob.titles["三井 s私有"] {
		t.Errorf("部长不因此读到 private: %v", bob.titles)
	}
	if bob.withheld != 1 {
		t.Errorf("部长的 withheld 应只计本公司的 a私有 = 1: %v %v", bob.withheld, bob.byType)
	}

	if res := call("bob", "member", http.MethodGet, "/api/resources/"+ids["三井 a团队"], ""); res.Code != http.StatusOK {
		t.Errorf("部长读本公司 team 详情应 200: %d %s", res.Code, res.Body.String())
	}
	if res := call("bob", "member", http.MethodGet, "/api/resources/"+ids["三井 s团队"], ""); res.Code != http.StatusNotFound {
		t.Errorf("部长读别家 team 详情应 404: %d %s", res.Code, res.Body.String())
	}

	carol := list("carol", "member")
	if carol.titles["三井 a团队"] {
		t.Errorf("对照组:普通社员(不同部门)仍读不到 team 资料: %v", carol.titles)
	}
	if carol.withheld != 2 {
		t.Errorf("普通社员的 withheld 应为 2(a团队 + a私有): %v %v", carol.withheld, carol.byType)
	}

	boss := list("boss", "member")
	if boss.withheld != 4 {
		t.Errorf("view_all(会话角色 member)的 withheld 应为 4(含别家公司 2 条): %v %v", boss.withheld, boss.byType)
	}
}
