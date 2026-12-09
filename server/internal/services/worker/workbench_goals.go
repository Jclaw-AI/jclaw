package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

type WorkbenchGoal struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	CycleID     string `json:"cycle_id"`
	Title       string `json:"title"`
	Goal        string `json:"goal"`
	Criteria    string `json:"criteria"`
	StartAt     string `json:"start_at"`
	DueAt       string `json:"due_at"`
	URL         string `json:"url"`
	Version     int64  `json:"version"`
	FetchedAt   string `json:"fetched_at"`
}

type workbenchGoalFeed struct {
	SchemaVersion int             `json:"schema_version"`
	Version       int64           `json:"version"`
	FetchedAt     string          `json:"fetched_at"`
	Goals         []WorkbenchGoal `json:"goals"`

	ParticipantsSupported bool `json:"participants_supported,omitempty"`

	participants map[string]map[string]bool
}

func workbenchGoalKey(projectID, cycleID string) string { return projectID + "|" + cycleID }

func (s *Service) workbenchGoalEligible(ctx context.Context, username string) (bool, error) {
	employees, err := s.loadWorkerEmployees()
	if err != nil {
		return false, err
	}
	employee, exists := employees[normalizeUsername(username)]
	if !exists || !boolFromAny(employee["active"]) || !sameDept(workerDeptOf(employees, username), s.config.WorkbenchDepartment) {
		return false, nil
	}
	company, err := s.companyResolver().CompanyOf(ctx, username)
	if err != nil {
		return false, err
	}
	return company.ID == orgboundary.HQCompanyID, nil
}

func (s *Service) fetchWorkbenchGoals(ctx context.Context) (workbenchGoalFeed, error) {
	fail := errors.New("工作台目标暂不可用，请稍后重试或联系管理员检查连接配置")
	var feed workbenchGoalFeed
	u, err := url.Parse(s.config.WorkbenchGoalsURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return feed, fail
	}
	raw, err := os.ReadFile(s.config.WorkbenchTokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, " \r\n\t") {
		return feed, fail
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return feed, fail
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return feed, fail
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return feed, fail
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if err != nil || len(data) > 1024*1024 || json.Unmarshal(data, &feed) != nil || feed.SchemaVersion != 1 || len(feed.Goals) > 500 {
		return workbenchGoalFeed{}, fail
	}
	for i := range feed.Goals {
		g := &feed.Goals[i]
		if g.ProjectID == "" || g.CycleID == "" || len(g.ProjectID) > 128 || len(g.CycleID) > 128 {
			return workbenchGoalFeed{}, fail
		}
		g.Version, g.FetchedAt = feed.Version, feed.FetchedAt
	}
	if feed.ParticipantsSupported {
		var rows struct {
			Goals []struct {
				ProjectID    string `json:"project_id"`
				CycleID      string `json:"cycle_id"`
				Participants []struct {
					JClawUsername string `json:"jclaw_username"`
				} `json:"participants"`
			} `json:"goals"`
		}
		if json.Unmarshal(data, &rows) != nil {
			return workbenchGoalFeed{}, fail
		}
		feed.participants = map[string]map[string]bool{}
		for _, row := range rows.Goals {
			key := workbenchGoalKey(row.ProjectID, row.CycleID)
			if feed.participants[key] == nil {
				feed.participants[key] = map[string]bool{}
			}
			for _, p := range row.Participants {
				if name := normalizeUsername(p.JClawUsername); name != "" {
					feed.participants[key][name] = true
				}
			}
		}
	}
	return feed, nil
}

func (s *Service) handleWorkbenchGoals(w http.ResponseWriter, r *http.Request) {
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
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权查看该员工的目标选项"})
		return
	}
	eligible, err := s.workbenchGoalEligible(r.Context(), target)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对员工部门"})
		return
	}
	if !eligible {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "goals": []any{}})
		return
	}
	feed, err := s.fetchWorkbenchGoals(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": false, "goals": []any{}, "message": err.Error()})
		return
	}

	visibility := s.workbenchGoalVisibilityFor(r.Context(), feed, target)
	goals := []WorkbenchGoal{}
	for _, goal := range feed.Goals {
		if visibility.allows(goal.ProjectID, goal.CycleID) {
			goals = append(goals, goal)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "available": true, "goals": goals, "scope": visibility.scope(), "version": feed.Version, "fetched_at": feed.FetchedAt})
}

func (s *Service) resolveWorkbenchGoal(w http.ResponseWriter, r *http.Request, body map[string]any, owner string, existing any) (any, bool, bool) {
	raw, present := body["workbench_goal"]
	if !present {
		return nil, false, true
	}
	eligible, err := s.workbenchGoalEligible(r.Context(), owner)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对员工部门"})
		return nil, true, false
	}
	if !eligible {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "仅本部 AI 部门计划支持关联工作台目标"})
		return nil, true, false
	}
	if raw == nil {
		return nil, true, true
	}
	ref := mapFromAny(raw)
	pid, cid := stringFromAny(ref["project_id"]), stringFromAny(ref["cycle_id"])
	if pid == "" || cid == "" || len(pid) > 128 || len(cid) > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请选择有效的项目与本期目标"})
		return nil, true, false
	}
	oldBytes, _ := json.Marshal(existing)
	var old WorkbenchGoal
	if json.Unmarshal(oldBytes, &old) == nil && old.ProjectID == pid && old.CycleID == cid {
		return existing, true, true
	}
	feed, err := s.fetchWorkbenchGoals(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
		return nil, true, false
	}
	for _, goal := range feed.Goals {
		if goal.ProjectID == pid && goal.CycleID == cid {

			if !s.workbenchGoalVisibilityFor(r.Context(), feed, owner).allows(pid, cid) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": workbenchGoalNotParticipant, "code": "workbench_goal_not_participant"})
				return nil, true, false
			}
			return goal, true, true
		}
	}
	writeJSON(w, http.StatusConflict, map[string]any{"error": "本期目标已变更，请刷新后重新选择"})
	return nil, true, false
}

type workbenchGoalVisibility struct {
	supported bool
	feed      workbenchGoalFeed
	user      string
	viaTask   map[string]bool
}

func (s *Service) workbenchGoalVisibilityFor(ctx context.Context, feed workbenchGoalFeed, username string) workbenchGoalVisibility {
	v := workbenchGoalVisibility{supported: feed.ParticipantsSupported, feed: feed, user: normalizeUsername(username), viaTask: map[string]bool{}}
	if !v.supported {
		return v
	}
	if tasks, err := s.fetchWorkbenchTasks(ctx); err == nil {
		for _, task := range tasks.Tasks {
			if task.Assignee.JClawUsername == v.user {
				v.viaTask[workbenchGoalKey(task.ProjectID, task.CycleID)] = true
			}
		}
	}
	return v
}

func (v workbenchGoalVisibility) allows(projectID, cycleID string) bool {
	if !v.supported {
		return true
	}
	key := workbenchGoalKey(projectID, cycleID)
	return v.feed.participants[key][v.user] || v.viaTask[key]
}

func (v workbenchGoalVisibility) scope() string {
	if v.supported {
		return "participants"
	}
	return "department"
}

const workbenchGoalNotParticipant = "你不在该项目目标的参与人员中，请联系管理员在工作台添加"
