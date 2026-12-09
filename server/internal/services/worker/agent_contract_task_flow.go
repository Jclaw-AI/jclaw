package worker

import (
	"encoding/json"
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
)

const taskFlowTaskIDHint = `{"resolvers":{"task_id":{"entity_type":"task","output_field":"key","required":true}}}`

func registerWorkerTaskFlowOperations(catalog *appcontract.Catalog) {
	const common = "只能处理当前用户负责、且仍在进行中的任务（与 App 任务详情里的按钮同一套权限）；必须先查到唯一任务，不能猜任务。"
	for _, item := range []struct {
		id, segment, summary, description, semantic, impact, risk string
		aliases, examples, anti                                   []string
		hints                                                     string
		register                                                  func(appcontract.Operation)
	}{
		{
			id: "reschedule_task", segment: "agent-reschedule", summary: "任务改期",
			description: "为当前用户负责的任务申请新的截止时间（计划任务可同时改到哪天、工时），确认后直接生效，任务下留一条改期评论。" + common + "用户只说「改到周五」时按当天 18:00（东京时间）填截止时间；原因至少 5 个字，没说原因先追问。",
			semantic:    "把我负责的任务申请改到新的截止日期。",
			impact:      "直接修改截止时间（计划任务同时改计划日期和工时），任务下留一条改期评论",
			risk:        "medium",
			aliases:     []string{"任务改期", "改截止日期", "任务往后挪", "推迟任务", "换个日子做"},
			examples:    []string{"把客户回访任务改到周五", "合同检查改到下周一，客户那边资料还没给"},
			anti:        []string{"把任务设为延期", "修改任务标题", "把我的周计划项改到周四", "提醒我周五做"},
			hints:       taskFlowTaskIDHint,
			register: func(op appcontract.Operation) {
				appcontract.MustRegister[rescheduleTaskInput, map[string]any](catalog, op)
			},
		},
		{
			id: "delay_task", segment: "agent-delay", summary: "报告任务延期",
			description: "报告当前用户负责的任务会晚完成：填延期说明和预计新完成时间，确认后任务直接标记为延期。" + common + "预计完成时间没说时先追问；只想换截止日期而不标延期时用 reschedule_task。",
			semantic:    "报告我负责的任务延期并给出预计新完成时间。",
			impact:      "任务直接标记为延期并更新预计完成时间，任务下留一条延期评论",
			risk:        "medium",
			aliases:     []string{"任务延期", "任务要晚点完成", "做不完了", "报延期"},
			examples:    []string{"客户回访任务要延期，预计下周三做完，客户临时改了时间", "合同检查这周做不完了，报个延期到周五"},
			anti:        []string{"这个任务卡住了", "把任务改到周五", "取消这个任务"},
			hints:       taskFlowTaskIDHint,
			register: func(op appcontract.Operation) {
				appcontract.MustRegister[delayTaskInput, map[string]any](catalog, op)
			},
		},
		{
			id: "block_task", segment: "agent-block", summary: "报告任务卡住",
			description: "报告当前用户负责的任务被卡住、推进不下去：写清卡在哪，确认后任务直接标记为卡住。" + common + "原因至少 5 个字，说不清卡在哪时先追问。",
			semantic:    "报告我负责的任务卡住了并说明原因。",
			impact:      "任务直接标记为卡住，任务下留一条评论说明原因",
			risk:        "medium",
			aliases:     []string{"任务卡住了", "任务阻塞", "推进不下去", "被卡住", "等别人"},
			examples:    []string{"这个任务卡住了，客户一直没给资料", "合同检查被卡住，法务还没回复"},
			anti:        []string{"任务要延期", "任务恢复正常了", "取消这个任务"},
			hints:       taskFlowTaskIDHint,
			register: func(op appcontract.Operation) {
				appcontract.MustRegister[blockTaskInput, map[string]any](catalog, op)
			},
		},
		{
			id: "resume_task", segment: "agent-resume", summary: "任务恢复正常",
			description: "把当前用户负责、之前报过延期或卡住的任务恢复为正常推进，" + common + "确认后立即生效。",
			semantic:    "把我负责的延期或卡住任务恢复为正常状态。",
			impact:      "直接把任务恢复为正常推进；任务下会留一条「恢复正常」评论",
			risk:        "low",
			aliases:     []string{"任务恢复正常", "不卡了", "解除阻塞", "任务继续推进"},
			examples:    []string{"客户回访任务恢复正常了", "合同检查不卡了，资料已经到了"},
			anti:        []string{"这个任务卡住了", "把任务标记完成", "开始执行任务"},
			hints:       taskFlowTaskIDHint,
			register: func(op appcontract.Operation) {
				appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, op)
			},
		},
	} {
		op := withPathParameter(workerAction(
			item.id, http.MethodPost, "/api/tasks/{task_id}/"+item.segment, item.summary,
			item.description, item.semantic, item.risk, "worker.tasks",
			item.aliases, item.examples, []string{"tasks", "plans", "notifications"}, "",
		), "task_id", "任务标题或任务 ID；Gateway 会在当前用户可见任务中解析唯一任务")
		op.Impact = item.impact
		op.VoiceEnabled = false
		op.Capability.SkillPriority = 116
		op.Capability.AntiExamples = item.anti
		op.Capability.ParameterHints = json.RawMessage(item.hints)
		item.register(op)
	}

	registerWorkerPreferenceOperations(catalog)
}

type updateMyNotificationPreferencesInput struct {
	ChatDM           *bool `json:"chat_dm,omitempty" jsonschema:"私聊消息。true 推送，false 不推送；省略不改"`
	ChatMentions     *bool `json:"chat_mentions,omitempty" jsonschema:"群里有人@我。省略不改"`
	TaskAssigned     *bool `json:"task_assigned,omitempty" jsonschema:"有人给我派任务。省略不改"`
	TaskReminder     *bool `json:"task_reminder,omitempty" jsonschema:"任务提醒。省略不改"`
	TaskDueSoon      *bool `json:"task_due_soon,omitempty" jsonschema:"任务快到期。省略不改"`
	TaskOverdue      *bool `json:"task_overdue,omitempty" jsonschema:"任务已逾期。省略不改"`
	ActionRequired   *bool `json:"action_required,omitempty" jsonschema:"待我处理。省略不改"`
	ResourceExpiring *bool `json:"resource_expiring,omitempty" jsonschema:"资料快到期。省略不改"`
}

func registerWorkerPreferenceOperations(catalog *appcontract.Catalog) {
	prefs := workerAction(
		"update_my_notification_preferences", http.MethodPut, "/api/notification-preferences", "修改我的通知偏好",
		"只改当前登录用户自己的推送开关，只填用户明确要改的项，其余省略保持不变；先用 get_my_notification_preferences 看现状再改。来电通知始终开启，不能关；不能改别人的设置。",
		"打开或关闭当前用户自己的某类消息推送。", "low", "worker.tasks",
		[]string{"关闭通知", "打开通知", "通知设置", "别给我推送", "消息提醒开关", "免打扰"},
		[]string{"把任务快到期的提醒关掉", "群里@我的消息帮我打开推送", "以后别推私聊消息了"},
		[]string{"notifications"}, "",
	)
	prefs.Impact = "只改你本人的推送开关，立即生效；来电通知始终开启"
	prefs.VoiceEnabled = false
	prefs.Capability.SkillPriority = 110
	prefs.Capability.AntiExamples = []string{"查看我的通知偏好", "把通知标记已读", "我有哪些未读通知", "帮张三关掉通知"}
	appcontract.MustRegister[updateMyNotificationPreferencesInput, map[string]any](catalog, prefs)
}
