package people

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	mmsync "github.com/Jclaw-AI/jclaw/server/internal/services/mattermost"
)

type companyTeamPlan struct {
	Username string   `json:"username"`
	MMUserID string   `json:"mm_user_id"`
	Add      []string `json:"add"`
	Remove   []string `json:"remove"`
	Skipped  string   `json:"skipped,omitempty"`
	Error    string   `json:"error,omitempty"`

	Current []string `json:"-"`
}

func (p companyTeamPlan) changes() bool { return len(p.Add) > 0 || len(p.Remove) > 0 }

func (s *Service) mattermostTeamClient() *mmsync.Client {
	return s.mattermostAdminClient()
}

func (s *Service) companyTeams(ctx context.Context) (map[string]string, error) {
	companies, err := s.companyResolver().Companies(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, company := range companies {
		team := strings.TrimSpace(company.MMTeamID)
		if team == "" && company.ID == orgboundary.HQCompanyID {
			team = strings.TrimSpace(s.config.MattermostTeamID)
		}
		if team != "" {
			out[company.ID] = team
		}
	}
	return out, nil
}

func (s *Service) planUserTeams(ctx context.Context, client teamMembershipClient, username, mmUserID string) companyTeamPlan {
	teams, err := s.companyTeams(ctx)
	if err != nil {
		return companyTeamPlan{Username: normalizeUsername(username), MMUserID: strings.TrimSpace(mmUserID), Add: []string{}, Remove: []string{}, Error: err.Error()}
	}
	return s.planUserTeamsWith(ctx, client, username, mmUserID, teams)
}

func (s *Service) planUserTeamsWith(ctx context.Context, client teamMembershipClient, username, mmUserID string, teams map[string]string) companyTeamPlan {
	plan := companyTeamPlan{Username: normalizeUsername(username), MMUserID: strings.TrimSpace(mmUserID), Add: []string{}, Remove: []string{}}
	if plan.MMUserID == "" {
		plan.Skipped = "没有 MM 账号"
		return plan
	}
	resolver := s.companyResolver()
	viewAll, err := resolver.CanSeeAllCompanies(ctx, orgboundary.Viewer{Username: plan.Username})
	if err != nil {
		plan.Error = err.Error()
		return plan
	}
	desired := map[string]bool{}
	if viewAll {
		for _, team := range teams {
			desired[team] = true
		}
	} else {
		company, err := resolver.CompanyOf(ctx, plan.Username)
		if err != nil {
			plan.Error = err.Error()
			return plan
		}
		team, ok := teams[company.ID]
		if !ok {
			plan.Skipped = "公司「" + firstString(company.Name, company.ID) + "」还没配置 MM team,暂不调整"
			return plan
		}
		desired[team] = true
	}
	managed := map[string]bool{}
	for _, team := range teams {
		managed[team] = true
	}
	current, err := client.UserTeamIDs(ctx, plan.MMUserID)
	if err != nil {
		plan.Error = err.Error()
		return plan
	}
	have := map[string]bool{}
	plan.Current = append([]string{}, current...)
	for _, team := range current {
		have[team] = true
		if managed[team] && !desired[team] {
			plan.Remove = append(plan.Remove, team)
		}
	}
	for team := range desired {
		if !have[team] {
			plan.Add = append(plan.Add, team)
		}
	}
	sort.Strings(plan.Add)
	sort.Strings(plan.Remove)
	return plan
}

type teamMembershipClient interface {
	UserTeamIDs(ctx context.Context, userID string) ([]string, error)
	JoinTeamID(ctx context.Context, teamID string, userID string) error
	LeaveTeam(ctx context.Context, teamID string, userID string) error
}

func applyUserTeams(ctx context.Context, client teamMembershipClient, plan companyTeamPlan) companyTeamPlan {
	for _, team := range plan.Add {
		if err := client.JoinTeamID(ctx, team, plan.MMUserID); err != nil {
			plan.Error = err.Error()
			return plan
		}
	}
	for _, team := range plan.Remove {
		if err := client.LeaveTeam(ctx, team, plan.MMUserID); err != nil {
			plan.Error = err.Error()
			return plan
		}
	}
	return plan
}

func (s *Service) reconcileUserTeams(ctx context.Context, username, mmUserID string) (companyTeamPlan, string) {
	client := s.teamClient()
	if client == nil {
		return companyTeamPlan{Username: username, Skipped: "未配置 Mattermost"}, ""
	}
	s.companyResolver().Invalidate()
	plan := applyUserTeams(ctx, client, s.planUserTeams(ctx, client, username, mmUserID))
	if plan.Error != "" {
		return plan, "MM team 调整失败:" + plan.Error + "(jclaw 已保存,可在公司页点「同步 MM team」重试)"
	}
	if plan.Skipped != "" && plan.Skipped != "没有 MM 账号" {
		return plan, plan.Skipped
	}
	return plan, ""
}

func (s *Service) teamClient() teamMembershipClient {
	if s.teamClientOverride != nil {
		return s.teamClientOverride
	}
	if client := s.mattermostTeamClient(); client != nil {
		return client
	}
	return nil
}

func (s *Service) reconcileUsernamesTeams(ctx context.Context, usernames []string, dryRun bool) ([]companyTeamPlan, error) {
	client := s.teamClient()
	if client == nil {
		return []companyTeamPlan{}, nil
	}
	s.companyResolver().Invalidate()
	mmIDs, err := s.mattermostUserIDs(ctx, usernames)
	if err != nil {
		return nil, err
	}
	plans := make([]companyTeamPlan, 0, len(usernames))
	for _, username := range usernames {
		plan := s.planUserTeams(ctx, client, username, mmIDs[normalizeUsername(username)])
		if !dryRun && plan.Error == "" && plan.changes() {
			plan = applyUserTeams(ctx, client, plan)
		}
		if plan.changes() || plan.Error != "" || (plan.Skipped != "" && plan.Skipped != "没有 MM 账号") {
			plans = append(plans, plan)
		}
	}
	return plans, nil
}

func (s *Service) mattermostUserIDs(ctx context.Context, usernames []string) (map[string]string, error) {
	out := map[string]string{}
	if s.db == nil || len(usernames) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT lower(username), COALESCE(mattermost_user_id, '') FROM users WHERE lower(username) = ANY($1)`, lowerAll(usernames))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var username, id string
		if err := rows.Scan(&username, &id); err != nil {
			return nil, err
		}
		out[username] = id
	}
	return out, rows.Err()
}

func lowerAll(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = normalizeUsername(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func (s *Service) handleCompanyMMSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readEmployeeBody(w, r)
	if !ok {
		return
	}
	dryRun := true
	if _, has := body["dry_run"]; has {
		dryRun = boolFromAny(body["dry_run"])
	}
	if s.teamClient() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "Mattermost 未配置"})
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `
SELECT lower(u.username) FROM users u JOIN employee_profiles ep ON ep.user_id = u.id
WHERE u.status = 'active' AND u.principal_type = 'employee' AND ep.active
ORDER BY 1`)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	usernames := []string{}
	for rows.Next() {
		var username string
		if rows.Scan(&username) == nil {
			usernames = append(usernames, username)
		}
	}
	rows.Close()
	plans, err := s.reconcileUsernamesTeams(r.Context(), usernames, dryRun)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dry_run": dryRun, "checked": len(usernames), "changes": plans})
}

func employeeBodyTouchesDepartment(body EmployeeRecord) bool {
	for _, key := range []string{"department", "department_id", "department_key", "department_ref"} {
		if _, ok := body[key]; ok {
			return true
		}
	}
	return false
}

func departmentRefGiven(body EmployeeRecord) bool {
	for _, key := range []string{"department_id", "department_key", "department_ref"} {
		if strings.TrimSpace(body.stringValue(key)) != "" {
			return true
		}
	}
	return false
}
