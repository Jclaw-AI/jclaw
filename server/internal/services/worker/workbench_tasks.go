package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type WorkbenchTask struct {
	ID        string             `json:"id"`
	Revision  int64              `json:"revision"`
	ProjectID string             `json:"project_id"`
	CycleID   string             `json:"cycle_id"`
	Title     string             `json:"title"`
	Criteria  string             `json:"criteria"`
	Kind      string             `json:"kind"`
	Issue     *WorkbenchIssueRef `json:"issue"`

	Scope     string            `json:"scope,omitempty"`
	StartAt   string            `json:"start_at,omitempty"`
	DueAt     string            `json:"due_at,omitempty"`
	UpdatedAt string            `json:"updated_at"`
	Assignee  WorkbenchAssignee `json:"assignee"`
	URL       string            `json:"url"`
	Version   int64             `json:"version"`
	FetchedAt string            `json:"fetched_at"`
}

type WorkbenchIssueRef struct {
	Repository string `json:"repository"`
	Number     int64  `json:"number"`
}

type WorkbenchAssignee struct {
	PersonID      string `json:"person_id"`
	GitHub        string `json:"github"`
	JClawUsername string `json:"jclaw_username"`
}

type workbenchTaskFeed struct {
	SchemaVersion int             `json:"schema_version"`
	Version       int64           `json:"version"`
	FetchedAt     string          `json:"fetched_at"`
	Tasks         []WorkbenchTask `json:"tasks"`
}

const (
	workbenchTaskContractHeader = "X-JClaw-Task-Contract"
	workbenchTaskContract       = "stage-tasks-v1"
)

func workbenchTaskScope(v string) string {
	switch v = strings.TrimSpace(v); v {
	case "stage", "ongoing", "cycle":
		return v
	}
	return ""
}

func workbenchTaskDate(v string) string {
	v = strings.TrimSpace(v)
	if _, err := time.Parse("2006-01-02", v); err == nil {
		return v
	}
	if _, err := time.Parse(time.RFC3339, v); err == nil {
		return v
	}
	return ""
}

var errWorkbenchUnavailable = errors.New("工作台任务暂不可用，请稍后重试或联系管理员检查连接配置")

func (s *Service) workbenchFeedURL(name, explicit string) string {
	if explicit = strings.TrimSpace(explicit); explicit != "" {
		return explicit
	}
	goals := strings.TrimSpace(s.config.WorkbenchGoalsURL)
	if strings.HasSuffix(goals, "/goals") {
		return strings.TrimSuffix(goals, "/goals") + "/" + name
	}
	return ""
}

func (s *Service) workbenchGet(ctx context.Context, rawURL string) ([]byte, error) {
	return s.workbenchGetLimit(ctx, rawURL, 1024*1024)
}

func (s *Service) workbenchGetLimit(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	return s.workbenchGetQuery(ctx, rawURL, nil, limit)
}

func (s *Service) workbenchGetQuery(ctx context.Context, rawURL string, query url.Values, limit int64) ([]byte, error) {
	status, data, err := s.workbenchGetStatus(ctx, rawURL, query, limit)
	if err != nil || status != http.StatusOK {
		return nil, errWorkbenchUnavailable
	}
	return data, nil
}

func (s *Service) workbenchGetStatus(ctx context.Context, rawURL string, query url.Values, limit int64) (int, []byte, error) {
	return s.workbenchGetStatusHeaders(ctx, rawURL, query, limit, nil)
}

func (s *Service) workbenchGetStatusHeaders(ctx context.Context, rawURL string, query url.Values, limit int64, extra http.Header) (int, []byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return 0, nil, errWorkbenchUnavailable
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	raw, err := os.ReadFile(s.config.WorkbenchTokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, " \r\n\t") {
		return 0, nil, errWorkbenchUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, nil, errWorkbenchUnavailable
	}
	for k, vs := range extra {
		if !strings.EqualFold(k, "Authorization") {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := s.workbenchHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, errWorkbenchUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return 0, nil, errWorkbenchUnavailable
	}
	return http.StatusOK, data, nil
}

func (s *Service) fetchWorkbenchTasks(ctx context.Context) (workbenchTaskFeed, error) {
	var feed workbenchTaskFeed

	status, data, err := s.workbenchGetStatusHeaders(ctx, s.workbenchFeedURL("work-items", s.config.WorkbenchWorkItemsURL), nil, 1024*1024,
		http.Header{workbenchTaskContractHeader: []string{workbenchTaskContract}})
	if err != nil || status != http.StatusOK {
		return feed, errWorkbenchUnavailable
	}
	if json.Unmarshal(data, &feed) != nil || feed.SchemaVersion != 1 || len(feed.Tasks) > 2000 {
		return workbenchTaskFeed{}, errWorkbenchUnavailable
	}
	for i := range feed.Tasks {
		task := &feed.Tasks[i]
		if !workbenchDailyIDPattern.MatchString(task.ID) || !workbenchDailyIDPattern.MatchString(task.ProjectID) || !workbenchDailyIDPattern.MatchString(task.CycleID) {
			return workbenchTaskFeed{}, errWorkbenchUnavailable
		}
		switch task.Kind {
		case "development":

			if task.Issue != nil && (!workbenchDailyRepoPattern.MatchString(task.Issue.Repository) || task.Issue.Number <= 0) {
				return workbenchTaskFeed{}, errWorkbenchUnavailable
			}
		case "non_code":
			task.Issue = nil
		default:
			return workbenchTaskFeed{}, errWorkbenchUnavailable
		}
		task.Scope, task.StartAt, task.DueAt = workbenchTaskScope(task.Scope), workbenchTaskDate(task.StartAt), workbenchTaskDate(task.DueAt)
		task.Assignee.JClawUsername = normalizeUsername(task.Assignee.JClawUsername)
		task.Version, task.FetchedAt = feed.Version, feed.FetchedAt
	}
	return feed, nil
}

func (s *Service) handleWorkbenchTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	target := normalizeUsername(firstString(r.URL.Query().Get("target_user"), identity.Username))
	if !s.canManagePlanOf(r, identity.Username, target) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权查看该员工的工作台任务"})
		return
	}
	eligible, err := s.workbenchGoalEligible(r.Context(), target)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对员工部门"})
		return
	}
	if !eligible {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "tasks": []any{}})
		return
	}
	feed, err := s.fetchWorkbenchTasks(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": false, "tasks": []any{}, "message": err.Error()})
		return
	}
	mine := []WorkbenchTask{}
	for _, task := range feed.Tasks {
		if task.Assignee.JClawUsername == target {
			mine = append(mine, task)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": true, "tasks": mine, "version": feed.Version, "fetched_at": feed.FetchedAt})
}

func (s *Service) resolveWorkbenchTask(w http.ResponseWriter, r *http.Request, body map[string]any, owner string, existing any) (any, bool, bool) {
	raw, present := body["workbench_task"]
	if !present {
		return nil, false, true
	}
	eligible, err := s.workbenchGoalEligible(r.Context(), owner)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对员工部门"})
		return nil, true, false
	}
	if !eligible {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "仅本部 AI 部门计划支持关联工作台任务"})
		return nil, true, false
	}
	if raw == nil {
		return nil, true, true
	}
	id := stringFromAny(mapFromAny(raw)["id"])
	if !workbenchDailyIDPattern.MatchString(id) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请选择有效的工作台任务"})
		return nil, true, false
	}
	var snapshot WorkbenchTask
	if oldBytes, _ := json.Marshal(existing); json.Unmarshal(oldBytes, &snapshot) == nil && snapshot.ID == id {
		return workbenchTaskGoal(w, body, snapshot, existing)
	}
	feed, err := s.fetchWorkbenchTasks(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
		return nil, true, false
	}
	for _, task := range feed.Tasks {
		if task.ID != id {
			continue
		}
		if task.Assignee.JClawUsername != normalizeUsername(owner) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "该工作台任务没有分派给这位员工"})
			return nil, true, false
		}
		return workbenchTaskGoal(w, body, task, task)
	}
	writeJSON(w, http.StatusConflict, map[string]any{"error": "工作台任务已变更或不在当期，请刷新后重新选择"})
	return nil, true, false
}

func workbenchTaskGoal(w http.ResponseWriter, body map[string]any, task WorkbenchTask, snapshot any) (any, bool, bool) {
	if requested, has := body["workbench_goal"]; has && requested != nil {
		ref := mapFromAny(requested)
		if stringFromAny(ref["project_id"]) != task.ProjectID || stringFromAny(ref["cycle_id"]) != task.CycleID {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "工作台任务与所选目标不一致"})
			return nil, true, false
		}
	} else {
		body["workbench_goal"] = map[string]any{"project_id": task.ProjectID, "cycle_id": task.CycleID}
	}
	return snapshot, true, true
}

func parseWorkbenchRefs(raw any) (map[string]any, error) {
	out := map[string]any{"issue_refs": []any{}, "evidence": []any{}}
	if raw == nil {
		return out, nil
	}
	refs, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("workbench_refs 必须是对象")
	}
	issuesRaw, _ := refs["issue_refs"].([]any)
	if refs["issue_refs"] != nil && issuesRaw == nil {
		return nil, errors.New("issue_refs 必须是数组")
	}
	if len(issuesRaw) > 20 {
		return nil, errors.New("issue_refs 最多 20 条")
	}
	issues := []any{}
	seen := map[string]bool{}
	for _, entry := range issuesRaw {
		m, _ := entry.(map[string]any)
		repo, number := stringFromAny(m["repository"]), numFromAny(m["number"])
		if !workbenchDailyRepoPattern.MatchString(repo) || number <= 0 || number != float64(int64(number)) {
			return nil, errors.New("Issue 引用须为 example-org 仓库短名 + 正整数编号")
		}
		key := repo + "#" + strconv.FormatInt(int64(number), 10)
		if seen[key] {
			continue
		}
		seen[key] = true
		issues = append(issues, map[string]any{"repository": repo, "number": int64(number)})
	}
	evidenceRaw, _ := refs["evidence"].([]any)
	if refs["evidence"] != nil && evidenceRaw == nil {
		return nil, errors.New("evidence 必须是数组")
	}
	if len(evidenceRaw) > 30 {
		return nil, errors.New("成果引用最多 30 条")
	}
	evidence := []any{}
	for _, entry := range evidenceRaw {
		m, _ := entry.(map[string]any)
		kind, repo := stringFromAny(m["kind"]), stringFromAny(m["repository"])
		switch kind {
		case "pr", "test", "deployment":
			number := numFromAny(m["number"])
			if !workbenchDailyRepoPattern.MatchString(repo) || number <= 0 || number != float64(int64(number)) {
				return nil, errors.New("PR / 测试 / 部署引用须为仓库短名 + 正整数编号")
			}
			evidence = append(evidence, map[string]any{"kind": kind, "repository": repo, "number": int64(number)})
		case "commit":
			sha := stringFromAny(m["sha"])
			if !workbenchDailyRepoPattern.MatchString(repo) || !workbenchDailyShaPattern.MatchString(sha) {
				return nil, errors.New("commit 引用须为仓库短名 + 完整 40 位小写 SHA")
			}
			evidence = append(evidence, map[string]any{"kind": kind, "repository": repo, "sha": sha})
		case "document":
			title, link := strings.TrimSpace(stringFromAny(m["title"])), strings.TrimSpace(stringFromAny(m["url"]))
			parsed, err := url.Parse(link)
			if title == "" || len([]rune(title)) > 200 || err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || len(link) > 2048 {
				return nil, errors.New("文档引用须有标题(≤200 字)和 HTTPS 地址")
			}
			evidence = append(evidence, map[string]any{"kind": kind, "title": title, "url": link})
		default:
			return nil, errors.New("成果引用类型只能是 pr / commit / test / deployment / document")
		}
	}
	out["issue_refs"], out["evidence"] = issues, evidence
	return out, nil
}
