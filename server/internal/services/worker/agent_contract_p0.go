package worker

import (
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
)

type listAnnouncementsInput struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"最多返回条数，默认 20" jclaw:"minimum=1,maximum=100"`
	Cursor string `json:"cursor,omitempty" jsonschema:"上页返回的 next_cursor；首次省略"`
}

func registerWorkerP0Operations(catalog *appcontract.Catalog) {
	catalog.MustAddSkill(appcontract.Skill{
		ID: "company-announcements", Name: "公司公告", Domain: "work", Version: 1,
		Description:  "读取公司公告栏里已发布、未过期的公司公告（行政或管理层发布的通知）。",
		Instructions: "公司公告不是 JClaw 功能更新（company_updates），也不是聊天群公告（get_group_announcement）。只复述公告原文中的事实，正文较长时先给标题和要点。",
		Aliases:      []string{"公司公告", "公告栏", "公司通知", "行政通知", "最新公告"},
		Examples:     []string{"公司最近有什么公告", "看看公告栏", "把最新那条公司公告的全文给我"},
		AntiExamples: []string{"JClaw 最近更新了什么功能", "这个群的群公告是什么", "发布一条公告", "我有哪些未读通知"},
	})

	createTask := workerAction(
		"create_my_task", http.MethodPost, "/api/agent-actions/tasks", "新建任务",
		"新建一项普通任务，负责人是自己或一位同事；与 App「派任务」同一套权限（worker.task.create 加本人 / 团队 / 全公司派单范围）。指派给别人前必须先用 find_assignable_person 查到并确认负责人账号，不得猜账号；负责人省略表示建给自己。标题、负责人、截止时间不明确时先追问。给自己排日期或工时的（如「帮我写个任务，8 小时」）优先用 create_my_plan_item（没有派任务权限的员工只能用它）；本工具建给自己且带日期或工时时同样进本人当天的计划草稿，之后可用 submit_my_week_plan 提交审核。",
		"给自己新建任务，或把任务指派给有权派单的同事。", "medium", "worker.task.create",
		[]string{"新建任务", "建个任务", "派任务", "给同事派任务", "添加待办"},
		[]string{"帮我建个任务：周五前整理客户合同", "给李四派个任务，明天下午五点前把报价单发给客户"},

		[]string{"tasks", "plans", "notifications"}, "delete_visible_task",
	)
	createTask.Impact = "负责人是你本人且带日期或工时时，进入你当天的计划草稿；负责人不是你本人时，会推送通知给负责人"
	createTask.VoiceEnabled = false
	createTask.Capability.SkillPriority = 117
	createTask.Capability.AntiExamples = []string{"在本周计划里加一项", "把通话行动项建成任务", "查询我的任务", "把任务标记完成"}
	appcontract.MustRegister[createMyTaskInput, map[string]any](catalog, createTask)

	listAnnouncements := workerReadOperation(
		"list_announcements", "/api/announcements", "查询公司公告",
		"列出公司公告栏中已发布、未过期、当前用户所在公司可见的公告，置顶在前、再按发布时间倒序；有 next_cursor 时可继续翻页。公司公告是行政或管理层发布的通知；JClaw 产品功能更新请用 company_updates，聊天群公告请用 get_group_announcement。",
		"查询公司公告栏里已发布的公司公告标题、发布时间和正文。",
		"worker.tasks", 108, 60,
		[]string{"公司公告", "公告栏", "公司通知", "最新公告"},
		[]string{"公司最近有什么公告", "看看公告栏", "最近有没有新的公司通知"},
		[]string{"JClaw 最近更新了什么功能", "这个群的群公告是什么", "发布一条公告", "我有哪些未读通知"},
	)
	listAnnouncements.VoiceEnabled = false
	listAnnouncements.Capability.SkillID = "company-announcements"
	appcontract.MustRegister[listAnnouncementsInput, map[string]any](catalog, listAnnouncements)

	getAnnouncement := withPathParameter(workerReadOperation(
		"get_announcement", "/api/announcements/{announcement_id}", "读取公司公告全文",
		"按 list_announcements 返回的 id 读取一条公司公告的完整正文；草稿、已撤回、已过期或不在本公司范围的公告按不存在处理。",
		"读取一条公司公告的完整正文和发布时间。",
		"worker.tasks", 107, 60,
		[]string{"公告全文", "公告正文", "公司公告原文"},
		[]string{"把最新那条公司公告的全文给我", "打开公告栏置顶那条公告"},
		[]string{"群公告", "JClaw 更新说明", "撤回公告"},
	), "announcement_id", "list_announcements 返回的公告 id")
	getAnnouncement.VoiceEnabled = false
	getAnnouncement.Capability.SkillID = "company-announcements"
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, getAnnouncement)
}
