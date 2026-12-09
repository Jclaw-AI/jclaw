package people

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

var errCompanyTeamUnavailable = errors.New("mm_unavailable")

type companyTeamMemberPlan struct {
	Username   string   `json:"username"`
	ViewAll    bool     `json:"view_all"`
	Join       []string `json:"join"`
	Leave      []string `json:"leave"`
	TeamsAfter []string `json:"teams_after"`
	Skipped    string   `json:"skipped,omitempty"`
	Error      string   `json:"error,omitempty"`
}

type companyTeamCreateResult struct {
	DryRun          bool                    `json:"dry_run"`
	TeamName        string                  `json:"team_name"`
	DisplayName     string                  `json:"display_name"`
	TeamID          string                  `json:"team_id,omitempty"`
	Created         bool                    `json:"created"`
	Members         []companyTeamMemberPlan `json:"members"`
	WillJoin        []string                `json:"will_join"`
	WillLeaveHQTeam []string                `json:"will_leave_hq_team"`
	Aligned         int                     `json:"aligned"`
	Warnings        []string                `json:"warnings"`
}

var mmTeamNameUnsafe = regexp.MustCompile(`[^a-z0-9-]`)

func companyTeamName(code string) string {
	name := "jclaw-" + mmTeamNameUnsafe.ReplaceAllString(strings.ToLower(strings.TrimSpace(code)), "-")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

func (s *Service) companyTeamAffected(ctx context.Context, companyID string) ([]string, map[string]bool, error) {
	employees, err := s.activeEmployeeUsernames(ctx)
	if err != nil {
		return nil, nil, err
	}
	resolver := s.companyResolver()
	out := []string{}
	viewAll := map[string]bool{}
	for _, username := range employees {
		holds, err := resolver.HoldsViewAll(ctx, username)
		if err != nil {
			return nil, nil, err
		}
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return nil, nil, err
		}
		if holds || company.ID == companyID {
			out = append(out, username)
			viewAll[username] = holds
		}
	}
	return out, viewAll, nil
}

func (s *Service) companyTeamLabels(ctx context.Context, teams map[string]string) map[string]string {
	labels := map[string]string{}
	companies, _ := s.companyResolver().Companies(ctx)
	names := map[string]string{orgboundary.HQCompanyID: "本部"}
	for _, company := range companies {
		if strings.TrimSpace(company.Name) != "" {
			names[company.ID] = company.Name
		}
	}
	for companyID, team := range teams {
		labels[team] = firstNonEmpty(names[companyID], team)
	}
	return labels
}

func labelTeams(ids []string, labels map[string]string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, firstNonEmpty(labels[id], id))
	}
	sort.Strings(out)
	return out
}

func (s *Service) buildCompanyTeamPlans(ctx context.Context, client teamMembershipClient, companyID string, teams map[string]string, labels map[string]string, apply bool, result *companyTeamCreateResult) error {
	usernames, viewAll, err := s.companyTeamAffected(ctx, companyID)
	if err != nil {
		return err
	}
	mmIDs, err := s.mattermostUserIDs(ctx, usernames)
	if err != nil {
		return err
	}
	hqTeam := teams[orgboundary.HQCompanyID]
	result.Members = []companyTeamMemberPlan{}
	result.WillJoin = []string{}
	result.WillLeaveHQTeam = []string{}
	for _, username := range usernames {
		plan := s.planUserTeamsWith(ctx, client, username, mmIDs[normalizeUsername(username)], teams)
		if apply && plan.Error == "" && plan.changes() {
			plan = applyUserTeams(ctx, client, plan)
			if plan.Error == "" {
				result.Aligned++
			} else {
				result.Warnings = append(result.Warnings, "「"+username+"」的 MM team 调整失败:"+plan.Error+"(公司页点「同步 MM team」可重试)")
			}
		}
		after := map[string]bool{}
		for _, team := range plan.Current {
			after[team] = true
		}
		for _, team := range plan.Add {
			after[team] = true
		}
		for _, team := range plan.Remove {
			delete(after, team)
		}
		afterIDs := []string{}
		for team := range after {
			afterIDs = append(afterIDs, team)
		}
		member := companyTeamMemberPlan{
			Username: plan.Username, ViewAll: viewAll[username],
			Join: labelTeams(plan.Add, labels), Leave: labelTeams(plan.Remove, labels), TeamsAfter: labelTeams(afterIDs, labels),
			Skipped: plan.Skipped, Error: plan.Error,
		}
		result.Members = append(result.Members, member)
		if len(plan.Add) > 0 {
			result.WillJoin = append(result.WillJoin, plan.Username)
		}
		for _, team := range plan.Remove {
			if hqTeam != "" && team == hqTeam {
				result.WillLeaveHQTeam = append(result.WillLeaveHQTeam, plan.Username)
			}
		}
	}
	return nil
}

func (s *Service) createCompanyTeam(ctx context.Context, company companyRecord, dryRun bool) (companyTeamCreateResult, int, string, error) {
	result := companyTeamCreateResult{DryRun: dryRun, TeamName: companyTeamName(company.Code), DisplayName: company.Name, Warnings: []string{}}
	if company.Kind == "hq" || company.ID == orgboundary.HQCompanyID {
		return result, http.StatusBadRequest, "company_is_hq", errors.New("本部用全局 MM team,不需要单独建")
	}
	if strings.TrimSpace(company.MMTeamID) != "" {
		return result, http.StatusConflict, "company_has_team", errors.New("这家公司已经有 MM team 了")
	}
	read := s.teamClient()
	if read == nil || normalizePeopleMattermostAPIURL(s.config.MattermostAPIURL) == "" || s.mattermostAdminToken() == "" {
		return result, http.StatusServiceUnavailable, "mm_unavailable", errors.New("Mattermost 未配置(需要 MM API 与管理员 token),暂时不能建 team")
	}
	s.companyResolver().Invalidate()
	teams, err := s.companyTeams(ctx)
	if err != nil {
		return result, http.StatusInternalServerError, "internal", err
	}
	if dryRun {
		placeholder := "new:" + result.TeamName
		teams[company.ID] = placeholder
		labels := s.companyTeamLabels(ctx, teams)
		labels[placeholder] = company.Name + "(新建)"
		if err := s.buildCompanyTeamPlans(ctx, read, company.ID, teams, labels, false, &result); err != nil {
			return result, http.StatusInternalServerError, "internal", err
		}
		return result, http.StatusOK, "", nil
	}
	teamID, err := s.createCompanyMattermostTeam(ctx, result.TeamName, company.Name)
	if err != nil {
		return result, http.StatusBadGateway, "mm_team_create_failed", errors.New("建 MM team 失败:" + truncatePeopleText(err.Error(), 300))
	}
	result.TeamID = teamID
	result.Created = true
	if _, err := s.db.ExecContext(ctx, `UPDATE companies SET mm_team_id = $2, updated_at = now() WHERE `+sqlref.UUIDEq("id", "$1"), company.ID, teamID); err != nil {
		result.Warnings = append(result.Warnings, "MM team 已建好(id "+teamID+"),但写回公司失败:"+err.Error()+"。请在公司页把 mm_team_id 设为这个 id。")
		return result, http.StatusOK, "", nil
	}
	s.companyResolver().Invalidate()
	teams[company.ID] = teamID
	labels := s.companyTeamLabels(ctx, teams)
	if err := s.buildCompanyTeamPlans(ctx, read, company.ID, teams, labels, true, &result); err != nil {
		result.Warnings = append(result.Warnings, "MM team 已建好,但对齐成员时出错:"+err.Error()+"(公司页点「同步 MM team」可重试)")
	}
	return result, http.StatusOK, "", nil
}

func (s *Service) handleCompanyMMTeamCreate(w http.ResponseWriter, r *http.Request, ref string) {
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
	company, found, err := s.getCompany(r.Context(), ref)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "公司不存在", "code": "not_found"})
		return
	}
	result, status, code, err := s.createCompanyTeam(r.Context(), company, dryRun)
	if err != nil {
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error(), "code": code, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "company": map[string]any{"id": company.ID, "code": company.Code, "name": company.Name}, "mm_team": result})
}

func (s *Service) autoCreateCompanyTeam(ctx context.Context, company companyRecord) map[string]any {
	result, _, code, err := s.createCompanyTeam(ctx, company, false)
	out := map[string]any{"created": result.Created, "team_id": result.TeamID, "team_name": result.TeamName, "aligned": result.Aligned, "warnings": result.Warnings}
	switch {
	case code == "mm_unavailable":
		out["warning"] = "公司已建成。Mattermost 未配置,暂未建 MM team;配置后在公司页点「创建 MM team」。"
	case err != nil:
		out["warning"] = "公司已建成,但自动建 MM team 失败:" + err.Error() + "。可稍后在公司页点「创建 MM team」重试。"
	case len(result.Warnings) > 0:
		out["warning"] = "公司已建成,MM team 也已建好,但有部分成员没对齐:" + strings.Join(result.Warnings, ";")
	}
	return out
}
