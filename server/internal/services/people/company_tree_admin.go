package people

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type companyAdminScope struct {
	identity requestauth.Identity
	all      bool
	ids      map[string]bool
}

func (c companyAdminScope) covers(companyID string) bool {
	return c.all || c.ids[strings.ToLower(strings.TrimSpace(companyID))]
}

func (c companyAdminScope) idList() []string {
	out := make([]string, 0, len(c.ids))
	for id := range c.ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

type companyAdminScopeKey struct{}

func companyAdminScopeFrom(r *http.Request) companyAdminScope {
	scope, _ := r.Context().Value(companyAdminScopeKey{}).(companyAdminScope)
	return scope
}

func (s *Service) companiesAdminGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.db == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "company admin requires database"})
			return
		}
		identity, ok := s.sessionIdentity(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
			return
		}
		all, ids, err := s.companyResolver().CompanyAdminScope(r.Context(), viewerOf(identity))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company permission"})
			return
		}
		if !all && len(ids) == 0 {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "company_admin_required", "message": "没有任何公司节点的管理权"})
			return
		}
		scope := companyAdminScope{identity: identity, all: all, ids: map[string]bool{}}
		for _, id := range ids {
			scope.ids[strings.ToLower(id)] = true
		}
		next(w, r.WithContext(context.WithValue(r.Context(), companyAdminScopeKey{}, scope)))
	}
}

func writeCompanyScopeForbidden(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusForbidden, map[string]any{"error": "company_scope_forbidden", "message": message})
}

func writeRootAdminRequired(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusForbidden, map[string]any{"error": "company_root_admin_required", "message": message})
}

func companyMoveTx(ctx context.Context, tx *sql.Tx, companyID, newParentID string) error {
	if _, err := tx.ExecContext(ctx, `SELECT id FROM companies ORDER BY id FOR UPDATE`); err != nil {
		return err
	}
	var cycle bool
	if err := tx.QueryRowContext(ctx, `
WITH RECURSIVE up AS (
  SELECT id, parent_id, 0 AS depth FROM companies WHERE id = $2::uuid
  UNION ALL
  SELECT c.id, c.parent_id, up.depth + 1 FROM companies c JOIN up ON c.id = up.parent_id WHERE up.depth < 64
)
SELECT EXISTS (SELECT 1 FROM up WHERE id = $1::uuid)`, companyID, newParentID).Scan(&cycle); err != nil {
		return err
	}
	if cycle {
		return errCompanyCycle
	}
	_, err := tx.ExecContext(ctx, `UPDATE companies SET parent_id = $2::uuid, updated_at = now() WHERE id = $1::uuid`, companyID, newParentID)
	return err
}

var errCompanyCycle = errors.New("company_cycle")

type companyGrantRecord struct {
	ID          string `json:"id"`
	SubjectType string `json:"subject_type"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	RoleKey     string `json:"role_key,omitempty"`
	RoleName    string `json:"role_name,omitempty"`
	CompanyID   string `json:"company_id"`
	CompanyName string `json:"company_name"`
	Level       string `json:"level"`
	GrantedBy   string `json:"granted_by"`
	Note        string `json:"note"`
	CreatedAt   string `json:"created_at"`

	Inherited bool `json:"inherited"`
}

func (s *Service) companyGrantsOn(ctx context.Context, companyID string) ([]companyGrantRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT g.id::text, g.subject_type, g.company_id::text, c.name, g.level,
  COALESCE(lower(u.username), ''), COALESCE(NULLIF(u.display_name, ''), u.username, ''),
  COALESCE(r.key, ''), COALESCE(r.name, ''), COALESCE(lower(gb.username), ''), g.note, g.created_at
FROM company_scope_grants g
JOIN companies c ON c.id = g.company_id
LEFT JOIN users u ON u.id = g.user_id
LEFT JOIN roles r ON r.id = g.role_id
LEFT JOIN users gb ON gb.id = g.granted_by
WHERE g.company_id = $1::uuid
ORDER BY g.subject_type DESC, 6, 8`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []companyGrantRecord{}
	for rows.Next() {
		var g companyGrantRecord
		var created time.Time
		if err := rows.Scan(&g.ID, &g.SubjectType, &g.CompanyID, &g.CompanyName, &g.Level, &g.Username, &g.DisplayName,
			&g.RoleKey, &g.RoleName, &g.GrantedBy, &g.Note, &created); err != nil {
			return nil, err
		}
		g.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Service) handleCompanyGrants(w http.ResponseWriter, r *http.Request, company companyRecord, grantID string) {
	scope := companyAdminScopeFrom(r)
	if !scope.covers(company.ID) {
		writeCompanyScopeForbidden(w, "这个节点不在你的管理范围内")
		return
	}
	resolver := s.companyResolver()
	viewer := viewerOf(scope.identity)
	switch {
	case r.Method == http.MethodGet && grantID == "":
		ancestors, err := resolver.AncestorsOf(r.Context(), company.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		items := []companyGrantRecord{}
		hidden := 0
		for i, id := range ancestors {
			grants, err := s.companyGrantsOn(r.Context(), id)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			for _, g := range grants {
				g.Inherited = i > 0

				if g.Inherited && g.SubjectType == "user" {
					ok, err := resolver.Allows(r.Context(), viewer, g.Username)
					if err != nil {
						writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
						return
					}
					if !ok {
						hidden++
						continue
					}
				}
				items = append(items, g)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "company": company, "items": items, "hidden_inherited_count": hidden})
	case r.Method == http.MethodPost && grantID == "":
		body, ok := readEmployeeBody(w, r)
		if !ok {
			return
		}
		username := normalizeUsername(body.stringValue("username"))
		level := strings.TrimSpace(body.stringValue("level"))
		if username == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "username required"})
			return
		}
		if level != "view" && level != "admin" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "level must be view or admin"})
			return
		}
		var userID string
		err := s.db.QueryRowContext(r.Context(), `
SELECT id::text FROM users u WHERE lower(u.username) = $1 AND `+activePeopleFilter+` ORDER BY username LIMIT 1`, username).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "user_not_found", "message": "找不到这个在职员工"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		visible, err := resolver.Allows(r.Context(), viewer, username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !visible {
			writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody("只能授权给你看得到的人"))
			return
		}
		note := strings.TrimSpace(body.stringValue("note"))
		var id string
		err = s.db.QueryRowContext(r.Context(), `
INSERT INTO company_scope_grants (subject_type, user_id, company_id, level, granted_by, note)
VALUES ('user', $1::uuid, $2::uuid, $3,
  (SELECT id FROM users WHERE lower(username) = lower($4) ORDER BY username LIMIT 1), $5)
ON CONFLICT (user_id, company_id) WHERE subject_type = 'user'
DO UPDATE SET level = excluded.level, granted_by = excluded.granted_by, note = excluded.note
RETURNING id::text`, userID, company.ID, level, scope.identity.Username, note).Scan(&id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		resolver.Invalidate()
		plan, warning := s.reconcileGranteeTeams(r.Context(), username)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "mm_teams": plan, "mm_team_warning": warning})
	case r.Method == http.MethodDelete && grantID != "":
		var subjectType, grantee string
		err := s.db.QueryRowContext(r.Context(), `
SELECT g.subject_type, COALESCE(lower(u.username), '')
FROM company_scope_grants g LEFT JOIN users u ON u.id = g.user_id
WHERE `+sqlref.UUIDEq("g.id", "$1")+` AND g.company_id = $2::uuid`, grantID, company.ID).Scan(&subjectType, &grantee)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "grant not found"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if subjectType != "user" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "role_grant_read_only", "message": "角色授权随角色走,在权限管理里改角色"})
			return
		}
		if grantee == normalizeUsername(scope.identity.Username) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot_revoke_self", "message": "不能撤自己的授权,请找上级管理员"})
			return
		}
		if _, err := s.db.ExecContext(r.Context(), `DELETE FROM company_scope_grants WHERE `+sqlref.UUIDEq("id", "$1"), grantID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		resolver.Invalidate()
		plan, warning := s.reconcileGranteeTeams(r.Context(), grantee)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mm_teams": plan, "mm_team_warning": warning})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) reconcileGranteeTeams(ctx context.Context, username string) (companyTeamPlan, string) {
	mmIDs, err := s.mattermostUserIDs(ctx, []string{username})
	if err != nil {
		return companyTeamPlan{Username: username, Error: err.Error()}, "MM team 调整失败:" + err.Error() + "(授权已保存,可在公司页点「同步 MM team」重试)"
	}
	return s.reconcileUserTeams(ctx, username, mmIDs[normalizeUsername(username)])
}
