package resource

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestResourceListWithheldCount(t *testing.T) {
	svc, err := New(Config{ResourcesFile: filepath.Join(t.TempDir(), "resources.json"), SessionSecret: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	svc.boundary = newResourceCompanyBoundary()
	handler := svc.Routes()
	call := func(user, method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		addResourceWebSession(t, req, user, "member")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	table := `,"type":"table","payload":{"columns":[{"key":"a","label":"A"}],"rows":[{"a":"1"}]}`
	for _, seed := range []struct{ user, title, visibility, extra string }{
		{"alice", "三井 私有", "private", ""},
		{"alice", "三井 公开", "company", ""},
		{"alice", "三井 私有表", "private", table},
		{"sam", "三井 子公司私有", "private", ""},
		{"sam", "三井 子公司公开", "company", ""},
		{"alice", "无关 私有", "private", ""},
	} {
		res := call(seed.user, http.MethodPost, "/api/resources", `{"title":"`+seed.title+`","category":"note","visibility":"`+seed.visibility+`"`+seed.extra+`}`)
		if res.Code != http.StatusCreated {
			t.Fatalf("seed %s: %d %s", seed.title, res.Code, res.Body.String())
		}
	}
	list := func(user, query string) (map[string]any, string) {
		res := call(user, http.MethodGet, "/api/resources?"+query, "")
		if res.Code != http.StatusOK {
			t.Fatalf("list %s %s: %d %s", user, query, res.Code, res.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload, res.Body.String()
	}
	withheldOf := func(payload map[string]any) any {
		value, ok := payload["withheld_count"]
		if !ok {
			return "<缺字段>"
		}
		return value
	}
	q := "q=" + "%E4%B8%89%E4%BA%95"

	assertByType := func(payload map[string]any, body string, want map[string]float64) {
		t.Helper()
		raw, ok := payload["withheld_by_type"].(map[string]any)
		if !ok {
			t.Errorf("withheld_by_type 应恒在且为对象: %s", body)
			return
		}
		sum := float64(0)
		for typ, value := range raw {
			n, _ := value.(float64)
			if n == 0 {
				t.Errorf("值为 0 的类型 %s 不应出键: %s", typ, body)
			}
			sum += n
			if want[typ] != n {
				t.Errorf("withheld_by_type[%s]=%v,应为 %v: %s", typ, n, want[typ], body)
			}
		}
		for typ := range want {
			if _, ok := raw[typ]; !ok {
				t.Errorf("withheld_by_type 缺 %s: %s", typ, body)
			}
		}
		if sum != payload["withheld_count"] {
			t.Errorf("withheld_by_type 之和 %v ≠ withheld_count %v: %s", sum, payload["withheld_count"], body)
		}
	}

	payload, body := list("bob", q)
	if payload["count"] != float64(1) || withheldOf(payload) != float64(2) {
		t.Errorf("bob 搜三井应 count=1 withheld=2: %s", body)
	}
	assertByType(payload, body, map[string]float64{"article": 1, "table": 1})

	keys := []string{}
	for key := range payload {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "count,resources,viewer,withheld_by_type,withheld_count" {
		t.Errorf("顶层键应只有 count/resources/viewer/withheld_count/withheld_by_type: %v", keys)
	}
	for _, hidden := range []string{"三井 私有", "三井 私有表", "三井 子公司私有"} {
		if strings.Contains(body, hidden) {
			t.Errorf("返回体不应出现被挡条目 %q: %s", hidden, body)
		}
	}

	if payload, body := list("bob", q+"&folder_id=no-such-folder"); payload["count"] != float64(0) || withheldOf(payload) != float64(2) {
		t.Errorf("folder_id 筛选不应改变 withheld: %s", body)
	}

	if payload, body := list("alice", q); payload["count"] != float64(3) || withheldOf(payload) != float64(0) {
		t.Errorf("alice 搜三井应 count=3 withheld=0(字段在): %s", body)
	} else {
		assertByType(payload, body, map[string]float64{})
	}

	if payload, body := list("bob", ""); withheldOf(payload) != float64(3) {
		t.Errorf("无查询词 bob 的 withheld 应为 3: %s", body)
	} else {
		assertByType(payload, body, map[string]float64{"article": 2, "table": 1})
	}
}
