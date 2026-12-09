package people

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/personmatch"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/appcontract"
)

type findPeopleInput struct {
	Query      string `json:"q,omitempty" jsonschema:"姓名、账号、角色或关键词" jclaw:"maxLength=80"`
	Department string `json:"department,omitempty" jsonschema:"部门名称；不限定时省略" jclaw:"maxLength=80"`
	Limit      int    `json:"limit,omitempty" jsonschema:"最多返回人数，默认 10" jclaw:"minimum=1,maximum=20"`
}

var peopleAgentCatalog = buildPeopleAgentContract()

func AgentContractOperations() []appcontract.Operation { return peopleAgentCatalog.Operations() }

func buildPeopleAgentContract() *appcontract.Catalog {
	catalog := appcontract.MustNew(peopleBaseManifest(), appcontract.Options{
		Title: "JClaw People Actions", Version: "1.2.0",
		Description: "Privacy-filtered people discovery for Agent entity resolution.",
	})
	catalog.MustAddSkill(appcontract.Skill{
		ID: "people-directory", Name: "人员与组织", Domain: "people", Version: 3,
		Description:  "按姓名、账号、部门和角色查找在职同事。",
		Instructions: "涉及某个人的动作必须先用 find_person 查找并确认唯一账号；同名或未找到时向用户追问，不得猜测。",
		Aliases:      []string{"同事", "员工", "人员", "通讯录", "部门", "组织"},
		Examples:     []string{"帮我在通讯录里查找 lisi", "张三的账号是什么", "找一下销售部的李经理", "公司有几个叫王伟的人"},
		AntiExamples: []string{"查询组织架构"},
	})
	appcontract.MustRegister[findPeopleInput, map[string]any](catalog, appcontract.Operation{
		ID: "find_person", Method: http.MethodGet, Path: "/api/agent-actions/people/search",
		Summary: "查找人员", Description: "只返回当前用户可用于协作的在职人员基础字段，不返回凭证或管理字段。",
		RequiredPermission: "people.employee.read", ReadOnly: true, Idempotent: true, VoiceEnabled: true, ChatEnabled: true,
		TimeoutMS: 3000, CacheTTLSeconds: 300,
		Capability: appcontract.Capability{
			Kind: "query", Domain: "people", RiskLevel: "low", ConfirmationPolicy: "never",
			SemanticSummary: "按姓名、账号、部门或角色查找在职同事并返回唯一账号。", SkillID: "people-directory", SkillPriority: 100,
			Aliases:      []string{"找人", "查员工", "通讯录查找", "谁是", "账号是什么"},
			Examples:     []string{"帮我在通讯录里查找 lisi", "帮我找张三", "销售部有哪些人", "李经理的账号是什么"},
			AntiExamples: []string{"查询公司人数", "查询部门人数", "查询组织架构"},
		},
	})
	registerPeopleSelfServiceOperations(catalog)
	return catalog
}

func (s *Service) handleAgentPeopleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.signedSessionIdentity(w, r)
	if !ok {
		return
	}
	employees, err := s.visibleEmployees(r.Context(), identity)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	rawQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	query := strings.ToLower(rawQuery)
	department := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("department")))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	people := make([]map[string]any, 0, limit)
	for username, record := range employees {
		if !activePeopleRecord(username, record) {
			continue
		}
		username = normalizeUsername(firstString(record.stringValue("username"), username))
		displayName := firstString(record.stringValue("display_name"), username)
		role := firstString(record.stringValue("role"), "member")
		dept := strings.TrimSpace(record.stringValue("department"))
		if department != "" && !strings.Contains(strings.ToLower(dept), department) {
			continue
		}
		haystack := strings.ToLower(strings.Join([]string{username, displayName, role, dept, strings.Join(record.stringSlice("skills"), " ")}, " "))

		score := 0
		if query != "" {
			score = personmatch.Score(rawQuery, username, displayName)
			if score == 0 && strings.Contains(haystack, query) {
				score = 10
			}
			if score == 0 {
				continue
			}
		}
		people = append(people, map[string]any{
			"username": username, "display_name": displayName, "role": role, "department": dept, "_score": score,
		})
	}
	sort.Slice(people, func(i, j int) bool {
		if a, b := intFromAny(people[i]["_score"]), intFromAny(people[j]["_score"]); a != b {
			return a > b
		}
		return strings.Compare(stringFromAny(people[i]["display_name"]), stringFromAny(people[j]["display_name"])) < 0
	})
	if len(people) > 0 && query != "" && intFromAny(people[0]["_score"]) >= 90 {

		best := intFromAny(people[0]["_score"])
		kept := people[:0]
		for _, person := range people {
			if intFromAny(person["_score"]) >= best || intFromAny(person["_score"]) >= 90 {
				kept = append(kept, person)
			}
		}
		people = kept
	}
	for _, person := range people {
		delete(person, "_score")
	}
	if len(people) > limit {
		people = people[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"people": people, "count": len(people), "query": query})
}
