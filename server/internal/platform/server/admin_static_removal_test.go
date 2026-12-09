package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminStaticEntryUnregistered(t *testing.T) {
	f := &Frontend{root: t.TempDir()}
	mux := http.NewServeMux()
	f.Register(mux)
	for _, path := range []string{"/admin", "/admin/"} {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404 (老后台入口应已删,由 nginx 302)", path, res.Code)
		}
	}

	for _, p := range f.Patterns() {
		if p == "/admin" || p == "/admin/" {
			t.Fatalf("Patterns 仍含 %q", p)
		}
	}
}

func TestNormalizeUIPathPassesThroughAdminTabs(t *testing.T) {
	cases := map[string]string{
		"/vue/admin?tab=authz":       "/management/admin?tab=authz",
		"/vue/admin?tab=apps":        "/management/admin?tab=apps",
		"/vue/admin?tab=org":         "/management/admin?tab=org",
		"/vue/admin?tab=llm-control": "/management/admin?tab=llm-control",
		"/vue/admin":                 "/management/admin",

		"/vue/chat": "/management/chat",
	}
	for in, want := range cases {
		if got := normalizeUIPath(in); got != want {
			t.Fatalf("normalizeUIPath(%q) = %q, want %q", in, got, want)
		}
	}

	for _, in := range []string{"/vue/admin?tab=authz", "/vue/admin/authz"} {
		if strings.Contains(normalizeUIPath(in), "/management/admin/authz") {
			t.Fatalf("normalizeUIPath(%q) 仍改写成独立 authz 路由", in)
		}
	}
}
