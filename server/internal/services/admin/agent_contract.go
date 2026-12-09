package admin

import (
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
)

type holidayReadItem struct {
	Date    string `json:"date"`
	Country string `json:"country"`
	Name    string `json:"name"`
	Status  string `json:"status"`
}

type holidayReadStats struct {
	Total            int `json:"total"`
	Approved         int `json:"approved"`
	UpcomingApproved int `json:"upcoming_approved"`
}

type holidayListResponse struct {
	Holidays []holidayReadItem `json:"holidays"`
	Stats    holidayReadStats  `json:"stats"`
}

var adminAgentCatalog = buildAdminAgentContract()

func AgentContractOperations() []appcontract.Operation { return adminAgentCatalog.Operations() }

func buildAdminAgentContract() *appcontract.Catalog {
	catalog := appcontract.MustNew(adminBaseManifest(), appcontract.Options{
		Title:       "JClaw Admin Agent Actions",
		Description: "Shared holiday-calendar reads.",
		Version:     "1.0.0",
	})
	catalog.MustAddSkill(appcontract.Skill{
		ID: "holiday-calendar", Name: "节假日安排", Domain: "calendar", Version: 1,
		Description:  "查询 JClaw 中全员可见的节假日日期、国家、名称和审核状态。",
		Instructions: "只陈述接口返回的节假日事实；不要把节假日安排解释为个人请假、考勤或放假调休政策，也不要暴露数据来源和内部元数据。",
		Aliases:      []string{"节假日", "放假安排", "法定假日", "假期日历", "哪天放假"},
		Examples:     []string{"今年有哪些节假日", "最近的法定假日是哪天", "查询中国和日本的放假安排"},
		AntiExamples: []string{"JClaw 最近有哪些重要功能动态", "JClaw 最近更新了什么功能", "我今天是否到岗", "查询我的请假审批", "修改节假日", "同步节假日"},
	})
	appcontract.MustRegister[appcontract.NoBody, holidayListResponse](catalog, appcontract.Operation{
		ID: "list_holidays", Method: http.MethodGet, Path: "/api/holidays/calendar",
		Summary: "查询节假日安排", Description: "仅返回全员可见且已批准的节假日日期、国家、名称、状态和汇总；不返回草稿、拒绝项、数据源、更新时间或内部元数据。",
		RequiredPermission: "admin.holidays.read", ReadOnly: true, Idempotent: true,
		VoiceEnabled: true, ChatEnabled: true, TimeoutMS: 5000, CacheTTLSeconds: 60,
		Capability: appcontract.Capability{
			Kind: "query", Domain: "calendar", RiskLevel: "low", ConfirmationPolicy: "never",
			SemanticSummary: "查询 JClaw 中全员可见的节假日和放假日期安排。", SkillID: "holiday-calendar", SkillPriority: 105,
			Aliases:      []string{"节假日安排", "法定假日", "放假日历", "最近什么时候放假"},
			Examples:     []string{"今年有哪些节假日", "最近的节假日是哪一天", "查询中日节假日安排"},
			AntiExamples: []string{"JClaw 最近有哪些重要功能动态", "JClaw 最近更新了什么功能", "查询我的考勤", "查询请假审批", "新增节假日", "同步节假日"},
		},
		ResponseDescription: "精简的节假日列表和状态汇总",
	})
	return catalog
}
