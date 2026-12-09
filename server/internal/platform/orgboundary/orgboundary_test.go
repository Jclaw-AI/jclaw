package orgboundary

import (
	"context"
	"sort"
	"testing"
)

const subX = "11111111-1111-4111-8111-111111111111"

func fixture() *Resolver {
	return NewStatic(map[string]string{
		"s1": subX, "s2": subX, "sceo": subX,
		"h1": HQCompanyID, "h2": HQCompanyID, "boss": HQCompanyID,
	}, []Company{{ID: subX, Code: "subx", Name: "子公司X", Kind: "subsidiary"}},
		func(v Viewer) bool { return v.Username == "boss" })
}

func sortedKeys(m map[string]struct{}) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestVisibleCompanyUsernames(t *testing.T) {
	r := fixture()
	ctx := context.Background()
	cases := []struct {
		viewer string
		roles  string
		want   []string
	}{
		{"s1", "member", []string{"s1", "s2", "sceo"}},
		{"sceo", "ceo", []string{"s1", "s2", "sceo"}},
		{"h1", "member", []string{"boss", "h1", "h2"}},
		{"boss", "boss", nil},
		{"newbie", "member", []string{"boss", "h1", "h2", "newbie"}},
	}
	for _, c := range cases {
		got, err := r.VisibleCompanyUsernames(ctx, Viewer{Username: c.viewer, Roles: c.roles})
		if err != nil {
			t.Fatal(err)
		}
		if c.want == nil {
			if got != nil {
				t.Errorf("%s 应不限(nil),实际 %v", c.viewer, sortedKeys(got))
			}
			continue
		}
		if got == nil {
			t.Errorf("%s 应限本公司,实际不限", c.viewer)
			continue
		}
		if g := sortedKeys(got); len(g) != len(c.want) || func() bool {
			for i := range g {
				if g[i] != c.want[i] {
					return true
				}
			}
			return false
		}() {
			t.Errorf("%s 可见 = %v,want %v", c.viewer, g, c.want)
		}
	}
}

func TestAllowsAndSameCompany(t *testing.T) {
	r := fixture()
	ctx := context.Background()
	check := func(viewer, target string, want bool) {
		t.Helper()
		got, err := r.Allows(ctx, Viewer{Username: viewer}, target)
		if err != nil || got != want {
			t.Errorf("Allows(%s→%s) = %v err=%v,want %v", viewer, target, got, err, want)
		}
	}
	check("s1", "h1", false)
	check("s1", "s2", true)
	check("h1", "s1", false)
	check("sceo", "h1", false)
	check("boss", "s1", true)
	check("S1", "s2", true)
	check("h1", "h1", true)
	if same, _ := r.SameCompany(ctx, "s1", "sceo"); !same {
		t.Error("s1 与 sceo 同公司")
	}
	if same, _ := r.SameCompany(ctx, "s1", "boss"); same {
		t.Error("s1 与 boss 不同公司(boss 的 view_all 不改变他的公司归属)")
	}
	filtered, _ := r.FilterUsernames(ctx, Viewer{Username: "s1"}, []string{"h1", "s2", "boss", "sceo"})
	if len(filtered) != 2 || filtered[0] != "s2" || filtered[1] != "sceo" {
		t.Errorf("FilterUsernames 应保序只留本公司: %v", filtered)
	}
	if c, _ := r.CompanyOf(ctx, "s2"); c.Code != "subx" || c.Kind != "subsidiary" {
		t.Errorf("CompanyOf(s2) = %+v", c)
	}
	if c, _ := r.CompanyOf(ctx, "nobody"); c.ID != HQCompanyID {
		t.Errorf("不认识的人应归本部: %+v", c)
	}
}

func TestNilDBIsSingleCompany(t *testing.T) {
	r := New(nil)
	ctx := context.Background()
	if v, err := r.VisibleCompanyUsernames(ctx, Viewer{Username: "anyone"}); err != nil || v != nil {
		t.Fatalf("无库时应不限: %v %v", v, err)
	}
	if ok, _ := r.Allows(ctx, Viewer{Username: "a"}, "b"); !ok {
		t.Fatal("无库时所有人同一家公司")
	}
}

func TestForbiddenBody(t *testing.T) {
	b := ForbiddenBody("")
	if b["error"] != "cross_company_forbidden" || b["message"] == "" {
		t.Fatalf("越界响应体 = %v", b)
	}
}
