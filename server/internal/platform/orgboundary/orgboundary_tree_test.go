package orgboundary

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

const (
	treeA  = "aaaaaaaa-0000-4000-8000-00000000000a"
	treeA1 = "aaaaaaaa-0000-4000-8000-0000000000a1"
	treeB  = "bbbbbbbb-0000-4000-8000-00000000000b"
)

const treeTestCEOGrantNode = treeA

func treeFixture(t *testing.T) *Resolver {
	t.Helper()
	r, err := NewStaticTree(
		map[string]string{"hq1": HQCompanyID, "boss": HQCompanyID, "aceo": treeA, "a1": treeA1, "b1": treeB},
		[]Company{
			{ID: treeA, Code: "a", Name: "子公司A", Kind: "subsidiary"},
			{ID: treeA1, Code: "a1", Name: "分公司A1", Kind: "branch"},
			{ID: treeB, Code: "b", Name: "分公司B", Kind: "branch"},
		},
		map[string]string{treeA: HQCompanyID, treeA1: treeA, treeB: HQCompanyID},
		[]Grant{
			{Username: "aceo", CompanyID: treeTestCEOGrantNode, Level: "admin"},
			{Username: "boss", CompanyID: HQCompanyID, Level: "admin"},
		},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTreeSubtreeVisibility(t *testing.T) {
	r := treeFixture(t)
	ctx := context.Background()

	visible, err := r.VisibleCompanyUsernames(ctx, Viewer{Username: "aceo"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sortedKeys(visible), ","); got != "a1,aceo" {
		t.Fatalf("子公司社长应看到本节点 + 授权子树(A1),看不到本部和平级 B, got %s", got)
	}
	visible, _ = r.VisibleCompanyUsernames(ctx, Viewer{Username: "a1"})
	if got := strings.Join(sortedKeys(visible), ","); got != "a1" {
		t.Fatalf("A1 普通员工只看本节点(不往上看到 A), got %s", got)
	}
	if visible, _ := r.VisibleCompanyUsernames(ctx, Viewer{Username: "boss"}); visible != nil {
		t.Fatalf("根授权 = 不限, got %v", sortedKeys(visible))
	}
	if all, _ := r.CanSeeAllCompanies(ctx, Viewer{Username: "boss"}); !all {
		t.Fatal("根授权持有人应 CanSeeAllCompanies(没有旧权限位也一样)")
	}
	if holds, _ := r.HoldsViewAll(ctx, "boss"); !holds {
		t.Fatal("根授权持有人应 HoldsViewAll")
	}
	if holds, _ := r.HoldsViewAll(ctx, "aceo"); holds {
		t.Fatal("子树授权不是 view_all")
	}

	for _, c := range []struct {
		viewer, target string
		want           bool
	}{
		{"aceo", "a1", true},
		{"a1", "aceo", false},
		{"aceo", "b1", false},
		{"aceo", "hq1", false},
		{"b1", "a1", false},
		{"boss", "a1", true},
	} {
		if got, err := r.Allows(ctx, Viewer{Username: c.viewer}, c.target); err != nil || got != c.want {
			t.Errorf("Allows(%s, %s) = %v %v, want %v", c.viewer, c.target, got, err, c.want)
		}
	}
}

func TestTreeChatIsSymmetric(t *testing.T) {
	r := treeFixture(t)
	ctx := context.Background()
	for _, c := range []struct {
		viewer, target string
		want           bool
	}{
		{"a1", "aceo", true},
		{"aceo", "a1", true},
		{"b1", "aceo", false},
		{"aceo", "b1", false},
		{"a1", "boss", true},
		{"a1", "hq1", false},
	} {
		if got, err := r.ReachableForChat(ctx, Viewer{Username: c.viewer}, c.target); err != nil || got != c.want {
			t.Errorf("ReachableForChat(%s, %s) = %v %v, want %v", c.viewer, c.target, got, err, c.want)
		}
	}
	visible, err := r.ChatVisibleUsernames(ctx, Viewer{Username: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sortedKeys(visible), ","); got != "a1,aceo,boss" {
		t.Fatalf("A1 员工的沟通名单 = 本节点 + 覆盖 A1 的人, got %s", got)
	}

	got, err := r.FilterAudience(ctx, "a1", []string{"aceo", "b1", "boss", "hq1"})
	if err != nil || strings.Join(got, ",") != "aceo,boss" {
		t.Fatalf("关于 a1 的推送只给覆盖 A1 的人, got %v %v", got, err)
	}
	got, err = r.FilterAudienceForChat(ctx, "aceo", []string{"a1", "b1", "hq1"})
	if err != nil || strings.Join(got, ",") != "a1" {
		t.Fatalf("aceo 的在线状态推给它覆盖的 A1, got %v %v", got, err)
	}
}

func TestTreeQueries(t *testing.T) {
	r := treeFixture(t)
	ctx := context.Background()
	if root, _ := r.RootID(ctx); root != HQCompanyID {
		t.Fatalf("root = %s", root)
	}
	if got, _ := r.AncestorsOf(ctx, treeA1); !reflect.DeepEqual(got, []string{treeA1, treeA, HQCompanyID}) {
		t.Fatalf("AncestorsOf(A1) = %v", got)
	}
	if le, _ := r.LegalEntityOf(ctx, treeA1); le.ID != treeA {
		t.Fatalf("分公司 A1 的法人应是上级子公司 A, got %+v", le)
	}
	if le, _ := r.LegalEntityOf(ctx, treeB); le.ID != HQCompanyID {
		t.Fatalf("分公司 B 的法人应是本部, got %+v", le)
	}
	if ok, _ := r.Covers(ctx, "aceo", treeA1); !ok {
		t.Fatal("Covers(aceo, A1)")
	}
	if ok, _ := r.Covers(ctx, "aceo", treeB); ok {
		t.Fatal("Covers(aceo, B) 不应成立")
	}
	if got, _ := r.CoveringUsernames(ctx, treeA1); strings.Join(got, ",") != "aceo,boss" {
		t.Fatalf("CoveringUsernames(A1) = %v", got)
	}
}

func TestTreeRejectsCycleAndSecondRoot(t *testing.T) {
	if _, err := NewStaticTree(nil, nil, map[string]string{treeA: treeB, treeB: treeA}, nil, nil); err == nil {
		t.Fatal("成环必须报错(调用方按读库失败拒绝)")
	}
	if _, err := NewStaticTree(nil, nil, map[string]string{treeA: ""}, nil, nil); err == nil {
		t.Fatal("两个根必须报错")
	}
}

func TestTreeFlatEqualsLegacy(t *testing.T) {
	ctx := context.Background()
	users := map[string]string{"s1": subX, "s2": subX, "sceo": subX, "h1": HQCompanyID, "boss": HQCompanyID, "xvip": subX, "orphan": "99999999-0000-4000-8000-000000000099"}
	viewAll := map[string]bool{"boss": true, "xvip": true}
	r := NewStatic(users, []Company{{ID: subX, Code: "subx", Kind: "subsidiary"}}, func(v Viewer) bool { return viewAll[v.Username] })
	names := []string{"s1", "s2", "sceo", "h1", "boss", "xvip", "orphan", "stranger"}
	comp := func(u string) string {
		if id, ok := users[u]; ok {
			return id
		}
		return HQCompanyID
	}
	legacyAllows := func(v, t string) bool { return v == t || comp(v) == comp(t) || viewAll[v] }
	legacyChat := func(v, t string) bool { return legacyAllows(v, t) || viewAll[t] }
	for _, v := range names {
		for _, target := range names {
			if got, _ := r.Allows(ctx, Viewer{Username: v}, target); got != legacyAllows(v, target) {
				t.Errorf("Allows(%s,%s)=%v legacy=%v", v, target, got, legacyAllows(v, target))
			}
			if got, _ := r.ReachableForChat(ctx, Viewer{Username: v}, target); got != legacyChat(v, target) {
				t.Errorf("ReachableForChat(%s,%s)=%v legacy=%v", v, target, got, legacyChat(v, target))
			}
		}
		chat, _ := r.ChatVisibleUsernames(ctx, Viewer{Username: v})
		if viewAll[v] {
			if chat != nil {
				t.Errorf("ChatVisibleUsernames(%s) 应不限", v)
			}
		} else {
			for _, target := range names {
				_, in := chat[target]

				_, known := users[target]
				want := (known && comp(target) == comp(v)) || target == v || viewAll[target]
				if in != want {
					t.Errorf("ChatVisibleUsernames(%s) ∋ %s = %v, legacy %v", v, target, in, want)
				}
			}
		}
		aud, _ := r.FilterAudience(ctx, v, names)
		chatAud, _ := r.FilterAudienceForChat(ctx, v, names)
		var wantAud, wantChatAud []string
		for _, recipient := range names {
			if comp(recipient) == comp(v) || viewAll[recipient] {
				wantAud = append(wantAud, recipient)
			}
			if viewAll[v] || comp(recipient) == comp(v) || viewAll[recipient] {
				wantChatAud = append(wantChatAud, recipient)
			}
		}
		if !reflect.DeepEqual(aud, wantAud) {
			t.Errorf("FilterAudience(%s)=%v legacy=%v", v, aud, wantAud)
		}
		if !reflect.DeepEqual(chatAud, wantChatAud) {
			t.Errorf("FilterAudienceForChat(%s)=%v legacy=%v", v, chatAud, wantChatAud)
		}
	}
}

const adminTestViewerLevel = "view"

func TestCompanyAdminScope(t *testing.T) {
	r, err := NewStaticTree(
		map[string]string{"hq1": HQCompanyID, "boss": HQCompanyID, "rootview": HQCompanyID, "bit": HQCompanyID, "aceo": treeA, "a1view": treeA1, "b1": treeB},
		[]Company{
			{ID: treeA, Code: "a", Name: "子公司A", Kind: "subsidiary"},
			{ID: treeA1, Code: "a1", Name: "分公司A1", Kind: "branch"},
			{ID: treeB, Code: "b", Name: "分公司B", Kind: "branch"},
		},
		map[string]string{treeA: HQCompanyID, treeA1: treeA, treeB: HQCompanyID},
		[]Grant{
			{Username: "aceo", CompanyID: treeA, Level: "admin"},
			{Username: "a1view", CompanyID: treeA1, Level: adminTestViewerLevel},
			{Username: "boss", CompanyID: HQCompanyID, Level: "admin"},
			{Username: "rootview", CompanyID: HQCompanyID, Level: "view"},
		},
		func(v Viewer) bool { return v.Username == "bit" },
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	scope := func(u string) (bool, []string) {
		t.Helper()
		all, ids, err := r.CompanyAdminScope(ctx, Viewer{Username: u})
		if err != nil {
			t.Fatal(err)
		}
		return all, ids
	}
	for _, u := range []string{"boss", "bit"} {
		if all, _ := scope(u); !all {
			t.Fatalf("%s 应能管整棵树", u)
		}
	}
	if all, ids := scope("aceo"); all || !reflect.DeepEqual(ids, []string{treeA, treeA1}) {
		t.Fatalf("aceo 只管 A 子树: all=%v ids=%v", all, ids)
	}
	if all, ids := scope("a1view"); all || len(ids) != 0 {
		t.Fatalf("view 授权不给管理权: all=%v ids=%v", all, ids)
	}

	if seeAll, _ := r.CanSeeAllCompanies(ctx, Viewer{Username: "rootview"}); !seeAll {
		t.Fatal("根 view 授权应能看全部")
	}
	if all, ids := scope("rootview"); all || len(ids) != 0 {
		t.Fatalf("根 view 授权不给管理权: all=%v ids=%v", all, ids)
	}
	for _, u := range []string{"hq1", "b1"} {
		if all, ids := scope(u); all || len(ids) != 0 {
			t.Fatalf("%s 没有授权,不能管任何节点: %v %v", u, all, ids)
		}
	}
	if ok, _ := r.AdminCovers(ctx, Viewer{Username: "aceo"}, treeB); ok {
		t.Fatal("aceo 不能管平级的 B")
	}
	if ok, _ := r.AdminCovers(ctx, Viewer{Username: "aceo"}, treeA1); !ok {
		t.Fatal("aceo 应能管 A1")
	}
	if got, _ := r.SubtreeOf(ctx, treeA); !reflect.DeepEqual(got, []string{treeA, treeA1}) {
		t.Fatalf("SubtreeOf(A) = %v", got)
	}
}
