package people

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

const peopleFileTestSubX = "11111111-1111-4111-8111-111111111111"

var peopleFileTestSamCompany = peopleFileTestSubX

func TestCompanyBoundaryAvatars(t *testing.T) {
	dir := t.TempDir()
	avatarDir := filepath.Join(dir, "avatars")
	if err := os.MkdirAll(avatarDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "sam", "boss"} {
		if err := os.WriteFile(filepath.Join(avatarDir, name+".png"), []byte("png"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	employees := filepath.Join(dir, "employees.json")
	if err := os.WriteFile(employees, []byte(`{
		"alice":{"display_name":"Alice","active":true,"avatar_ext":"png","avatar_updated_at":"2026-10-07T00:00:00+09:00"},
		"sam":{"display_name":"Sam","active":true,"avatar_ext":"png","avatar_updated_at":"2026-10-07T00:00:00+09:00"},
		"boss":{"display_name":"Boss","active":true,"avatar_ext":"png","avatar_updated_at":"2026-10-07T00:00:00+09:00"}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{SessionSecret: "test-secret", EmployeesFile: employees, AvatarDir: avatarDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.boundary = orgboundary.NewStatic(
		map[string]string{"alice": orgboundary.HQCompanyID, "boss": orgboundary.HQCompanyID, "sam": peopleFileTestSamCompany},
		[]orgboundary.Company{{ID: peopleFileTestSubX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v orgboundary.Viewer) bool { return v.Username == "boss" })
	call := func(user, target string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		addPeopleSession(t, req, user, "system_user")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}

	if _, body := call("alice", "/api/me/avatars"); !strings.Contains(body, `"alice"`) || strings.Contains(body, `"sam"`) {
		t.Fatalf("头像列表不应含别家公司的人: %s", body)
	}
	if _, body := call("boss", "/api/me/avatars"); !strings.Contains(body, `"sam"`) {
		t.Fatalf("对照组:view_all 的头像列表含 sam: %s", body)
	}
	if code, _ := call("alice", "/api/me/avatar?user=sam"); code == http.StatusOK {
		t.Fatalf("单张取别家公司的人的头像不应成功: %d", code)
	}
	if code, _ := call("alice", "/api/me/avatar?user=alice"); code != http.StatusOK {
		t.Fatalf("对照组:取自己的头像应成功: %d", code)
	}
}
