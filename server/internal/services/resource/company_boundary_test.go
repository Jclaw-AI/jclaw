package resource

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const resourceTestSubX = "11111111-1111-4111-8111-111111111111"

var resourceTestSamCompany = resourceTestSubX

func newResourceCompanyBoundary() *orgboundary.Resolver {
	return orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "bob": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": resourceTestSamCompany},
		[]orgboundary.Company{{ID: resourceTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == "boss" })
}

func TestResourceCompanyBoundaryACL(t *testing.T) {
	svc := &Service{config: Config{SessionSecret: "test-secret"}, boundary: newResourceCompanyBoundary()}
	principalOf := func(user, roles string) resourcePrincipal {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		addResourceWebSession(t, r, user, roles)
		principal, ok := svc.resourcePrincipalFromRequest(r)
		if !ok {
			t.Fatalf("no principal for %s", user)
		}
		return principal
	}
	alice := principalOf("alice", "member")
	ceo := principalOf("alice", "ceo")
	boss := principalOf("boss", "boss")

	ceoTeam := ceo
	ceoTeam.TeamReadAll = true
	bossTeam := boss
	bossTeam.TeamReadAll = true

	record := func(owner, visibility string, acl map[string]any) ResourceRecord {
		return ResourceRecord{ID: "r-" + owner, Title: "t", Owner: owner, Visibility: visibility, ACL: acl}
	}
	cases := []struct {
		name       string
		principal  resourcePrincipal
		action     string
		owner      string
		visibility string
		acl        map[string]any
		want       bool
	}{
		{"company 可见只到 owner 公司", alice, "read", "sam", "company", nil, false},
		{"对照:同公司 company 可见", alice, "read", "bob", "company", nil, true},
		{"public 同理", alice, "read", "sam", "public", nil, false},
		{"社长类读全部只到本公司", ceo, "read", "sam", "private", nil, false},
		{"社长不读本公司别人的 private(2026-10-08 口径)", ceo, "read", "bob", "private", nil, false},
		{"社长读本公司 team", ceoTeam, "read", "bob", "team", nil, true},
		{"社长不读别家 team", ceoTeam, "read", "sam", "team", nil, false},
		{"持 view_all 的社长也只读本公司 team", bossTeam, "read", "sam", "team", nil, false},
		{"对照:持 view_all 的社长读本公司 team", bossTeam, "read", "bob", "team", nil, true},
		{"持 view_all 的社长不读别人的 private", bossTeam, "read", "bob", "private", nil, false},
		{"按角色授予只在同公司生效", alice, "read", "sam", "private", map[string]any{"roles": []any{"member"}}, false},
		{"对照:同公司按角色授予", alice, "read", "bob", "private", map[string]any{"roles": []any{"member"}}, true},
		{"public_edit 只在同公司", alice, "edit", "sam", "private", map[string]any{"public_edit": true}, false},
		{"按人明确授予跨公司仍认", alice, "read", "sam", "private", map[string]any{"users": []any{"alice"}}, true},
		{"group 全集团可见", alice, "read", "sam", visibilityGroup, nil, true},
		{"view_all 看别家 company", boss, "read", "sam", "company", nil, true},
	}
	for _, c := range cases {
		if got := canAccessResource(record(c.owner, c.visibility, c.acl), c.principal, c.action); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestResourceCompanyBoundaryWriteRoutes(t *testing.T) {
	svc, handler := newRowsTestService(t)
	svc.boundary = newResourceCompanyBoundary()
	call := func(user, method, target, body string) (int, string) {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		addResourceWebSession(t, r, user, "")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, r)
		return res.Code, res.Body.String()
	}
	if code, body := call("alice", http.MethodPost, "/api/resources", rowsTestDatasetBody("private", map[string]any{"users": []string{"sam"}})); code != http.StatusForbidden || !strings.Contains(body, "cross_company_forbidden") {
		t.Errorf("新建时授给别家公司的人应 403: %d %s", code, body)
	}
	code, body := call("alice", http.MethodPost, "/api/resources", rowsTestDatasetBody("private", map[string]any{"users": []string{"bob"}}))
	if code != http.StatusCreated {
		t.Fatalf("对照:新建时授给本公司的人应 201: %d %s", code, body)
	}
	var created struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	_ = json.Unmarshal([]byte(body), &created)
	if code, body := call("alice", http.MethodPatch, "/api/resources/"+created.Resource.ID, `{"acl":{"users":["sam"]}}`); code != http.StatusForbidden || !strings.Contains(body, "cross_company_forbidden") {
		t.Errorf("编辑时授给别家公司的人应 403: %d %s", code, body)
	}
	if code, body := call("alice", http.MethodPatch, "/api/resources/"+created.Resource.ID, `{"visibility":"group"}`); code != http.StatusForbidden {
		t.Errorf("不持 view_all 改成全集团可见应 403: %d %s", code, body)
	}
	if code, body := call("alice", http.MethodPatch, "/api/resources/"+created.Resource.ID, `{"acl":{"users":["bob"]}}`); code != http.StatusOK {
		t.Errorf("对照:编辑时授给本公司的人应 200: %d %s", code, body)
	}
	if code, body := call("alice", http.MethodPost, "/api/resources/bulk-import", `{"rows":[{"title":"批量-跨公司","acl_users":"sam"}]}`); code == http.StatusOK && !strings.Contains(body, "cross_company_forbidden") {
		t.Errorf("批量导入时授给别家公司的人应进 failed: %d %s", code, body)
	}
}

func TestResourceCompanyBoundaryGrants(t *testing.T) {
	svc := &Service{boundary: newResourceCompanyBoundary()}
	ctx := context.Background()
	alice := requestauth.Identity{Username: "alice"}
	cross := func(err error) bool { return errors.Is(err, errResourceCrossCompany) }

	if err := svc.validateResourceCompanyGrants(ctx, alice, "private", map[string]any{"users": []any{"sam"}}, nil); !cross(err) {
		t.Errorf("授给别家公司的人应拒, got %v", err)
	}
	if err := svc.validateResourceCompanyGrants(ctx, alice, "private", map[string]any{"read": map[string]any{"users": []any{"sam"}}}, nil); !cross(err) {
		t.Errorf("嵌套 read 作用域里授给别家也应拒, got %v", err)
	}
	if err := svc.validateResourceCompanyGrants(ctx, alice, "private", nil, map[string]any{"shared_with": []any{"sam"}}); !cross(err) {
		t.Errorf("payload.shared_with 授给别家也应拒, got %v", err)
	}
	if err := svc.validateResourceCompanyGrants(ctx, alice, "private", map[string]any{"users": []any{"bob"}}, map[string]any{"shared_with": []any{"bob"}}); err != nil {
		t.Errorf("对照:授给本公司的人应通过, got %v", err)
	}
	if err := svc.validateResourceCompanyGrants(ctx, alice, visibilityGroup, nil, nil); !errors.Is(err, errResourceCrossCompany) {
		t.Errorf("不持 view_all 设全集团可见应拒, got %v", err)
	}
	if err := svc.validateResourceCompanyGrants(ctx, requestauth.Identity{Username: "boss"}, visibilityGroup, map[string]any{"users": []any{"sam"}}, nil); err != nil {
		t.Errorf("对照:view_all 可设全集团、可授给别家, got %v", err)
	}
}
