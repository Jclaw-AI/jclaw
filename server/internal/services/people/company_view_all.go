package people

import (
	"context"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

type viewAllHolder struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Via         string `json:"via"`
}

const activePeopleFilter = `u.status = 'active' AND u.principal_type = 'employee'
  AND EXISTS (SELECT 1 FROM employee_profiles ep WHERE ep.user_id = u.id AND ep.active)`

func (s *Service) viewAllHolders(ctx context.Context) ([]viewAllHolder, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT lower(u.username), COALESCE(NULLIF(u.display_name, ''), u.username),
  EXISTS (
    SELECT 1 FROM user_roles ur
    JOIN role_permissions rp ON rp.role_id = ur.role_id
    JOIN permissions p ON p.id = rp.permission_id
    WHERE ur.user_id = u.id AND p.key = $1) AS via_role
FROM users u
WHERE (
    EXISTS (
      SELECT 1 FROM user_roles ur
      JOIN role_permissions rp ON rp.role_id = ur.role_id
      JOIN permissions p ON p.id = rp.permission_id
      WHERE ur.user_id = u.id AND p.key = $1)
    OR EXISTS (
      SELECT 1 FROM user_permission_overrides o
      JOIN permissions p ON p.id = o.permission_id
      WHERE o.user_id = u.id AND p.key = $1 AND o.effect = 'grant'))
  AND NOT EXISTS (
      SELECT 1 FROM user_permission_overrides o
      JOIN permissions p ON p.id = o.permission_id
      WHERE o.user_id = u.id AND p.key = $1 AND o.effect = 'deny')
  AND `+activePeopleFilter+`
ORDER BY 1`, orgboundary.PermissionViewAll)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []viewAllHolder{}
	for rows.Next() {
		var holder viewAllHolder
		var viaRole bool
		if err := rows.Scan(&holder.Username, &holder.DisplayName, &viaRole); err != nil {
			return nil, err
		}
		holder.Via = "grant"
		if viaRole {
			holder.Via = "role"
		}
		out = append(out, holder)
	}
	return out, rows.Err()
}
