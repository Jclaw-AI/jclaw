package worker

import (
	"encoding/json"
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

type createPlanItemInput struct {
	Title               string  `json:"title" jsonschema:"计划标题" jclaw:"minLength=1,maxLength=200"`
	Description         string  `json:"description,omitempty" jsonschema:"具体说明"`
	WeekOf              string  `json:"week_of" jsonschema:"所在周的周一，YYYY-MM-DD" jclaw:"format=date"`
	PlanDate            string  `json:"plan_date,omitempty" jsonschema:"安排日期，YYYY-MM-DD" jclaw:"format=date"`
	EstimateHours       float64 `json:"estimate_hours,omitempty" jsonschema:"预计工时" jclaw:"minimum=0.1,maximum=24"`
	PlanKind            string  `json:"plan_kind,omitempty" jsonschema:"计划类型" jclaw:"enum=core|initiative|routine|exploration"`
	DeliverableExpected string  `json:"deliverable_expected" jsonschema:"预期交付物"`
	DeliverableType     string  `json:"deliverable_type,omitempty" jsonschema:"交付物类型" jclaw:"enum=note|file|link|data"`
	Recurrence          string  `json:"recurrence,omitempty" jsonschema:"重复规则；无重复时省略"`
}

type updatePlanItemInput struct {
	Title               string  `json:"title,omitempty" jsonschema:"计划标题"`
	Description         string  `json:"description,omitempty" jsonschema:"具体说明"`
	WeekOf              string  `json:"week_of,omitempty" jsonschema:"所在周的周一" jclaw:"format=date"`
	PlanDate            string  `json:"plan_date,omitempty" jsonschema:"安排日期" jclaw:"format=date"`
	EstimateHours       float64 `json:"estimate_hours,omitempty" jsonschema:"预计工时" jclaw:"minimum=0.1,maximum=24"`
	PlanKind            string  `json:"plan_kind,omitempty" jsonschema:"计划类型" jclaw:"enum=core|initiative|routine|exploration"`
	DeliverableExpected string  `json:"deliverable_expected,omitempty" jsonschema:"预期交付物"`
	Reason              string  `json:"reason,omitempty" jsonschema:"修改原因"`
}

type weekInput struct {
	WeekOf string `json:"week_of" jsonschema:"所在周的周一，YYYY-MM-DD" jclaw:"format=date"`
}

type completeTaskInput struct {
	CompletionNote string  `json:"completion_note" jsonschema:"至少五个字的完成情况" jclaw:"minLength=5"`
	ActualHours    float64 `json:"actual_hours,omitempty" jsonschema:"实际工时" jclaw:"minimum=0"`
}

type taskProgressInput struct {
	State                string `json:"state" jsonschema:"任务进度状态" jclaw:"enum=normal|delayed|blocked"`
	Note                 string `json:"note,omitempty" jsonschema:"延期或阻塞原因" jclaw:"minLength=5"`
	ExpectedCompletionAt string `json:"expected_completion_at,omitempty" jsonschema:"延期后的预计完成时间" jclaw:"format=date-time"`
}

type createReminderInput struct {
	WhenISO string `json:"when_iso" jsonschema:"带时区的提醒时间" jclaw:"format=date-time"`
	Content string `json:"content" jsonschema:"提醒内容" jclaw:"minLength=1"`
}

type createMyTaskFromCallActionItemInput struct {
	SummaryItemID  string  `json:"summary_item_id" jsonschema:"通话纪要中仍有效的待办或下一步条目 ID" jclaw:"format=uuid"`
	Title          string  `json:"title,omitempty" jsonschema:"用户确认后的任务标题；省略时使用行动项原文" jclaw:"maxLength=200"`
	Details        string  `json:"details,omitempty" jsonschema:"任务补充说明；省略时使用行动项证据"`
	Priority       string  `json:"priority,omitempty" jsonschema:"任务优先级"`
	DueAt          string  `json:"due_at,omitempty" jsonschema:"截止时间" jclaw:"format=date-time"`
	PlanDate       string  `json:"plan_date,omitempty" jsonschema:"计划日期" jclaw:"format=date"`
	EstimateHours  float64 `json:"estimate_hours,omitempty" jsonschema:"预计工时" jclaw:"minimum=0.1,maximum=24"`
	IdempotencyKey string  `json:"idempotency_key" jsonschema:"调用方生成的 opaque 幂等键" jclaw:"minLength=1,maxLength=200"`
}

type assignTaskFromCallActionItemInput struct {
	SummaryItemID  string  `json:"summary_item_id" jsonschema:"通话纪要中仍有效的待办或下一步条目 ID" jclaw:"format=uuid"`
	Assignee       string  `json:"assignee" jsonschema:"任务负责人用户名；必须在当前用户可分派范围内" jclaw:"minLength=1,maxLength=80"`
	Title          string  `json:"title,omitempty" jsonschema:"用户确认后的任务标题；省略时使用行动项原文" jclaw:"maxLength=200"`
	Details        string  `json:"details,omitempty" jsonschema:"任务补充说明；省略时使用行动项证据"`
	Priority       string  `json:"priority,omitempty" jsonschema:"任务优先级"`
	DueAt          string  `json:"due_at,omitempty" jsonschema:"截止时间" jclaw:"format=date-time"`
	PlanDate       string  `json:"plan_date,omitempty" jsonschema:"计划日期" jclaw:"format=date"`
	EstimateHours  float64 `json:"estimate_hours,omitempty" jsonschema:"预计工时" jclaw:"minimum=0.1,maximum=24"`
	IdempotencyKey string  `json:"idempotency_key" jsonschema:"调用方生成的 opaque 幂等键" jclaw:"minLength=1,maxLength=200"`
}

type visibleTasksInput struct {
	Status       string `json:"status,omitempty" jsonschema:"任务状态；active 包含全部未结束状态；省略时查询全部可见任务" jclaw:"enum=open|active|closed|done|cancelled|pending|all"`
	Limit        int    `json:"limit,omitempty" jsonschema:"每页最多任务数，默认 50，内容较长时实际返回更少；不是查询总数上限" jclaw:"minimum=1,maximum=100"`
	Cursor       string `json:"cursor,omitempty" jsonschema:"上页的 next_cursor；首次省略；后续保持其他筛选条件不变"`
	Scope        string `json:"scope,omitempty" jsonschema:"相对当前身份的范围" jclaw:"enum=received|sent|involved"`
	Creator      string `json:"creator,omitempty" jsonschema:"创建人账号，必须在当前身份可见范围内"`
	Assignee     string `json:"assignee,omitempty" jsonschema:"负责人账号，必须在当前身份可见范围内"`
	Participants string `json:"participants,omitempty" jsonschema:"参与人账号，以逗号分隔，全部必须在可见范围内"`
}

type visibleTasksResponse struct {
	SchemaVersion string           `json:"schema_version"`
	OK            bool             `json:"ok"`
	Total         int              `json:"total"`
	Open          int              `json:"open"`
	Done          int              `json:"done"`
	Count         int              `json:"count"`
	HasMore       bool             `json:"has_more"`
	NextCursor    string           `json:"next_cursor"`
	Complete      bool             `json:"complete"`
	Tasks         []map[string]any `json:"tasks"`
}

type visibleTaskStatsInput struct {
	Status       string `json:"status,omitempty" jsonschema:"任务状态；省略时统计全部可见任务" jclaw:"enum=active|closed|done|pending|all"`
	Scope        string `json:"scope,omitempty" jsonschema:"相对当前用户的任务范围" jclaw:"enum=received|sent|involved"`
	Creator      string `json:"creator,omitempty" jsonschema:"创建人用户名；必须在当前用户可见组织范围内"`
	Assignee     string `json:"assignee,omitempty" jsonschema:"负责人用户名；必须在当前用户可见组织范围内"`
	Participants string `json:"participants,omitempty" jsonschema:"参与人用户名，多个以逗号分隔；所有人都必须在当前用户可见组织范围内"`
	From         string `json:"from,omitempty" jsonschema:"统计起始时间" jclaw:"format=date-time"`
	To           string `json:"to,omitempty" jsonschema:"统计结束时间" jclaw:"format=date-time"`
	IncludeOpen  bool   `json:"include_open,omitempty" jsonschema:"时间范围统计时是否同时包含尚未完成任务"`
	PlanDate     string `json:"plan_date,omitempty" jsonschema:"计划日期，YYYY-MM-DD" jclaw:"format=date"`
}

type visibleTaskStatsResponse struct {
	OK              bool              `json:"ok"`
	Total           int               `json:"total"`
	Open            int               `json:"open"`
	Done            int               `json:"done"`
	Overdue         int               `json:"overdue"`
	InProgress      int               `json:"in_progress"`
	PendingAccept   int               `json:"pending_accept"`
	Supervised      int               `json:"supervised"`
	People          []taskPersonStats `json:"people"`
	AttentionCounts attentionCounts   `json:"attention_counts"`
	AttentionBadge  int               `json:"attention_badge"`
}

type visibleProjectsResponse struct {
	OK       bool             `json:"ok"`
	Total    int              `json:"total"`
	Projects []map[string]any `json:"projects"`
}

type myRemindersInput struct {
	Status string `json:"status,omitempty" jsonschema:"提醒状态，默认 pending" jclaw:"enum=pending|sent|done|cancelled|all"`
	Limit  int    `json:"limit,omitempty" jsonschema:"最多返回提醒数，默认 20" jclaw:"minimum=1,maximum=200"`
}

type myRemindersResponse struct {
	Total     int              `json:"total"`
	Reminders []ReminderRecord `json:"reminders"`
}

type myNotificationsInput struct {
	Cursor string `json:"cursor,omitempty" jsonschema:"分页游标；首次查询时省略"`
	Limit  int    `json:"limit,omitempty" jsonschema:"最多返回通知数，默认 30" jclaw:"minimum=1,maximum=100"`
	Unread bool   `json:"unread,omitempty" jsonschema:"是否只返回未读通知"`
}

type visibleWeekPlanInput struct {
	WeekOf string `json:"week_of,omitempty" jsonschema:"所在周，YYYY-MM-DD 或 YYYY-Www；省略时为当前周"`
	User   string `json:"user,omitempty" jsonschema:"目标用户名；省略时为当前用户"`
	Scope  string `json:"scope,omitempty" jsonschema:"范围：self 表示本人（默认）；仅当用户明确要求团队或全部可见范围时使用 all，仍按当前身份权限裁剪" jclaw:"enum=self|all"`
}

type visiblePlanWorkloadInput struct {
	User string `json:"user,omitempty" jsonschema:"目标用户名；省略时为当前用户"`
	From string `json:"from,omitempty" jsonschema:"起始日期，YYYY-MM-DD" jclaw:"format=date"`
	To   string `json:"to,omitempty" jsonschema:"结束日期，YYYY-MM-DD" jclaw:"format=date"`
}

type visiblePlanReviewInput struct {
	WeekOf string `json:"week_of,omitempty" jsonschema:"待审计划所在周，YYYY-MM-DD 或 YYYY-Www；省略时为当前周"`
}

type visiblePlanRetroInput struct {
	WeekOf string `json:"week_of,omitempty" jsonschema:"复盘所在周，YYYY-MM-DD 或 YYYY-Www；省略时为当前周"`
	User   string `json:"user,omitempty" jsonschema:"目标用户名；省略时为当前用户，指定他人仍由 Worker 按当前身份授权"`
}

type visiblePlanOverrunInput struct {
	WeekOf string `json:"week_of,omitempty" jsonschema:"超支统计所在周，YYYY-MM-DD 或 YYYY-Www；省略时为当前周"`
}

type visiblePlanRetroResponse struct {
	OK           bool                      `json:"ok"`
	User         string                    `json:"user"`
	WeekOf       string                    `json:"week_of"`
	Summary      map[string]any            `json:"summary"`
	Composition  map[string]map[string]any `json:"composition"`
	Deliverables []map[string]any          `json:"deliverables"`
}

type visiblePlanOverrunResponse struct {
	OK     bool              `json:"ok"`
	WeekOf string            `json:"week_of"`
	Users  []planUserOverrun `json:"users"`
}

type visiblePlanPoolResponse struct {
	OK          bool             `json:"ok"`
	Scope       string           `json:"scope"`
	ViewerDept  string           `json:"viewer_dept"`
	Departments []string         `json:"departments"`
	Items       []map[string]any `json:"items"`
	Count       int              `json:"count"`
}

type claimVisiblePlanPoolItemInput struct {
	ID             string  `json:"id" jsonschema:"同一身份 list_visible_plan_pool 返回的任务池条目 ID" jclaw:"minLength=1,maxLength=100"`
	EstimateHours  float64 `json:"estimate_hours,omitempty" jsonschema:"纳入计划后的预计工时" jclaw:"minimum=0.1,maximum=24"`
	PlanDate       string  `json:"plan_date,omitempty" jsonschema:"纳入计划的日期；省略时由 Worker 使用当天" jclaw:"format=date"`
	IdempotencyKey string  `json:"idempotency_key" jsonschema:"由 Agent Action Runtime 自动填写的 opaque 幂等键" jclaw:"minLength=1,maxLength=200"`
	AuditReason    string  `json:"audit_reason" jsonschema:"用户确认领取该任务的原因" jclaw:"minLength=5,maxLength=500"`
}

type dispatchVisiblePlanPoolItemInput struct {
	ID             string  `json:"id" jsonschema:"同一身份 list_visible_plan_pool 返回的任务池条目 ID" jclaw:"minLength=1,maxLength=100"`
	TargetUser     string  `json:"target_user" jsonschema:"当前管理者组织派单范围内的目标员工账号" jclaw:"minLength=1,maxLength=80"`
	EstimateHours  float64 `json:"estimate_hours,omitempty" jsonschema:"纳入目标员工计划后的预计工时" jclaw:"minimum=0.1,maximum=24"`
	PlanDate       string  `json:"plan_date,omitempty" jsonschema:"纳入目标员工计划的日期；省略时由 Worker 使用当天" jclaw:"format=date"`
	IdempotencyKey string  `json:"idempotency_key" jsonschema:"由 Agent Action Runtime 自动填写的 opaque 幂等键" jclaw:"minLength=1,maxLength=200"`
	AuditReason    string  `json:"audit_reason" jsonschema:"用户确认分派该任务的原因" jclaw:"minLength=5,maxLength=500"`
}

type planPoolActionResponse struct {
	OK        bool           `json:"ok"`
	Item      map[string]any `json:"item"`
	RemovedID string         `json:"removed_id"`
	Deduped   bool           `json:"deduped"`
}

type visiblePlanReviewResponse struct {
	OK           bool             `json:"ok"`
	WeekOf       string           `json:"week_of"`
	Subordinates []map[string]any `json:"subordinates"`
}

type approveVisibleWeekPlanInput struct {
	TargetUser string `json:"target_user" jsonschema:"待审批员工用户名；必须来自当前身份可见的待审周计划" jclaw:"minLength=1,maxLength=80"`
	WeekOf     string `json:"week_of" jsonschema:"待审批周，YYYY-MM-DD 或 YYYY-Www" jclaw:"minLength=1,maxLength=10"`
}

type approveVisibleWeekPlanResponse struct {
	OK       bool `json:"ok"`
	Approved int  `json:"approved"`
}

type reorderVisibleDayPlanInput struct {
	Date string   `json:"date" jsonschema:"计划日期，YYYY-MM-DD" jclaw:"format=date"`
	IDs  []string `json:"ids" jsonschema:"按新顺序排列的计划项 ID；所有 ID 必须属于同一可管理人员和同一天" jclaw:"minItems=1,maxItems=100,uniqueItems=true"`
}

type reorderVisibleDayPlanResponse struct {
	OK    bool             `json:"ok"`
	Date  string           `json:"date"`
	Items []map[string]any `json:"items"`
}

type insertVisiblePlanItemInput struct {
	TargetUser          string  `json:"target_user" jsonschema:"目标员工用户名；本人以外目标必须在当前管理范围内" jclaw:"minLength=1,maxLength=80"`
	Title               string  `json:"title" jsonschema:"计划标题" jclaw:"minLength=1,maxLength=200"`
	Description         string  `json:"description,omitempty" jsonschema:"具体说明"`
	WeekOf              string  `json:"week_of" jsonschema:"所在周的周一，YYYY-MM-DD" jclaw:"format=date"`
	PlanDate            string  `json:"plan_date,omitempty" jsonschema:"安排日期，YYYY-MM-DD；必须属于 week_of 所在周" jclaw:"format=date"`
	EstimateHours       float64 `json:"estimate_hours,omitempty" jsonschema:"预计工时" jclaw:"minimum=0.1,maximum=24"`
	PlanKind            string  `json:"plan_kind,omitempty" jsonschema:"计划类型" jclaw:"enum=initiative|routine"`
	ValueLevel          string  `json:"value_level,omitempty" jsonschema:"价值等级" jclaw:"enum=high|normal"`
	DeliverableExpected string  `json:"deliverable_expected,omitempty" jsonschema:"预期交付物"`
	DeliverableType     string  `json:"deliverable_type,omitempty" jsonschema:"交付物类型" jclaw:"enum=note|file|link|data"`
	Reason              string  `json:"reason" jsonschema:"安排原因，将写入计划审计" jclaw:"minLength=3,maxLength=500"`
	IdempotencyKey      string  `json:"idempotency_key" jsonschema:"调用方生成的 opaque 幂等键" jclaw:"minLength=1,maxLength=200"`
}

type insertVisiblePlanItemResponse struct {
	OK       bool           `json:"ok"`
	Item     map[string]any `json:"item"`
	Capacity map[string]any `json:"capacity"`
	Deduped  bool           `json:"deduped"`
}

type settleVisiblePlanContinueInput struct {
	ID              string  `json:"id" jsonschema:"刚刚查询并确认的计划项 ID" jclaw:"minLength=1,maxLength=200"`
	ContinueDate    string  `json:"continue_date" jsonschema:"续做日期，YYYY-MM-DD" jclaw:"format=date"`
	ContinueHours   float64 `json:"continue_hours" jsonschema:"续做所需工时" jclaw:"minimum=0.1,maximum=24"`
	ActualHours     float64 `json:"actual_hours" jsonschema:"本阶段实际投入工时" jclaw:"minimum=0,maximum=24"`
	PhaseNote       string  `json:"phase_note,omitempty" jsonschema:"本阶段完成说明" jclaw:"maxLength=2000"`
	AllowRestDay    bool    `json:"allow_rest_day,omitempty" jsonschema:"用户明确同意在休息日续做时才设为 true"`
	ExpectedVersion string  `json:"expected_version" jsonschema:"查询计划项时返回的 version；用于拒绝覆盖并发更新" jclaw:"format=date-time"`
	IdempotencyKey  string  `json:"idempotency_key" jsonschema:"本次已确认动作的 opaque 幂等键；重试必须保持不变" jclaw:"minLength=1,maxLength=200"`
}

type settleVisiblePlanContinueResponse struct {
	OK       bool           `json:"ok"`
	Replayed bool           `json:"replayed"`
	Settled  map[string]any `json:"settled"`
	Next     map[string]any `json:"next"`
}

var workerAgentCatalog = buildWorkerAgentContract()

func AgentContractOperations() []appcontract.Operation { return workerAgentCatalog.Operations() }

func AgentContractManifest() manifest.Manifest { return workerAgentCatalog.Manifest() }

func AgentContractOpenAPI() ([]byte, error) { return workerAgentCatalog.OpenAPI() }

func buildWorkerAgentContract() *appcontract.Catalog {
	catalog := appcontract.MustNew(workerBaseManifest(), appcontract.Options{
		Title:       "JClaw Personal Action API",
		Description: "Agent-facing contracts for existing JClaw business APIs. Authorization and business validation remain in the Worker service.",
		Version:     "2.13.0",
	})
	catalog.MustAddSkill(appcontract.Skill{
		ID: "work-planning", Name: "任务与计划", Domain: "work", Version: 11,
		Description:  "管理个人任务、JClaw 活跃项目、提醒和本人通知偏好，并以授权视角查询周计划复盘和团队计划超支。",
		Instructions: "先查询并定位对象，写操作补齐参数并等待确认；新建或派单前，先用 find_assignable_person 按当前任务指派权限查找负责人，不要用通讯录权限替代派单范围，也不得猜账号；通知偏好只读取当前登录用户。不得猜测任务或计划 ID。",
		Aliases:      []string{"任务", "待办", "计划", "周计划", "周计划复盘", "计划超支", "JClaw 项目", "可见项目", "活跃项目", "提醒", "工作安排", "通知偏好", "任务池"},
		Examples:     []string{"我现在能看到哪些活跃项目", "复盘我上周计划完成情况", "查看本周团队计划超支", "明天下午三点提醒我给客户回电话", "帮我写一个周计划", "查看我的通知偏好"},
		AntiExamples: []string{"查询 lisi 最近的工作和任务进度", "对比我本周和上周的计划进度", "列出我本周每项计划任务和计划工时", "张三最近在做什么，任务进度如何", "这周和上周的计划相比谁的进度掉队了", "列出公司 Asana 当前项目", "查看我最近一通可读电话当前是否仍在进行", "查看我最近一通可读电话是否有人共享屏幕", "给张三发一条聊天消息", "东京明天天气"},
	})
	appcontract.MustRegister[findAssignableTaskPeopleInput, findAssignableTaskPeopleResponse](catalog, workerReadOperation(
		"find_assignable_person", "/api/agent-actions/tasks/assignable-people", "查找可指派人员",
		"仅返回当前身份依据 worker.task.create 与 assign_self、assign_team、assign_all 权限能够指派的活跃人员账号和姓名；测试身份仅限同一测试 cohort。该查询不授予通讯录或人员画像读取权限，写入时 Worker 会再次校验目标权限。",
		"按姓名或账号查找当前用户有权指派任务的活跃负责人。",
		"worker.task.create", 124, 0,
		[]string{"可指派人员", "任务负责人查找", "派单对象", "任务指派人员"},
		[]string{"新建任务前查找可以指派的 lisi", "把任务分派给我有权指派的李四"},
		[]string{"查通讯录", "查看员工画像", "查询无权指派的人员"},
	))
	appcontract.MustRegister[visibleTasksInput, visibleTasksResponse](catalog, workerReadOperation(
		"list_visible_tasks", "/api/agent/tasks", "查询可见任务",
		"按状态和人员分页查询任务，使用与任务统计和详情相同的实时组织权限及仅任务限制。total/open/done 是全部匹配任务的统计，count 仅为本页条数。用户要求全部明细或逐项总结时，保持筛选条件并用 next_cursor 继续调用，直到 has_more=false；中断时必须说明已读范围，不得把本页当成全部。complete 仅表示本次响应从第一页起已包含全部任务；后续页即使 has_more=false 也不代表单页是全量。truncated_fields 标记长字段预览，需要全文时使用 get_visible_task_detail。",
		"查询当前用户权限范围内的任务、待办、负责人、状态、优先级和截止时间。",
		"worker.tasks", 100, 0,
		[]string{"可见任务", "权限范围任务", "团队任务列表", "工作任务", "查任务"},
		[]string{"查询我当前权限范围内所有进行中的任务", "列出我能查看的进行中任务", "查一下已经完成的任务", "查询我有权查看的全部任务"},
		[]string{"我有哪些未完成任务", "列出我的待办", "创建一个任务", "把任务标记完成", "查询周计划明细", "概括我今天已排工作、里程碑和仍可安排任务"},
	))
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, withPathParameter(workerReadOperation(
		"get_visible_task_detail", "/api/agent/tasks/{task_id}", "查询单个可见任务详情",
		"查询同一身份任务列表或实体检索返回的精确任务 ID。Worker 重新校验当前身份的组织范围和仅任务限制；返回任务说明、状态、负责人、优先级和截止时间。",
		"查询一个具体任务的详细说明、截止日期、优先级、负责人及当前状态。",
		"worker.tasks", 115, 0,
		[]string{"任务详情", "任务说明", "任务截止日期", "任务优先级", "具体任务"},
		[]string{"查看这个任务的详细说明", "这个任务什么时候截止", "查询任务优先级"},
		[]string{"创建任务", "查询周计划", "统计任务总数"},
	), "task_id", "从同一当前身份的任务查询中获得的精确任务 ID"))
	appcontract.MustRegister[visibleTaskStatsInput, visibleTaskStatsResponse](catalog, workerReadOperation(
		"get_visible_task_stats", "/api/tasks/stats", "统计可见任务",
		"统计当前用户有权查看的任务。成员仅本人相关任务，经理仅本部门树，老板仅当前活跃员工目录；显式越界目标会被 Worker 拒绝。",
		"按状态、负责人和时间范围统计当前用户有权查看的任务数量及人员分布；不列出逐项任务明细。",
		"worker.tasks", 120, 30,
		[]string{"可见任务统计", "任务完成统计", "逾期任务统计", "任务人员分布"},
		[]string{"统计我能看到的进行中、已完成和逾期任务数量以及人员分布。", "概括我可见任务的完成、进行和逾期情况。", "请基于实时结果概括我可见任务的完成、进行、逾期和人员分布。"},
		[]string{"列出我能查看的任务明细", "查询部门组织架构", "查询计划任务工时"},
	))
	appcontract.MustRegister[appcontract.NoBody, visibleProjectsResponse](catalog, workerReadOperation(
		"list_visible_projects", "/api/projects", "查询可见项目",
		"列出当前用户有权查看的活跃项目；仅任务模式账号只返回本人相关项目。",
		"查询当前用户权限范围内的活跃项目和项目负责人。",
		"worker.tasks", 110, 120,
		[]string{"JClaw 项目列表", "可见项目", "进行中项目", "活跃项目", "查项目"},
		[]string{"我现在能看到哪些活跃项目", "现在有哪些项目在进行", "列出我能查看的活跃项目"},
		[]string{"列出公司 Asana 当前项目", "Asana 有哪些项目", "创建项目", "查询我的提醒"},
	))
	appcontract.MustRegister[myRemindersInput, myRemindersResponse](catalog, workerReadOperation(
		"list_my_reminders", "/api/reminders", "查询我的提醒",
		"查询发给当前用户的提醒；默认只返回待处理提醒，不接受跨用户提醒查询。",
		"查询当前用户自己的待处理、已发送、已完成或已取消提醒。",
		"worker.reminders", 95, 30,
		[]string{"我的提醒", "待处理提醒", "提醒列表", "到期提醒", "my reminders", "pending reminders", "completed reminders", "cancelled reminders", "sent reminders"},
		[]string{"我有哪些待处理提醒", "列出我已经完成的提醒", "List my pending reminders", "Show my completed reminders"},
		[]string{"给张三创建提醒", "取消提醒", "查任务"},
	))
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, workerReadOperation(
		"get_my_daily_plan", "/api/me/daily-plan", "查询我的今日工作安排",
		"查询当前登录用户今天已排时段、活跃里程碑、可安排任务和逾期数量，不接受跨用户查询。",
		"查询当前用户今天已经安排的工作时段、里程碑和仍可安排的任务。",
		"worker.tasks", 108, 30,
		[]string{"我的今日安排", "今天的工作时段", "今日计划看板", "今天排了什么", "今日时间冲突", "今天安排重叠"},
		[]string{"概括我今天已排工作、里程碑和仍可安排任务", "我今天已经安排了哪些工作", "列出我今天的工作时段和里程碑", "今天有没有时间冲突？"},
		[]string{"创建今天的计划", "列出整周计划项", "查询张三今天的安排"},
	))
	appcontract.MustRegister[myNotificationsInput, map[string]any](catalog, workerReadOperation(
		"list_my_notifications", "/api/notifications", "查询我的通知记录",
		"按游标查询当前登录用户自己的通知 feed；可筛选未读，不能读取其他用户通知。",
		"列出当前用户自己的通知内容和通知记录，可筛选只看未读通知。",
		"worker.tasks", 82, 30,
		[]string{"我的通知列表", "通知记录", "未读通知内容"},
		[]string{"列出我最近的通知", "我有哪些未读通知"},
		[]string{"查询未读通知数量", "标记通知已读", "查询张三的通知", "发送聊天消息"},
	))
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, workerReadOperation(
		"get_my_notification_preferences", "/api/notification-preferences", "查询我的通知偏好",
		"读取当前登录用户自己的通知开关、默认值和锁定项；不接受目标用户参数，也不修改设置。",
		"查询当前用户本人的聊天、任务、提醒和来电通知偏好。",
		"worker.tasks", 88, 60,
		[]string{"我的通知偏好", "通知设置", "消息提醒设置", "推送偏好"},
		[]string{"查看我的通知偏好", "我关闭了哪些消息提醒"},
		[]string{"修改通知偏好", "查询其他人的通知设置", "列出通知内容", "查询未读数量"},
	))
	appcontract.MustRegister[visibleWeekPlanInput, map[string]any](catalog, workerReadOperation(
		"get_visible_week_plan", "/api/plan/week", "查询可见整周计划概览",
		"查询本人、指定成员或组织范围的整周计划概览，包含逐日安排和接口提供的容量、分布。指定年份和第几周时把 week_of 填为 YYYY-Www；普通任务清单用任务查询，逐项计划工时用 get_plan_items。目标和 scope 始终由 Worker 的组织可见范围裁剪。",
		"查询当前用户有权查看的本人、指定成员或组织范围整周计划。",
		"worker.tasks", 99, 30,
		[]string{"可见周计划", "指定成员周计划", "团队整周计划", "本周计划明细", "整周计划", "周计划概览", "指定周计划"},
		[]string{"概括我本周整周计划", "查询我的本周计划", "查询张三本周计划", "列出我有权查看的团队本周计划"},
		[]string{"创建周计划", "批准周计划", "对比两周计划", "查询任务列表"},
	))
	appcontract.MustRegister[visiblePlanWorkloadInput, map[string]any](catalog, workerReadOperation(
		"get_visible_plan_workload", "/api/plan/workload", "查询可见计划工时",
		"按日期范围汇总本人或当前身份有权查看成员的计划任务链工时；看他人时由 Worker 组织范围授权。",
		"查询当前用户有权查看成员在一段时间内的计划任务链估算工时和实际工时汇总。",
		"worker.tasks", 90, 30,
		[]string{"计划工时汇总", "任务链工时", "成员计划负荷", "整体工时"},
		[]string{"查询我本月的计划工时", "查询张三本周任务链整体工时"},
		[]string{"查询考勤工时", "修改计划工时", "查询无权查看成员的工时", "列出周计划项"},
	))
	appcontract.MustRegister[appcontract.NoBody, visiblePlanPoolResponse](catalog, workerReadOperation(
		"list_visible_plan_pool", "/api/plan/pool", "查询可见任务池",
		"查询当前身份尚可领取或分派的任务池；普通员工只看本部门，Worker 现有管理角色按任务池 ACL 查看全公司范围。",
		"查询当前用户有权查看的未领取任务池和任务负责人范围。",
		"worker.tasks", 108, 30,
		[]string{"任务池", "无人领取任务", "待认领任务", "部门任务池"},
		[]string{"公司或本部门有哪些任务还没人领取", "列出我有权查看的任务池", "列出我当前有权查看且尚未领取的任务池。"},
		[]string{"领取任务池任务", "把任务池任务分派给员工", "查询我的普通任务", "创建任务"},
	))
	claimPool := workerAction(
		"claim_visible_plan_pool_item", http.MethodPost, "/api/plan/pool/claim", "领取可见任务池条目",
		"把 list_visible_plan_pool 在同一身份下返回的唯一条目原子纳入本人计划。Worker 会再次校验部门对象范围、活动状态和源状态，并在同一事务写入源任务、目标计划、transition 审计和 durable action receipt；同一 actor-scoped idempotency_key 只执行一次。",
		"领取当前用户可见且仍无人领取的任务池条目，并纳入本人计划。", "medium", "worker.tasks",
		[]string{"领取任务池任务", "认领池任务", "把池任务加入我的计划"},
		[]string{"领取刚才任务池里的合同确认任务"}, []string{"tasks", "plans"}, "",
	)
	claimPool.Capability.SkillPriority = 113
	claimPool.Capability.AntiExamples = []string{"查询任务池", "列出我当前有权查看且尚未领取的任务池。", "领取其他部门不可见任务", "不确认直接领取"}
	appcontract.MustRegister[claimVisiblePlanPoolItemInput, planPoolActionResponse](catalog, claimPool)

	dispatchPool := workerAction(
		"dispatch_visible_plan_pool_item", http.MethodPost, "/api/plan/pool/dispatch", "分派可见任务池条目",
		"把 list_visible_plan_pool 在同一身份下返回的唯一条目原子分派给当前管理者组织派单范围内的活跃员工。Worker 会再次校验源对象、目标对象和状态机，并在同一事务写入计划、transition 审计、durable action receipt 与通知 outbox。",
		"把当前管理者可见的任务池条目分派给权限范围内的员工。", "high", "worker.task.create",
		[]string{"分派任务池任务", "把池任务安排给员工", "任务池派单"},
		[]string{"把刚才任务池里的客户回访任务分派给 lisi"}, []string{"tasks", "plans", "notifications"}, "",
	)

	dispatchPool.VoiceEnabled = false
	dispatchPool.Capability.SkillPriority = 116
	dispatchPool.Capability.AntiExamples = []string{"查询任务池", "列出我当前有权查看且尚未领取的任务池。", "分派给权限范围外员工", "不确认直接分派", "通过语音猜测任务池 ID"}
	appcontract.MustRegister[dispatchVisiblePlanPoolItemInput, planPoolActionResponse](catalog, dispatchPool)
	appcontract.MustRegister[visiblePlanReviewInput, visiblePlanReviewResponse](catalog, workerReadOperation(
		"list_visible_pending_plan_reviews", "/api/plan/review", "查询待审周计划",
		"按周查询当前管理者组织范围内下属提交的待审计划；普通员工不会获得其他员工计划，审批动作使用独立确认工具。",
		"查询当前管理者有权查看的下属待审周计划和容量分布。",
		"worker.approval.read||worker.tasks", 106, 30,
		[]string{"待审周计划", "下属计划审批列表", "本周待批计划", "计划审核清单"},
		[]string{"列出本周我需要审核的下属计划", "查询当前权限范围内的待审周计划"},
		[]string{"批准计划", "退回计划", "批准整周计划", "查询无权查看员工的计划"},
	))
	planRetro := workerReadOperation(
		"get_visible_plan_retro", "/api/plan/retro", "查询可见周计划复盘",
		"按周汇总本人或当前身份有权查看成员的计划完成、工时、象限构成和交付物；目标始终由 Worker 复用周计划对象 ACL 校验，越界返回拒绝而不是静默改成本人。",
		"复盘当前用户有权查看成员某周的计划完成率、计划与完成工时、象限构成和交付物。",
		"worker.tasks", 102, 30,
		[]string{"周计划复盘", "计划完成复盘", "本周交付物", "计划完成率"},
		[]string{"复盘我上周计划完成情况", "查看 lisi 本周计划完成率和交付物"},
		[]string{"修改周计划", "批准周计划", "查询无权查看员工的复盘", "统计团队任务状态"},
	)

	planRetro.VoiceEnabled = false
	appcontract.MustRegister[visiblePlanRetroInput, visiblePlanRetroResponse](catalog, planRetro)
	planOverrun := workerReadOperation(
		"get_visible_plan_overrun", "/api/plan/overrun", "查询可见计划超支",
		"按周汇总当前管理者组织范围内成员的计划任务链续做率和工时超支；普通员工被 Worker 拒绝，部长仅本部门及下属树，社长为公司范围。",
		"查询当前管理者权限范围内某周计划任务链的续做次数、预估工时、实际工时和超支比例。",
		"worker.tasks", 103, 30,
		[]string{"计划超支", "工时超支榜", "续做率", "任务链超支"},
		[]string{"查看本周团队计划超支", "哪些成员上周任务链发生续做或工时超支"},
		[]string{"查询普通任务列表", "修改计划工时", "普通员工查看公司超支榜", "查询考勤工时"},
	)
	planOverrun.VoiceEnabled = false
	appcontract.MustRegister[visiblePlanOverrunInput, visiblePlanOverrunResponse](catalog, planOverrun)
	approveWeek := workerAction(
		"approve_visible_week_plan", http.MethodPost, "/api/plan/approve-week", "批准下属整周计划",
		"把当前管理者组织范围内指定员工某周仍处于待审或退回状态的计划批准。必须先用 list_visible_pending_plan_reviews 确定 target_user、week_of 和待审内容；服务端再次校验上下级关系，同一请求重放只会返回 approved=0。",
		"批准当前管理者有权审批的指定员工整周待审计划。", "high", "worker.approval.write",
		[]string{"批准整周计划", "通过下属周计划", "整周审批通过"},
		[]string{"批准刚才查看的 lisi 本周计划"}, []string{"tasks", "plans", "notifications"}, "",
	)
	approveWeek.Capability.SkillPriority = 114
	approveWeek.Capability.AntiExamples = []string{"查询待审周计划", "批准无权管理员工的计划", "不确认直接批准计划"}
	appcontract.MustRegister[approveVisibleWeekPlanInput, approveVisibleWeekPlanResponse](catalog, approveWeek)

	reorderDay := workerAction(
		"reorder_visible_day_plan", http.MethodPost, "/api/plan/day-order", "调整日计划顺序",
		"按完整 ID 顺序调整本人或当前组织管理范围内某一成员同一天的计划。服务端会在写入前验证日期、ID 唯一性、对象归属和组织范围；同一顺序重放不会重复写入或追加审计。",
		"调整本人或有权管理成员某一天的计划执行顺序。", "medium", "worker.tasks",
		[]string{"调整日计划顺序", "计划任务排序", "今天先做哪个任务"},
		[]string{"把我今天的合同确认排在客户回访前面"}, []string{"tasks", "plans"}, "",
	)

	reorderDay.VoiceEnabled = false
	reorderDay.Capability.SkillPriority = 91
	reorderDay.Capability.AntiExamples = []string{"查询今日计划", "跨员工混排计划", "通过语音猜测计划项 ID"}
	appcontract.MustRegister[reorderVisibleDayPlanInput, reorderVisibleDayPlanResponse](catalog, reorderDay)
	insertPlan := workerAction(
		"insert_visible_plan_item", http.MethodPost, "/api/plan/insert", "给可管理成员插入计划",
		"给本人或当前组织管理范围内的成员插入一条已批准计划。必须先确认目标人、周、日期、标题、工时和原因；Worker 会再次校验对象范围，并以当前主体和 idempotency_key 持久去重。",
		"给本人或当前管理范围内的成员安排一条带日期、工时和交付物的计划。", "high", "worker.tasks",
		[]string{"给员工插入计划", "给下属安排周计划", "主管穿插计划", "安排团队计划"},
		[]string{"给李四下周三安排两小时客户合同确认，交付确认记录"}, []string{"tasks", "plans", "notifications"}, "",
	)
	insertPlan.VoiceEnabled = false
	insertPlan.Capability.SkillPriority = 116
	insertPlan.Capability.AntiExamples = []string{"添加我的计划草稿", "批量导入计划", "给管理范围外员工排计划", "不确认直接安排计划"}
	appcontract.MustRegister[insertVisiblePlanItemInput, insertVisiblePlanItemResponse](catalog, insertPlan)

	settleContinue := workerAction(
		"settle_visible_plan_and_continue", http.MethodPost, "/api/plan/settle-continue", "结算当前计划阶段并创建续做块",
		"把已审批且仍处于当前 version 的计划块结算为阶段完成，并在指定日期原子创建同一任务链的一个续做块。必须先查询计划项并展示标题、实际工时、续做日期与工时；服务端再次校验对象权限、状态、版本、休息日和任务链工时上限。相同 actor/idempotency_key 和相同请求只重放原结果。",
		"结算当前身份有权管理的一个已审批计划阶段，并在确认日期创建唯一续做块。", "high", "worker.tasks",
		[]string{"阶段完成明天继续", "结算计划并续做", "今天告一段落下个工作日继续"},
		[]string{"把刚才确认的合同整理计划结算 1 小时，明天续做 1 小时"}, []string{"tasks", "plans"}, "",
	)
	settleContinue.VoiceEnabled = false
	settleContinue.Capability.SkillPriority = 116
	settleContinue.Capability.AntiExamples = []string{"查询周计划", "未确认就结算计划", "猜测计划项 ID 或 version", "给无权管理的员工续做", "通过语音口述 opaque ID"}
	appcontract.MustRegister[settleVisiblePlanContinueInput, settleVisiblePlanContinueResponse](catalog, settleContinue)
	createFromCall := workerAction(
		"create_my_task_from_call_action_item", http.MethodPost, "/api/tasks/from-call-action-item/self", "从通话行动项创建我的任务",
		"只能把当前用户参与通话中仍有效的 todo 或 next_action 条目创建为当前用户自己的任务；服务端固定负责人为当前用户，忽略任何目标负责人或 destination 入参。",
		"把当前用户参与通话中的待办或下一步行动创建为本人任务。", "high", callSummarySelfTaskPermission,
		[]string{"通话行动项转我的任务", "把会议待办加入我的任务", "认领通话待办"},
		[]string{"把刚才通话里让我跟进合同的行动项创建成我的任务"}, []string{"tasks", "plans", "notifications"}, "",
	)
	createFromCall.Capability.SkillPriority = 118
	createFromCall.Capability.AntiExamples = []string{"把会议决定创建成任务", "把其他通话的待办创建成任务", "把行动项分配给李四"}
	appcontract.MustRegister[createMyTaskFromCallActionItemInput, map[string]any](catalog, createFromCall)

	assignFromCall := workerAction(
		"assign_task_from_call_action_item", http.MethodPost, "/api/tasks/from-call-action-item/assign", "从通话行动项指派任务",
		"只能把当前用户参与通话中仍有效的 todo 或 next_action 条目创建为任务；负责人仍按 Worker 的 worker.task.create 与 assign_self、assign_team、assign_all 范围授权，越界目标会被拒绝。",
		"把当前用户参与通话中的待办或下一步行动指派给权限范围内的负责人。", "high", "worker.task.create",
		[]string{"通话行动项派任务", "会议待办分配负责人", "把通话下一步派给员工"},
		[]string{"把刚才通话里确认的客户回访行动项指派给李四"}, []string{"tasks", "plans", "notifications"}, "delete_visible_task",
	)
	assignFromCall.Capability.SkillPriority = 117
	assignFromCall.Capability.AntiExamples = []string{"把会议决定创建成任务", "指派给权限范围外员工", "不确认直接派任务"}
	appcontract.MustRegister[assignTaskFromCallActionItemInput, map[string]any](catalog, assignFromCall)

	appcontract.MustRegister[createPlanItemInput, map[string]any](catalog, workerAction(
		"create_my_plan_item", http.MethodPost, "/api/plan/items", "添加我的计划项",
		"给当前用户的周计划添加草稿；也用于给自己排活——「帮我写个任务，2 小时」「给我自己加个任务，今天做」这类只给自己、带工时或日期的说法都用这个（不需要派任务权限，没有 worker.task.create 的员工也能用）。用户说「今天」或只给工时没给日期时，plan_date 取今天（东京时间）、week_of 取本周一；完全没提时间也没提工时时先追问日期，不要猜测。",
		"在当前用户自己的周计划中添加一项工作计划草稿，给自己写个任务、排个活。", "medium", "worker.tasks",
		[]string{"写周计划", "添加计划", "安排本周工作", "给自己写个任务", "给自己加个任务", "给自己排活", "我自己的任务", "今天要做的事"},
		[]string{"帮我在周三加一个两小时的客户回访计划", "给我的本周计划添加整理合同", "帮我在本周计划中添加一项周四做客户回访，预计两小时", "帮我写个任务，回归测试验证，2 小时", "给我自己加个任务，今天做", "给自己排一个 8 小时的活"},
		[]string{"tasks", "plans"}, "cancel_my_plan_item",
	))
	updatePlanItem := withPathParameter(workerAction(
		"update_my_plan_item", http.MethodPatch, "/api/plan/items/{item_id}", "修改我的计划项",
		"修改当前用户拥有的计划项。必须先通过查询工具确定唯一 item_id。",
		"修改当前用户自己的周计划项，包括标题、日期、工时和交付物。", "medium", "worker.tasks",
		[]string{"修改计划", "调整计划", "计划改期"}, []string{"把客户回访计划改到周四", "把这项计划改成三小时"},
		[]string{"tasks", "plans"}, "",
	), "item_id", "计划项 ID")
	appcontract.MustRegister[updatePlanItemInput, map[string]any](catalog, updatePlanItem)
	cancelPlan := withPathParameter(workerAction(
		"cancel_my_plan_item", http.MethodDelete, "/api/plan/items/{item_id}", "取消我的计划项",
		"取消当前用户拥有的计划项。必须先通过查询工具确定唯一 item_id。",
		"取消当前用户自己的周计划项。", "high", "worker.tasks", []string{"删除计划", "取消计划"},
		[]string{"取消我本周的客户回访计划"},
		[]string{"tasks", "plans"}, "",
	), "item_id", "计划项 ID")
	cancelPlan.Destructive = true
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, cancelPlan)
	submitWeekPlan := workerAction(
		"submit_my_week_plan", http.MethodPost, "/api/plan/submit", "提交我的周计划",
		"提交当前用户指定周的计划草稿进入审批。", "提交当前用户某一周的计划草稿。", "high", "worker.tasks",
		[]string{"提交周计划", "周计划送审"}, []string{"提交我本周的周计划"}, []string{"tasks", "plans"}, "",
	)
	appcontract.MustRegister[weekInput, map[string]any](catalog, submitWeekPlan)

	taskComments := withPathParameter(workerReadOperation(
		"list_visible_task_comments", "/api/tasks/{task_id}/agent-comments", "查询任务评论",
		"读取当前权限内任务的评论和同步状态；有 next_cursor 时继续查询，不能把单页当全部。",
		"查询指定任务的留言、反馈、评论正文和作者。", "worker.tasks", 105, 0,
		[]string{"任务评论", "任务留言", "task comments"}, []string{"看看客户回访任务有哪些留言"}, []string{"发表任务评论"},
	), "task_id", "先通过任务查询确定的任务 ID")
	appcontract.MustRegister[taskAgentCommentsInput, map[string]any](catalog, taskComments)
	editTask := withPathParameter(workerAction(
		"edit_visible_task", http.MethodPost, "/api/tasks/{task_id}/agent-edit", "编辑任务内容",
		"先查询唯一普通任务的详情和 version，再修改标题、说明、截止时间或预计工时；明确取消截止时间时设置clear_due_at=true，不能同时传due_at；保留未指定字段。计划项使用计划编辑能力。任务在确认前变化会拒绝修改，须重新查询并确认。",
		"修改权限范围内普通任务的标题、说明、截止时间和预计工时。", "medium", "worker.tasks",
		[]string{"修改任务", "任务改名", "任务改截止日期", "edit task", "update task deadline"}, []string{"把客户回访任务改名为客户复访", "把合同检查任务的截止时间改到明天下午五点", "取消刚才任务的截止时间"}, []string{"tasks", "plans", "notifications"}, "",
	), "task_id", "先查询确定的普通任务 ID")
	appcontract.MustRegister[editVisibleTaskInput, map[string]any](catalog, editTask)
	deleteTask := withPathParameter(workerAction(
		"delete_visible_task", http.MethodPost, "/api/tasks/{task_id}/agent-delete", "删除普通任务",
		"先查询唯一普通任务详情及version，再经确认软删除这一项。任务在确认前变化会拒绝操作。不得用于计划项、永久删除或停止重复模板。",
		"删除当前权限范围内的一项普通任务。", "high", "worker.tasks",
		[]string{"删除任务", "移除任务", "delete task"}, []string{"删除客户回访这项普通任务"}, []string{"tasks", "plans"}, "",
	), "task_id", "先查询确定的普通任务 ID")
	deleteTask.Destructive = true
	appcontract.MustRegister[deleteVisibleTaskInput, map[string]any](catalog, deleteTask)
	commentTask := withPathParameter(workerAction(
		"comment_visible_task", http.MethodPost, "/api/tasks/{task_id}/agent-comment", "发表任务评论",
		"先查询唯一可见任务，再按用户明确内容发表评论。评论和通知投递任务持久化；可通过评论查询查看聊天镜像同步状态。",
		"在当前用户有权限查看的任务下添加留言或反馈。", "medium", "worker.tasks",
		[]string{"发表任务评论", "任务留言", "给任务反馈", "comment on task"}, []string{"在客户回访任务下留言说资料已经补齐"}, []string{"tasks", "notifications"}, "",
	), "task_id", "先查询确定的任务 ID")
	appcontract.MustRegister[addVisibleTaskCommentInput, map[string]any](catalog, commentTask)

	acceptTask := taskPathAction(
		"accept_my_task", "accept", "接受我的任务", "接受或领取当前用户有权处理的任务。必须先查询确定唯一 task_id。",
		"接受、领取或确认接收当前用户的任务。", "medium", []string{"接任务", "接受任务", "领取任务"},
	)
	acceptTask.Capability.Examples = []string{"帮我接受客户回访任务", "领取合同检查任务"}
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, acceptTask)
	startTask := taskPathAction(
		"start_my_task", "start", "开始我的任务", "将当前用户负责的任务标记为已开始。必须先查询确定唯一 task_id。",
		"开始执行当前用户负责的任务。", "medium", []string{"开始任务", "任务开工"},
	)
	startTask.Capability.Examples = []string{"把客户回访任务标记为开始执行", "开始执行合同检查任务"}
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, startTask)
	complete := taskPathAction(
		"complete_my_task", "complete", "完成我的任务", "完成当前用户负责的任务。必须先查询确定唯一 task_id，并向用户确认完成说明。",
		"把当前用户负责的一项任务标记完成并填写完成说明。", "high", []string{"完成任务", "任务做完了", "标记完成", "任务点完成"},
	)
	complete.Capability.Examples = []string{"把客户回访任务点完成，说明已经联系并记录结果", "帮我把检查合同这个任务点完成"}
	complete.Capability.AntiExamples = []string{"把张三负责的合同任务标记完成", "把任务转派给张三"}
	complete.Capability.ParameterHints = json.RawMessage(`{"resolvers":{"task_id":{"entity_type":"task","output_field":"key","required":true}}}`)
	appcontract.MustRegister[completeTaskInput, map[string]any](catalog, complete)
	updateProgress := taskPathAction(
		"update_my_task_progress", "progress", "更新我的任务进度状态", "把任务设为正常、延期或阻塞；状态直接生效并在任务下留言。",
		"更新当前用户负责的任务为正常、延期或阻塞状态。", "medium", []string{"任务延期", "任务卡住了", "恢复正常"},
	)
	updateProgress.Capability.Examples = []string{"把客户回访任务设为延期，原因是客户改期", "把合同检查任务设为阻塞"}
	appcontract.MustRegister[taskProgressInput, map[string]any](catalog, updateProgress)
	appcontract.MustRegister[markMyNotificationsReadInput, map[string]any](catalog, workerAction(
		"mark_my_notifications_read", http.MethodPost, "/api/notifications/agent-read", "标记我的通知已读",
		"先查询本人通知并确定固定通知 ID；全部已读需读完分页后分批执行。只会修改当前登录用户收到的指定通知。确认后新到的通知保持未读。",
		"将本人指定通知或查询得到的全部未读通知标为已读。", "low", "worker.tasks",
		[]string{"通知已读", "全部通知已读", "清除未读通知", "mark notifications read"},
		[]string{"把我刚才查看的通知标记已读", "把我当前所有未读通知标记已读"}, []string{"notifications"}, "",
	))

	createReminder := workerAction(
		"create_my_reminder", http.MethodPost, "/api/reminders", "创建我的提醒", "为当前用户创建个人提醒。时间不明确时必须追问。",
		"为当前用户创建指定时间的个人提醒。", "medium", "worker.reminders", []string{"提醒我", "创建提醒", "到点叫我"},
		[]string{"明天下午三点提醒我给客户回电话"}, []string{"reminders"}, "cancel_my_reminder",
	)
	appcontract.MustRegister[createReminderInput, map[string]any](catalog, createReminder)
	completeReminder := withPathParameter(workerAction(
		"complete_my_reminder", http.MethodPost, "/api/reminders/{reminder_id}/done", "完成我的提醒",
		"把当前用户的提醒标记完成。必须先查询确定唯一 reminder_id。", "把当前用户的一条提醒标记完成。",
		"medium", "worker.reminders", []string{"提醒完成", "完成提醒"}, nil, []string{"reminders"}, "",
	), "reminder_id", "提醒 ID")
	completeReminder.Capability.Examples = []string{"把给客户回电话的提醒标记完成"}
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, completeReminder)
	cancelReminder := withPathParameter(workerAction(
		"cancel_my_reminder", http.MethodDelete, "/api/reminders/{reminder_id}", "取消我的提醒",
		"取消当前用户的提醒。必须先查询确定唯一 reminder_id。", "取消当前用户的一条提醒。",
		"high", "worker.reminders", []string{"删除提醒", "取消提醒"}, nil, []string{"reminders"}, "",
	), "reminder_id", "提醒 ID")
	cancelReminder.Destructive = true
	appcontract.MustRegister[appcontract.NoBody, map[string]any](catalog, cancelReminder)
	registerWorkerP0Operations(catalog)
	registerWorkerTaskFlowOperations(catalog)
	registerWorkerTeamReadOperations(catalog)
	return catalog
}

func workerReadOperation(
	id, path, summary, description, semanticSummary, permission string,
	priority, cacheTTL int, aliases, examples, antiExamples []string,
) appcontract.Operation {
	groundingInstruction := "回答只能复述本次结果中明确存在的事实和数字；不得自行计算比例、差值、排名或补充结果中没有的日期与数量。"
	operation := appcontract.Operation{
		ID: id, Method: http.MethodGet, Path: path, Summary: summary, Description: description + groundingInstruction,
		RequiredPermission: permission, ReadOnly: true, Idempotent: true,
		VoiceEnabled: true, ChatEnabled: true, TimeoutMS: 5000, CacheTTLSeconds: cacheTTL,
		Capability: appcontract.Capability{
			Kind: "query", Domain: "work", RiskLevel: "low", ConfirmationPolicy: "never",
			SemanticSummary: semanticSummary, Aliases: aliases, Examples: examples, AntiExamples: antiExamples,
			SkillID: "work-planning", SkillPriority: priority,
		},
		ResponseDescription: summary + "结果。" + groundingInstruction,
	}
	switch id {
	case "list_visible_tasks":
		operation.Capability.ReferenceKind = "task_list_v1"
	case "get_visible_task_detail":
		operation.Capability.ReferenceKind = "task_detail_v1"
	}
	return operation
}

func workerAction(
	id, method, path, summary, description, semanticSummary, risk, permission string,
	aliases, examples, invalidates []string,
	compensatingTool string,
) appcontract.Operation {
	operation := appcontract.Operation{
		ID: id, Method: method, Path: path, Summary: summary, Description: description,
		RequiredPermission: permission, Idempotent: true, VoiceEnabled: true, ChatEnabled: true,
		Capability: appcontract.Capability{
			Kind: "command", Domain: "work", RiskLevel: risk, ConfirmationPolicy: "always",
			SemanticSummary: semanticSummary, Aliases: aliases, Examples: examples, SkillID: "work-planning", SkillPriority: 80,
		},
		Action: &appcontract.Action{
			RiskLevel: risk, ConfirmationPolicy: "always", IdempotencyMode: "required", RetryLimit: 0,
			ExpiresAfterSeconds: 600, CompensatingTool: compensatingTool, Invalidates: invalidates,
		},
		ResponseDescription: summary + "结果",
	}
	switch id {
	case "edit_visible_task", "delete_visible_task", "comment_visible_task", "accept_my_task", "start_my_task", "complete_my_task", "update_my_task_progress",
		"transfer_task", "reschedule_task", "delay_task", "block_task", "resume_task":
		operation.Action.PreviewTarget = &appcontract.PreviewTarget{
			Tool: "get_visible_task_detail", IDParameter: "task_id", IDsParameter: "ids",
			ObjectField: "task", IDField: "id", TitleField: "message", VersionField: "version", Label: "任务",
		}
	}
	return operation
}

func taskPathAction(id, action, summary, description, semanticSummary, risk string, aliases []string) appcontract.Operation {
	operation := workerAction(id, http.MethodPost, "/api/tasks/{task_id}/"+action, summary, description, semanticSummary, risk,
		"worker.tasks", aliases, nil, []string{"tasks", "plans"}, "")
	return withPathParameter(operation, "task_id", "任务标题或任务 ID；Gateway 会在当前用户可见任务中解析唯一任务")
}

func withPathParameter(operation appcontract.Operation, name, description string) appcontract.Operation {
	if operation.PathParameterDescriptions == nil {
		operation.PathParameterDescriptions = map[string]string{}
	}
	operation.PathParameterDescriptions[name] = description
	return operation
}
