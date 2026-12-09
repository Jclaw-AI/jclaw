package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestAuthAgentContractIsValidOpenAPI(t *testing.T) {
	body, err := authAgentCatalog.OpenAPI()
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
	operation := document.Paths.Value("/api/authz/me").Get
	if operation == nil || operation.OperationID != "get_my_access_scope" {
		t.Fatalf("get_my_access_scope operation=%+v", operation)
	}
	if got := operation.Extensions["x-jclaw-required-permission"]; got != "auth.permission.read" {
		t.Fatalf("get_my_access_scope permission=%v", got)
	}
	if !strings.Contains(string(body), "auth.permission.read") || strings.Contains(string(body), "username required") {
		t.Fatalf("unsafe or incomplete access-scope contract: %s", body)
	}
}

func TestAuthManifestPublishesCanonicalAccessScopePermission(t *testing.T) {
	svc, err := New(Config{SessionSecret: "test-secret", SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	app := svc.Manifest()
	if app.API.AgentActions != "/openapi.json" || app.API.AgentActionsRevision == "" {
		t.Fatalf("agent action discovery=%+v", app.API)
	}
	foundPermission := false
	for _, permission := range app.Permissions {
		if permission.Key == "auth.permission.read" {
			foundPermission = true
			break
		}
	}
	if !foundPermission {
		t.Fatal("manifest does not declare auth.permission.read")
	}
	foundMenu := false
	for _, menu := range app.Menus {
		if menu.Key != "auth.permissions.self" {
			continue
		}
		foundMenu = true
		if menu.Permission != "auth.permission.read" {
			t.Fatalf("self permission menu uses %q", menu.Permission)
		}
	}
	if !foundMenu {
		t.Fatal("manifest does not publish auth.permissions.self")
	}
}

func TestAuthzMeRequiresSessionAndCurrentPermission(t *testing.T) {
	db := newAuthzServiceTestDB(t)
	mustExecAuthServiceTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'self-user', 'active'), ('u2', 'other-user', 'active')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO roles (id, key) VALUES ('r-member', 'member')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p-read', 'auth.permission.read')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u1', 'r-member')`)
	mustExecAuthServiceTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES ('r-member', 'p-read')`)

	svc, err := New(Config{SessionSecret: "test-secret", SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	svc.db = db
	svc.identity = staticIdentityRepository{info: SessionInfo{Username: "self-user"}}

	anonymous := httptest.NewRecorder()
	svc.Routes().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/authz/me", nil))
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d body=%s", anonymous.Code, anonymous.Body.String())
	}

	token, err := svc.session.Sign(SessionPayload{Username: "self-user"})
	if err != nil {
		t.Fatal(err)
	}
	request := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("X-JClaw-Session", token)
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res
	}

	allowed := request("/api/authz/me?username=other-user")
	if allowed.Code != http.StatusOK || allowed.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("allowed status=%d cache=%q body=%s", allowed.Code, allowed.Header().Get("Cache-Control"), allowed.Body.String())
	}
	var summary map[string]any
	if err := json.Unmarshal(allowed.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary["username"] != "self-user" || strings.Contains(allowed.Body.String(), "other-user") {
		t.Fatalf("query parameter escaped current-user boundary: %s", allowed.Body.String())
	}
	for _, field := range []string{"direct_grants", "direct_denies"} {
		value, found := summary[field]
		if !found {
			t.Fatalf("access-scope response omitted %q: %s", field, allowed.Body.String())
		}
		if _, ok := value.([]any); !ok {
			t.Fatalf("access-scope response field %q=%T, want array", field, value)
		}
		if len(value.([]any)) != 0 {
			t.Fatalf("access-scope response field %q=%v, want no direct overrides", field, value)
		}
	}
	for _, forbidden := range []string{"session_id", "device_id", "mattermost_token", "password", "cookie"} {
		if _, found := summary[forbidden]; found {
			t.Fatalf("sensitive field %q leaked: %s", forbidden, allowed.Body.String())
		}
	}

	mustExecAuthServiceTest(t, db, `INSERT INTO user_permission_overrides (user_id, permission_id, effect) VALUES ('u1', 'p-read', 'deny')`)
	revoked := request("/api/authz/me")
	if revoked.Code != http.StatusForbidden || !strings.Contains(revoked.Body.String(), "auth.permission.read required") {
		t.Fatalf("revoked status=%d body=%s", revoked.Code, revoked.Body.String())
	}
}
