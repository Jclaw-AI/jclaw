package auth

import (
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
)

var authAgentCatalog = buildAuthAgentContract()

func AgentContractOperations() []appcontract.Operation { return authAgentCatalog.Operations() }

type agentAuthzSummary struct {
	Authenticated    bool                            `json:"authenticated"`
	Username         string                          `json:"username"`
	Roles            []string                        `json:"roles"`
	Permissions      []string                        `json:"permissions"`
	DirectGrants     []string                        `json:"direct_grants"`
	DirectDenies     []string                        `json:"direct_denies"`
	PermissionGroups []platformauthz.PermissionGroup `json:"permission_groups"`
	OrgScope         OrgScopeSummary                 `json:"org_scope"`
	ScopeMode        string                          `json:"scope_mode"`
}

func buildAuthAgentContract() *appcontract.Catalog {
	catalog := appcontract.MustNew(authBaseManifest(), appcontract.Options{
		Title:       "JClaw Identity Access Actions",
		Description: "Current-user identity, permission and organization-scope reads.",
		Version:     "1.1.0",
	})
	catalog.MustAddSkill(appcontract.Skill{
		ID: "identity-access", Name: "身份与权限范围", Domain: "identity", Version: 1,
		Description:  "查询当前登录用户自己的角色、有效权限和组织可见范围。",
		Instructions: "只陈述接口返回的当前用户权限事实；权限列表中没有的能力不得推断为允许，也不得查询其他用户的权限。",
		Aliases:      []string{"我的权限", "访问范围", "组织范围", "我能看谁", "我能做什么"},
		Examples:     []string{"我现在有哪些权限", "我能看到哪些人的数据", "说明我的角色和组织管理范围"},
		AntiExamples: []string{"查询张三有哪些权限", "给我增加管理员权限", "修改员工角色", "我现在有哪些群聊和私聊"},
	})
	appcontract.MustRegister[appcontract.NoBody, agentAuthzSummary](catalog, appcontract.Operation{
		ID: "get_my_access_scope", Method: http.MethodGet, Path: "/api/authz/me",
		Summary:            "查询我的权限范围",
		Description:        "返回当前签名会话对应用户自己的角色、有效权限、直接授权或拒绝以及组织可见范围；不接受目标用户参数。",
		RequiredPermission: "auth.permission.read", ReadOnly: true, Idempotent: true,
		VoiceEnabled: true, ChatEnabled: true, TimeoutMS: 5000, CacheTTLSeconds: 0,
		Capability: appcontract.Capability{
			Kind: "query", Domain: "identity", RiskLevel: "low", ConfirmationPolicy: "never",
			SemanticSummary: "查询当前登录用户自己的角色、有效权限和组织可见范围。",
			SkillID:         "identity-access", SkillPriority: 110,
			Aliases:      []string{"我的权限", "我的访问范围", "我的组织范围", "我能看哪些人"},
			Examples:     []string{"我现在有哪些权限", "我能看到哪些人的数据", "我的角色和管理范围是什么"},
			AntiExamples: []string{"查询张三的权限", "修改我的权限", "查看权限字典", "我现在有哪些群聊和私聊"},
		},
		ResponseDescription: "当前用户自己的权威权限与组织范围摘要",
	})
	return catalog
}
