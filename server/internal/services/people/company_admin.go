package people

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

var (
	ErrCompanyInherited = errors.New("company_inherited")

	ErrCrossCompanyDepartment = errors.New(orgboundary.ErrorCode)
	ErrCompanyNotFound        = errors.New("company not found")

	ErrDepartmentRequired = errors.New("department_required")
)

func departmentCompanyTx(ctx context.Context, tx *sql.Tx, parentID string, refGiven bool, ref string, fallback string) (string, error) {
	ref = strings.TrimSpace(ref)
	if parentID != "" {
		if refGiven && ref != "" {
			return "", ErrCompanyInherited
		}
		var companyID string
		if err := tx.QueryRowContext(ctx, `SELECT company_id::text FROM departments WHERE id = $1::uuid`, parentID).Scan(&companyID); err != nil {
			return "", err
		}
		return companyID, nil
	}
	if !refGiven {
		return firstString(fallback, orgboundary.HQCompanyID), nil
	}
	if ref == "" {
		return orgboundary.HQCompanyID, nil
	}
	var companyID string
	err := tx.QueryRowContext(ctx, `
SELECT id::text FROM companies
WHERE active AND (`+sqlref.UUIDEq("id", "$1")+` OR lower(code) = lower($1))
LIMIT 1`, ref).Scan(&companyID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrCompanyNotFound
	}
	return companyID, err
}

func departmentWriteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrCompanyInherited):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "company_inherited", "message": "子部门的公司跟随顶层部门,不能单独指定"})
	case errors.Is(err, ErrCrossCompanyDepartment):
		writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody("只能管理本公司的部门;跨公司需要 org.company.view_all"))
	case errors.Is(err, ErrCompanyNotFound):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "company not found"})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
	}
}

func (s *Service) companyResolver() *orgboundary.Resolver {
	if s.boundary == nil {
		s.boundary = orgboundary.New(s.db)
	}
	return s.boundary
}

func viewerOf(identity requestauth.Identity) orgboundary.Viewer {
	return orgboundary.Viewer{Username: identity.Username, UID: identity.UID, Roles: identity.Roles}
}

func (s *Service) departmentGuard(r *http.Request) (DepartmentCompanyGuard, error) {
	identity, ok := s.sessionIdentity(r)
	if !ok {
		return DepartmentCompanyGuard{}, errors.New("not authenticated")
	}
	resolver := s.companyResolver()

	visible, err := resolver.VisibleCompanyUsernames(r.Context(), viewerOf(identity))
	if err != nil {
		return DepartmentCompanyGuard{}, err
	}
	return departmentGuardFor(r.Context(), resolver, viewerOf(identity), visible == nil)
}

func filterDepartmentsForGuard(items []DepartmentRecord, guard DepartmentCompanyGuard) []DepartmentRecord {
	if guard.ViewAll {
		return items
	}
	out := make([]DepartmentRecord, 0, len(items))
	for _, item := range items {
		if guard.allows(item.CompanyID) {
			out = append(out, item)
		}
	}
	return out
}

type companyRecord struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
	Kind string `json:"kind"`

	ParentID        string `json:"parent_id"`
	Active          bool   `json:"active"`
	SortOrder       int    `json:"sort_order"`
	MMTeamID        string `json:"mm_team_id"`
	DepartmentCount int    `json:"department_count"`
	MemberCount     int    `json:"member_count"`
}

var companyCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

func (s *Service) handleAdminCompaniesRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		scope := companyAdminScopeFrom(r)
		all, err := s.listCompanies(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		items := make([]companyRecord, 0, len(all))
		for _, item := range all {
			if scope.covers(item.ID) {
				items = append(items, item)
			}
		}
		rootID, err := s.companyResolver().RootID(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		viewerScope := map[string]any{"all": scope.all, "company_ids": scope.idList()}
		payload := map[string]any{"ok": true, "items": items, "count": len(items), "root_id": rootID, "viewer_scope": viewerScope}

		if scope.all {
			holders, err := s.viewAllHolders(r.Context())
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not load view_all holders: " + err.Error()})
				return
			}
			payload["view_all_holders"] = holders
		}
		writeJSON(w, http.StatusOK, payload)
	case http.MethodPost:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		code := strings.ToLower(strings.TrimSpace(body.stringValue("code")))
		name := strings.TrimSpace(body.stringValue("name"))
		kind := strings.TrimSpace(body.stringValue("kind"))
		if !companyCodePattern.MatchString(code) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "code must match ^[a-z][a-z0-9_-]{1,31}$"})
			return
		}
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name required"})
			return
		}

		if kind != "branch" && kind != "subsidiary" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind must be branch or subsidiary"})
			return
		}
		scope := companyAdminScopeFrom(r)

		if kind == "subsidiary" && !scope.all {
			writeRootAdminRequired(w, "新建子公司需要集团级管理权")
			return
		}
		parentRef := strings.TrimSpace(body.stringValue("parent_id"))
		parentID := ""
		if parentRef == "" {
			if !scope.all {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "parent_id required", "message": "请选择上级节点"})
				return
			}
			rootID, err := s.companyResolver().RootID(r.Context())
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			parentID = rootID
		} else {
			parent, found, err := s.getCompany(r.Context(), parentRef)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found || !parent.Active {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "parent_not_found", "message": "上级节点不存在或已停用"})
				return
			}
			if !scope.covers(parent.ID) {
				writeCompanyScopeForbidden(w, "上级节点不在你的管理范围内")
				return
			}
			parentID = parent.ID
		}
		var id string
		err := s.db.QueryRowContext(r.Context(), `
INSERT INTO companies (code, name, kind, sort_order, parent_id)
VALUES ($1, $2, $3, $4, $5::uuid)
ON CONFLICT (code) DO NOTHING
RETURNING id::text`, code, name, kind, intFromAny(body["sort_order"]), parentID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "company code already exists"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.companyResolver().Invalidate()
		record, _, err := s.getCompany(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}

		mmTeam := s.autoCreateCompanyTeam(r.Context(), record)
		if refreshed, found, err := s.getCompany(r.Context(), id); err == nil && found {
			record = refreshed
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "company": record, "mm_team": mmTeam})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleAdminCompaniesNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/companies/"), "/")
	scope := companyAdminScopeFrom(r)
	if rest == "mm-sync" {
		if !scope.all {
			writeRootAdminRequired(w, "同步 Mattermost team 需要集团级管理权")
			return
		}
		s.handleCompanyMMSync(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	ref := strings.TrimSpace(parts[0])
	if len(parts) == 2 && parts[1] == "mm-team" && ref != "" {
		if !scope.all {
			writeRootAdminRequired(w, "建 Mattermost team 需要集团级管理权")
			return
		}
		s.handleCompanyMMTeamCreate(w, r, ref)
		return
	}
	grantID := ""
	if len(parts) == 3 && parts[1] == "grants" {
		grantID = strings.TrimSpace(parts[2])
		parts = parts[:2]
	}
	if ref == "" || len(parts) > 2 || (len(parts) == 2 && parts[1] != "assign-preview" && parts[1] != "settings" && parts[1] != "grants") {
		http.NotFound(w, r)
		return
	}
	current, found, err := s.getCompany(r.Context(), ref)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	if !found || !scope.covers(current.ID) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "company not found"})
		return
	}
	if len(parts) == 2 && parts[1] == "grants" {
		s.handleCompanyGrants(w, r, current, grantID)
		return
	}
	if len(parts) == 2 && parts[1] == "settings" {
		s.handleCompanySettings(w, r, current)
		return
	}
	if len(parts) == 2 {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		s.handleCompanyAssignPreview(w, r, current)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, current)
	case http.MethodPatch:
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		name := current.Name
		if value, ok := optionalBodyString(body, "name"); ok {
			name = strings.TrimSpace(value)
			if name == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "name required"})
				return
			}
		}
		active := current.Active
		if _, ok := body["active"]; ok {
			active = boolFromAny(body["active"])
		}
		if current.Kind == "hq" && !active {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "hq cannot be deactivated"})
			return
		}
		if !active && current.DepartmentCount > 0 {

			writeJSON(w, http.StatusConflict, map[string]any{"error": "company still has departments", "department_count": current.DepartmentCount})
			return
		}
		if !active && current.Active {
			var children int
			if err := s.db.QueryRowContext(r.Context(), `SELECT count(*) FROM companies WHERE parent_id = $1::uuid AND active`, current.ID).Scan(&children); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if children > 0 {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "company still has children", "child_count": children})
				return
			}
		}

		kind := current.Kind
		if value, ok := optionalBodyString(body, "kind"); ok && strings.TrimSpace(value) != current.Kind {
			kind = strings.TrimSpace(value)
			if current.Kind == "hq" || (kind != "branch" && kind != "subsidiary") {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind must be branch or subsidiary (hq cannot change)"})
				return
			}
			if !scope.all {
				writeRootAdminRequired(w, "切换分公司 / 子公司需要集团级管理权")
				return
			}
		}

		parentID := current.ParentID
		if value, ok := optionalBodyString(body, "parent_id"); ok && strings.TrimSpace(value) != "" && strings.TrimSpace(value) != current.ParentID {
			if current.ParentID == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "root cannot move"})
				return
			}
			parent, found, err := s.getCompany(r.Context(), value)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found || !parent.Active {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "parent_not_found", "message": "上级节点不存在或已停用"})
				return
			}
			if !scope.covers(parent.ID) {
				writeCompanyScopeForbidden(w, "新的上级节点不在你的管理范围内")
				return
			}

			if !scope.all {
				resolver := s.companyResolver()
				from, err := resolver.LegalEntityOf(r.Context(), current.ParentID)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				to, err := resolver.LegalEntityOf(r.Context(), parent.ID)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				if from.ID != to.ID && current.Kind != "subsidiary" {
					writeRootAdminRequired(w, "跨法人挪节点需要集团级管理权")
					return
				}
			}
			parentID = parent.ID
		}
		sortOrder := current.SortOrder
		if _, ok := body["sort_order"]; ok {
			sortOrder = intFromAny(body["sort_order"])
		}

		mmTeamID := current.MMTeamID
		if value, ok := optionalBodyString(body, "mm_team_id"); ok && strings.TrimSpace(value) != current.MMTeamID {
			if !scope.all {
				writeRootAdminRequired(w, "改 Mattermost team 需要集团级管理权")
				return
			}
			mmTeamID = strings.TrimSpace(value)
		}
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		defer tx.Rollback()
		if parentID != current.ParentID {
			if err := companyMoveTx(r.Context(), tx, current.ID, parentID); err != nil {
				if errors.Is(err, errCompanyCycle) {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "company_cycle", "message": "不能挪到自己的下级节点下面"})
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		if _, err := tx.ExecContext(r.Context(), `
UPDATE companies SET name = $2, active = $3, sort_order = $4, mm_team_id = NULLIF($5, ''), kind = $6, updated_at = now() WHERE id = $1::uuid`,
			current.ID, name, active, sortOrder, mmTeamID, kind); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if err := tx.Commit(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.companyResolver().Invalidate()
		record, _, err := s.getCompany(r.Context(), current.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "company": record})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleCompanyAssignPreview(w http.ResponseWriter, r *http.Request, target companyRecord) {
	body, ok := readEmployeeBody(w, r)
	if !ok {
		return
	}
	refs := toStringSlice(body["department_ids"])
	if len(refs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "department_ids required"})
		return
	}
	type deptPreview struct {
		ID              string   `json:"id"`
		Name            string   `json:"name"`
		FromCompanyID   string   `json:"from_company_id"`
		FromCompanyName string   `json:"from_company_name"`
		Error           string   `json:"error,omitempty"`
		MovingUsernames []string `json:"moving_usernames"`
	}
	departments := []deptPreview{}
	moving := 0
	for _, ref := range refs {
		var item deptPreview
		var parentID string
		err := s.db.QueryRowContext(r.Context(), `
SELECT d.id::text, d.name, COALESCE(d.parent_department_id::text, ''), d.company_id::text, COALESCE(c.name, '')
FROM departments d LEFT JOIN companies c ON c.id = d.company_id
WHERE `+sqlref.UUIDEq("d.id", "$1")+` OR lower(d.key) = lower($1)
LIMIT 1`, strings.TrimSpace(ref)).Scan(&item.ID, &item.Name, &parentID, &item.FromCompanyID, &item.FromCompanyName)
		if errors.Is(err, sql.ErrNoRows) {
			departments = append(departments, deptPreview{ID: ref, Error: "department not found", MovingUsernames: []string{}})
			continue
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		item.MovingUsernames = []string{}
		if parentID != "" {
			item.Error = "company_inherited"
			departments = append(departments, item)
			continue
		}
		if item.FromCompanyID != target.ID {
			users, err := s.departmentTreeUsernames(r.Context(), item.ID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			item.MovingUsernames = users
			moving += len(users)
		}
		departments = append(departments, item)
	}

	movingUsers := map[string]bool{}
	movingList := []string{}
	for _, item := range departments {
		for _, username := range item.MovingUsernames {
			if !movingUsers[username] {
				movingUsers[username] = true
				movingList = append(movingList, username)
			}
		}
	}
	groups := []companyGroupPlan{}
	groupsNote := ""

	var groupsCount any = 0
	if client := s.groupClient(); client == nil {
		groupsNote = "未配置 Mattermost,无法预览受影响的群"
		groupsCount = nil
	} else if len(movingList) > 0 {
		companyOf := func(username string) (string, error) {
			if movingUsers[username] {
				return target.ID, nil
			}
			company, err := s.companyResolver().CompanyOf(r.Context(), username)
			return company.ID, err
		}
		planned, err := s.planCompanyGroupRemovals(r.Context(), client, movingList, companyOf)
		if err != nil {
			groupsNote = "受影响的群暂时无法预览:" + err.Error()
			groupsCount = nil
		} else {
			groups = planned
			groupsCount = len(groups)
		}
	}

	hiddenFrom, err := s.hiddenFromCount(r.Context(), movingList)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not compute hidden_from_count: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"company":           target,
		"departments":       departments,
		"moving_count":      moving,
		"groups":            groups,
		"groups_count":      groupsCount,
		"groups_note":       groupsNote,
		"hidden_from_count": hiddenFrom,
	})
}

func (s *Service) departmentTreeUsernames(ctx context.Context, departmentID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH RECURSIVE subtree AS (
  SELECT id, 0 AS depth FROM departments WHERE id = $1::uuid
  UNION ALL
  SELECT child.id, subtree.depth + 1
  FROM departments child JOIN subtree ON child.parent_department_id = subtree.id
  WHERE subtree.depth < 32
)
SELECT DISTINCT lower(u.username)
FROM subtree
JOIN employee_profiles ep ON ep.department_id = subtree.id
JOIN users u ON u.id = ep.user_id
WHERE COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted')
ORDER BY 1`, departmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		out = append(out, username)
	}
	return out, rows.Err()
}

const companySelect = `
SELECT c.id::text, c.code, c.name, c.kind, COALESCE(c.parent_id::text, ''), c.active, c.sort_order, COALESCE(c.mm_team_id, ''),
  (SELECT COUNT(*) FROM departments d WHERE d.company_id = c.id)::int,
  (SELECT COUNT(DISTINCT ep.user_id) FROM departments d
     JOIN employee_profiles ep ON ep.department_id = d.id
     JOIN users u ON u.id = ep.user_id
   WHERE d.company_id = c.id AND COALESCE(u.status, 'active') NOT IN ('disabled', 'deleted'))::int
FROM companies c`

func scanCompany(row interface{ Scan(dest ...any) error }) (companyRecord, error) {
	var c companyRecord
	err := row.Scan(&c.ID, &c.Code, &c.Name, &c.Kind, &c.ParentID, &c.Active, &c.SortOrder, &c.MMTeamID, &c.DepartmentCount, &c.MemberCount)
	return c, err
}

func (s *Service) listCompanies(ctx context.Context) ([]companyRecord, error) {
	rows, err := s.db.QueryContext(ctx, companySelect+` ORDER BY (c.kind = 'hq') DESC, c.sort_order, c.code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []companyRecord{}
	for rows.Next() {
		c, err := scanCompany(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

func (s *Service) getCompany(ctx context.Context, ref string) (companyRecord, bool, error) {
	c, err := scanCompany(s.db.QueryRowContext(ctx, companySelect+` WHERE `+sqlref.UUIDEq("c.id", "$1")+` OR lower(c.code) = lower($1) LIMIT 1`, strings.TrimSpace(ref)))
	if errors.Is(err, sql.ErrNoRows) {
		return companyRecord{}, false, nil
	}
	if err != nil {
		return companyRecord{}, false, err
	}
	return c, true, nil
}

func (s *Service) hiddenFromCount(ctx context.Context, moving []string) (int, error) {
	if len(moving) == 0 || s.db == nil {
		return 0, nil
	}
	resolver := s.companyResolver()
	movingSet := map[string]bool{}
	origins := map[string]bool{}
	for _, username := range moving {
		username = normalizeUsername(username)
		movingSet[username] = true
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return 0, err
		}
		origins[company.ID] = true
	}
	employees, err := s.activeEmployeeUsernames(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, username := range employees {
		if movingSet[username] {
			continue
		}
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return 0, err
		}
		if !origins[company.ID] {
			continue
		}
		holds, err := resolver.HoldsViewAll(ctx, username)
		if err != nil {
			return 0, err
		}
		if !holds {
			count++
		}
	}
	return count, nil
}

func (s *Service) activeEmployeeUsernames(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT lower(u.username) FROM users u JOIN employee_profiles ep ON ep.user_id = u.id
WHERE u.status = 'active' AND u.principal_type = 'employee' AND ep.active
ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, err
		}
		out = append(out, username)
	}
	return out, rows.Err()
}
