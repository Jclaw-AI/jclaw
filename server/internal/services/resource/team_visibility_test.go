package resource

import "testing"

func TestTeamVisibilityWithEmptyACL(t *testing.T) {

	departments := map[string]string{"nishida": "财务部", "kita": "财务部", "tanaka": "ai部门"}
	lookup := func(owner string) string { return departments[normalizeUsername(owner)] }

	principal := func(username, department string) resourcePrincipal {
		return resourcePrincipal{
			Username:        normalizeUsername(username),
			Departments:     appendNormalizedACLValues([]string{department}),
			Active:          true,
			OwnerDepartment: lookup,
		}
	}
	teamDoc := ResourceRecord{ID: "doc-1", Owner: "nishida", Visibility: "team"}

	if !canReadResource(teamDoc, principal("kita", "财务部")) {
		t.Fatal("同部门应可读空 acl 的 team 资源")
	}

	if canReadResource(teamDoc, principal("tanaka", "AI部门")) {
		t.Fatal("异部门不该读到 team 资源")
	}

	orphanDoc := ResourceRecord{ID: "doc-2", Owner: "nobody", Visibility: "team"}
	if canReadResource(orphanDoc, principal("alsonobody", "")) {
		t.Fatal("双方部门为空时绝不能互相放行")
	}

	sharedDoc := ResourceRecord{
		ID: "doc-3", Owner: "nishida", Visibility: "team",
		ACL: map[string]any{"users": []any{"tanaka"}},
	}
	if !canReadResource(sharedDoc, principal("tanaka", "AI部门")) {
		t.Fatal("team 与 acl 名单应叠加放行")
	}

	if !canReadResource(teamDoc, principal("nishida", "财务部")) {
		t.Fatal("owner 必须可读")
	}

	blind := principal("kita", "财务部")
	blind.OwnerDepartment = nil
	if canReadResource(teamDoc, blind) {
		t.Fatal("拿不到部门目录时必须保守拒绝")
	}
}

func TestTeamVisibilityThroughInheritance(t *testing.T) {
	departments := map[string]string{"nishida": "财务部", "kita": "财务部", "tanaka": "ai部门"}
	lookup := func(owner string) string { return departments[normalizeUsername(owner)] }
	resolver := newACLResolver([]FolderRecord{
		{ID: "fld-root", Owner: "nishida", Visibility: "team"},
		{ID: "fld-child", Owner: "nishida", ParentID: "fld-root", Visibility: visibilityInherit},
	})
	doc := ResourceRecord{ID: "pdf-1", Owner: "nishida", FolderID: "fld-child", Visibility: visibilityInherit}

	kita := resourcePrincipal{
		Username: "kita", Departments: appendNormalizedACLValues([]string{"财务部"}),
		Active: true, OwnerDepartment: lookup,
	}
	if !resolver.canReadResolved(doc, kita) {
		t.Fatal("同部门应能读到继承自 team 文件夹的文档")
	}

	if canReadResource(doc, kita) {
		t.Fatal("裸判定不该放行 inherit（若这里通过说明反证失效，测试白写）")
	}

	tanaka := resourcePrincipal{
		Username: "tanaka", Departments: appendNormalizedACLValues([]string{"AI部门"}),
		Active: true, OwnerDepartment: lookup,
	}
	if resolver.canReadResolved(doc, tanaka) {
		t.Fatal("异部门不该读到")
	}
}
