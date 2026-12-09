package authz

import "sort"

type Permission struct {
	Key         string `json:"key"`
	Service     string `json:"service"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type PermissionGroup struct {
	Service     string       `json:"service"`
	Permissions []Permission `json:"permissions"`
}

type Role struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
}

var permissionCatalog = []Permission{
	{Key: "auth.login", Service: "auth", Name: "登录", Description: "兼容旧 manifest 登录权限"},
	{Key: "auth.session", Service: "auth", Name: "会话", Description: "兼容旧 manifest 会话权限"},
	{Key: "auth.session.read", Service: "auth", Name: "读取会话", Description: "查看自己的登录态和身份摘要"},
	{Key: "auth.user.read", Service: "auth", Name: "查看用户", Description: "查看 JClaw 用户账号"},
	{Key: "auth.user.write", Service: "auth", Name: "管理用户", Description: "启用、禁用或维护 JClaw 用户账号"},
	{Key: "auth.role.read", Service: "auth", Name: "查看角色", Description: "查看角色和权限配置"},
	{Key: "auth.role.write", Service: "auth", Name: "管理角色", Description: "新增、修改、删除角色"},
	{Key: "auth.permission.read", Service: "auth", Name: "查看权限", Description: "查看当前账号权限摘要"},
	{Key: "auth.permission.assign", Service: "auth", Name: "分配权限", Description: "给角色分配权限或给用户分配角色"},

	{Key: "announcement.publish", Service: "worker", Name: "发布公告", Description: "创建、编辑、撤回公告栏公告；发布时会给全员推送"},
	{Key: "authz.read", Service: "auth", Name: "查看权限", Description: "兼容旧权限查询 key"},
	{Key: "authz.write", Service: "auth", Name: "管理权限", Description: "兼容旧权限管理 key"},

	{Key: "people.read", Service: "people", Name: "查看员工", Description: "兼容旧员工读取 key"},
	{Key: "people.write", Service: "people", Name: "编辑员工", Description: "兼容旧员工编辑 key"},
	{Key: "people.employee.read", Service: "people", Name: "查看员工", Description: "查看员工档案和通讯录"},
	{Key: "people.employee.write", Service: "people", Name: "编辑员工", Description: "创建、更新、停用员工档案"},
	{Key: "people.department.read", Service: "people", Name: "查看组织", Description: "查看部门和汇报关系"},
	{Key: "people.department.write", Service: "people", Name: "维护组织", Description: "维护部门和汇报关系"},
	{Key: "people.avatar.read", Service: "people", Name: "查看头像", Description: "查看员工头像"},
	{Key: "people.avatar.write", Service: "people", Name: "管理头像", Description: "上传或调整员工头像"},

	{Key: "worker.tasks", Service: "worker", Name: "任务", Description: "兼容旧任务菜单 key"},
	{Key: "worker.reminders", Service: "worker", Name: "提醒", Description: "兼容旧提醒菜单 key"},
	{Key: "worker.push", Service: "worker", Name: "推送配置", Description: "兼容旧推送配置 key"},
	{Key: "worker.task.read", Service: "worker", Name: "查看任务", Description: "查看自己可见范围内的任务"},
	{Key: "worker.task.create", Service: "worker", Name: "创建任务", Description: "创建任务或触发任务拆解"},
	{Key: "worker.task.assign_self", Service: "worker", Name: "分派给自己", Description: "只能把任务分派给自己"},
	{Key: "worker.task.assign_team", Service: "worker", Name: "分派给团队", Description: "把任务分派给直属团队成员"},
	{Key: "worker.task.assign_all", Service: "worker", Name: "分派给全员", Description: "把任务分派给任意员工"},
	{Key: "worker.task.manage_own", Service: "worker", Name: "管理自己任务", Description: "处理自己相关任务"},
	{Key: "worker.task.manage_team", Service: "worker", Name: "管理团队任务", Description: "处理团队范围内任务"},
	{Key: "worker.task.manage_all", Service: "worker", Name: "管理全部任务", Description: "处理全部任务"},
	{Key: "worker.reminder.read", Service: "worker", Name: "查看提醒", Description: "查看提醒"},
	{Key: "worker.reminder.write", Service: "worker", Name: "管理提醒", Description: "创建或更新提醒"},
	{Key: "worker.approval.read", Service: "worker", Name: "查看审批", Description: "查看审批"},
	{Key: "worker.approval.write", Service: "worker", Name: "处理审批", Description: "创建或处理审批"},
	{Key: "worker.push.manage", Service: "worker", Name: "管理推送", Description: "维护推送设备和推送配置"},
	{Key: "tasks.create", Service: "worker", Name: "创建任务", Description: "兼容旧任务创建 key"},
	{Key: "tasks.assign.self", Service: "worker", Name: "分派给自己", Description: "兼容旧任务自分派 key"},
	{Key: "tasks.assign.direct_reports", Service: "worker", Name: "分派给直属下属", Description: "兼容旧任务团队分派 key"},
	{Key: "tasks.assign.all", Service: "worker", Name: "分派给全员", Description: "兼容旧任务全员分派 key"},
	{Key: "tasks.manage.own", Service: "worker", Name: "管理自己任务", Description: "兼容旧任务个人管理 key"},
	{Key: "tasks.manage.all", Service: "worker", Name: "管理全部任务", Description: "兼容旧任务全局管理 key"},

	{Key: "chat.read", Service: "chat", Name: "查看聊天", Description: "查看聊天频道和消息"},
	{Key: "chat.message.send", Service: "chat", Name: "发送消息", Description: "发送聊天消息"},
	{Key: "chat.channel.manage", Service: "chat", Name: "管理频道", Description: "创建频道或维护频道绑定"},
	{Key: "chat.file.upload", Service: "chat", Name: "上传聊天文件", Description: "在聊天中上传图片、视频或文件"},
	{Key: "chat.admin", Service: "chat", Name: "聊天管理", Description: "聊天服务管理员能力"},

	{Key: "call.use", Service: "call", Name: "使用通话", Description: "发起和接听通话"},
	{Key: "call.history.read", Service: "call", Name: "查看通话记录", Description: "查看通话历史"},
	{Key: "call.recording", Service: "call", Name: "通话录制", Description: "兼容旧通话录制 key"},
	{Key: "call.recording.read", Service: "call", Name: "查看录制", Description: "查看通话录制"},
	{Key: "call.recording.manage", Service: "call", Name: "管理录制", Description: "管理通话录制"},
	{Key: "call.admin", Service: "call", Name: "通话管理", Description: "通话服务管理员能力"},

	{Key: "resource.read", Service: "resource", Name: "查看资料", Description: "兼容旧资料库读取 key"},
	{Key: "resource.file.read", Service: "resource", Name: "查看文件", Description: "查看资料库文件"},
	{Key: "resource.file.upload", Service: "resource", Name: "上传文件", Description: "上传资料库文件"},
	{Key: "resource.file.delete", Service: "resource", Name: "删除文件", Description: "删除资料库文件"},
	{Key: "resource.file.manage_acl", Service: "resource", Name: "管理文件权限", Description: "维护资料库文件 ACL"},
	{Key: "resource.system_docs.read", Service: "resource", Name: "查看系统文档", Description: "查看系统文档和发布说明"},

	{Key: "resource.system_docs.write", Service: "resource", Name: "编辑系统文档", Description: "新建、修改、删除系统文档与发布说明；状态为已发布时会给全员推送"},
	{Key: "resource.admin", Service: "resource", Name: "资料库管理", Description: "资料库管理员能力"},
	{Key: "resources.read.all", Service: "resource", Name: "查看全部资料", Description: "兼容旧资料全量读取 key"},

	{Key: "auth.session.read", Service: "activity", Name: "查看自己活动", Description: "兼容旧 authz 个人活动 key"},
	{Key: "worker.team.view", Service: "worker", Name: "查看团队", Description: "查看团队成员的任务和计划"},
	{Key: "worker.plan.dept_view", Service: "worker", Name: "查看本部门计划", Description: "查看本部门同事的计划和任务完成情况"},

	{Key: "admin.settings", Service: "admin", Name: "系统设置", Description: "兼容旧系统设置 key"},
	{Key: "admin.logs", Service: "admin", Name: "查看日志", Description: "兼容旧日志 key"},
	{Key: "admin.audit", Service: "admin", Name: "审计事件", Description: "兼容旧审计 key"},
	{Key: "admin.system.read", Service: "admin", Name: "查看系统", Description: "查看系统状态和配置"},
	{Key: "admin.system.write", Service: "admin", Name: "管理系统", Description: "修改系统配置"},
	{Key: "admin.holidays.read", Service: "admin", Name: "查看节假日", Description: "查看全员适用的节假日安排"},
	{Key: "admin.audit.view", Service: "admin", Name: "查看审计", Description: "查看审计事件"},

	{Key: "admin.console.enter", Service: "admin", Name: "进入管理后台", Description: "进入 /management 管理后台;GET /api/menu?surface=web-admin 需要它"},
	{Key: "admin.logs.view", Service: "admin", Name: "查看日志", Description: "查看服务日志"},
	{Key: "admin.skills.manage", Service: "admin", Name: "管理关键词", Description: "维护员工关键词标签与标签映射"},

	{Key: "org.company.view_all", Service: "people", Name: "查看全部公司", Description: "跨公司(本部 / 分公司 / 子公司)查看全部人员;没有此权限只看本公司"},
	{Key: "audit.view", Service: "admin", Name: "查看审计", Description: "兼容旧权限检查 key"},

	{Key: "ai.models", Service: "ai", Name: "模型列表", Description: "兼容旧 AI 模型 key"},
	{Key: "ai.models.read", Service: "ai", Name: "查看模型", Description: "查看 AI 模型列表"},
	{Key: "ai.upstream.manage", Service: "ai", Name: "管理上游", Description: "维护 AI 上游配置"},
}

var roleDefinitions = []Role{
	{Key: "super_admin", Name: "超级管理员", Description: "JClaw 最高管理员，拥有所有权限"},
	{Key: "boss", Name: "老板/经营层", Description: "全公司业务视角和核心管理权限"},
	{Key: "ceo", Name: "CEO（兼容）", Description: "兼容旧 role=ceo，权限等同 boss"},
	{Key: "manager", Name: "主管", Description: "团队范围管理权限"},
	{Key: "member", Name: "普通员工", Description: "普通员工基础权限"},
	{Key: "bot", Name: "系统机器人", Description: "系统机器人或自动化账号"},
}

var defaultRolePermissions = map[string][]string{
	"super_admin": allPermissionKeysExcept(),
	"boss": {
		"auth.session", "auth.session.read", "auth.permission.read", "authz.read",
		"people.read", "people.write", "people.employee.read", "people.employee.write", "people.department.read", "people.department.write", "people.avatar.read", "people.avatar.write",
		"worker.tasks", "worker.reminders", "worker.task.read", "worker.task.create", "worker.task.assign_self", "worker.task.assign_team", "worker.task.assign_all", "worker.task.manage_own", "worker.task.manage_team", "worker.task.manage_all", "worker.reminder.read", "worker.reminder.write", "worker.approval.read", "worker.approval.write",
		"tasks.create", "tasks.assign.all", "tasks.manage.all",
		"chat.read", "chat.message.send", "chat.channel.manage", "chat.file.upload",
		"call.use", "call.history.read", "call.recording", "call.recording.read",
		"resource.read", "resource.file.read", "resource.file.upload", "resource.file.delete", "resource.file.manage_acl", "resource.system_docs.read", "resource.system_docs.write", "resources.read.all",
		"auth.session.read", "worker.team.view",

		"audit.view",
		"admin.holidays.read",
		"admin.console.enter",
		"ai.models", "ai.models.read",
	},
	"ceo": {
		"auth.session", "auth.session.read", "auth.permission.read", "authz.read",
		"people.read", "people.write", "people.employee.read", "people.employee.write", "people.department.read", "people.department.write", "people.avatar.read", "people.avatar.write",
		"worker.tasks", "worker.reminders", "worker.task.read", "worker.task.create", "worker.task.assign_self", "worker.task.assign_team", "worker.task.assign_all", "worker.task.manage_own", "worker.task.manage_team", "worker.task.manage_all", "worker.reminder.read", "worker.reminder.write", "worker.approval.read", "worker.approval.write",
		"tasks.create", "tasks.assign.all", "tasks.manage.all",
		"chat.read", "chat.message.send", "chat.channel.manage", "chat.file.upload",
		"call.use", "call.history.read", "call.recording", "call.recording.read",
		"resource.read", "resource.file.read", "resource.file.upload", "resource.file.delete", "resource.file.manage_acl", "resource.system_docs.read", "resource.system_docs.write", "resources.read.all",
		"auth.session.read", "worker.team.view",

		"audit.view",
		"admin.holidays.read",
		"admin.console.enter",
		"ai.models", "ai.models.read",
	},
	"manager": {
		"auth.session", "auth.session.read", "auth.permission.read", "authz.read",
		"people.read", "people.employee.read", "people.department.read", "people.avatar.read",
		"worker.tasks", "worker.reminders", "worker.task.read", "worker.task.create", "worker.task.assign_self", "worker.task.assign_team", "worker.task.manage_own", "worker.task.manage_team", "worker.reminder.read", "worker.reminder.write", "worker.approval.read", "worker.approval.write",
		"tasks.create", "tasks.assign.direct_reports", "tasks.manage.own",
		"chat.read", "chat.message.send", "chat.file.upload",
		"call.use", "call.history.read",
		"resource.read", "resource.file.read", "resource.file.upload", "resource.system_docs.read",
		"auth.session.read", "worker.team.view",
		"ai.models", "ai.models.read",
		"admin.holidays.read",
		"admin.console.enter",
	},
	"member": {
		"auth.session", "auth.session.read", "auth.permission.read", "authz.read",
		"people.read", "people.employee.read", "people.avatar.read",
		"worker.tasks", "worker.reminders", "worker.task.read", "worker.task.manage_own", "worker.reminder.read",
		"tasks.manage.own",
		"chat.read", "chat.message.send", "chat.file.upload",
		"call.use", "call.history.read",
		"resource.read", "resource.file.read", "resource.file.upload", "resource.system_docs.read",
		"auth.session.read",
		"ai.models", "ai.models.read",
		"admin.holidays.read",
	},
	"bot": {
		"auth.session", "auth.session.read",
		"chat.message.send",
		"worker.task.read",
	},
}

func Permissions() []Permission {
	out := append([]Permission(nil), permissionCatalog...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service == out[j].Service {
			return out[i].Key < out[j].Key
		}
		return out[i].Service < out[j].Service
	})
	return out
}

func Roles() []Role {
	out := make([]Role, 0, len(roleDefinitions))
	for _, role := range roleDefinitions {
		cp := role
		cp.Permissions = DefaultPermissionsForRole(role.Key)
		out = append(out, cp)
	}
	return out
}

func DefaultPermissionsForRole(role string) []string {
	return uniqueKeys(defaultRolePermissions[normalizeKey(role)])
}

func DefaultPermissionsForRoles(roles []string) []string {
	out := []string{}
	for _, role := range roles {
		out = append(out, DefaultPermissionsForRole(role)...)
	}
	return uniqueKeys(out)
}

func IsKnownRole(role string) bool {
	role = normalizeKey(role)
	for _, item := range roleDefinitions {
		if item.Key == role {
			return true
		}
	}
	return false
}

func PermissionDetails(keys []string) []Permission {
	byKey := map[string]Permission{}
	for _, item := range permissionCatalog {
		byKey[item.Key] = item
	}
	out := make([]Permission, 0, len(keys))
	for _, key := range uniqueKeys(keys) {
		if item, ok := byKey[key]; ok {
			out = append(out, item)
			continue
		}
		out = append(out, Permission{
			Key:     key,
			Service: serviceFromKey(key),
			Name:    key,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Service == out[j].Service {
			return out[i].Key < out[j].Key
		}
		return out[i].Service < out[j].Service
	})
	return out
}

func GroupPermissions(keys []string) []PermissionGroup {
	details := PermissionDetails(keys)
	groups := []PermissionGroup{}
	index := map[string]int{}
	for _, item := range details {
		service := item.Service
		if service == "" {
			service = serviceFromKey(item.Key)
		}
		pos, ok := index[service]
		if !ok {
			pos = len(groups)
			index[service] = pos
			groups = append(groups, PermissionGroup{Service: service})
		}
		groups[pos].Permissions = append(groups[pos].Permissions, item)
	}
	return groups
}

func allPermissionKeys() []string {
	out := make([]string, 0, len(permissionCatalog))
	for _, item := range permissionCatalog {
		out = append(out, item.Key)
	}
	return out
}

func allPermissionKeysExcept(excluded ...string) []string {
	denied := map[string]struct{}{}
	for _, key := range excluded {
		denied[normalizeKey(key)] = struct{}{}
	}
	out := make([]string, 0, len(permissionCatalog))
	for _, item := range permissionCatalog {
		if _, skip := denied[item.Key]; !skip {
			out = append(out, item.Key)
		}
	}
	return out
}

func uniqueKeys(values []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, value := range values {
		value = normalizeKey(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func normalizeKey(value string) string {
	out := ""
	for _, r := range value {
		switch {
		case r >= 'A' && r <= 'Z':
			out += string(r + 32)
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			continue
		default:
			out += string(r)
		}
	}
	return out
}

func serviceFromKey(key string) string {
	for i, r := range key {
		if r == '.' {
			return key[:i]
		}
	}
	return "custom"
}
