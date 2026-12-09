package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
)

// bootstrapAdmin links the Mattermost team, admin and bot created by the
// setup service to JClaw: a default department, the admin on the staff
// roster with the super_admin role, and the bot as a service account.
// Safe to run on every start.
func bootstrapAdmin(ctx context.Context, db *sql.DB) error {
	admin := bootstrapPrincipal{
		Username:     strings.TrimSpace(os.Getenv("JCLAW_ADMIN_USERNAME")),
		Email:        strings.TrimSpace(os.Getenv("JCLAW_ADMIN_EMAIL")),
		MattermostID: strings.TrimSpace(os.Getenv("JCLAW_ADMIN_MM_USER_ID")),
	}
	bot := bootstrapPrincipal{
		Username:     strings.TrimSpace(os.Getenv("JCLAW_BOT_USERNAME")),
		MattermostID: strings.TrimSpace(os.Getenv("JCLAW_BOT_USER_ID")),
	}
	teamID := strings.TrimSpace(os.Getenv("JCLAW_MM_TEAM_ID"))
	if admin.Username == "" || admin.MattermostID == "" || bot.Username == "" || bot.MattermostID == "" || teamID == "" {
		return fmt.Errorf("JCLAW_ADMIN_USERNAME, JCLAW_ADMIN_MM_USER_ID, JCLAW_BOT_USERNAME, JCLAW_BOT_USER_ID and JCLAW_MM_TEAM_ID are required")
	}
	companyName := strings.TrimSpace(os.Getenv("JCLAW_COMPANY_NAME"))
	departmentName := strings.TrimSpace(os.Getenv("JCLAW_DEPARTMENT_NAME"))

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const companyID = "00000000-0000-4000-8000-000000000001"
	if _, err := tx.ExecContext(ctx, `
UPDATE companies
   SET mm_team_id = $2,
       name = CASE WHEN $3 <> '' THEN $3 ELSE name END,
       updated_at = now()
 WHERE id = $1`, companyID, teamID, companyName); err != nil {
		return fmt.Errorf("company: %w", err)
	}

	var departmentID string
	if err := tx.QueryRowContext(ctx, `
INSERT INTO departments (key, name, company_id)
VALUES ('general', CASE WHEN $1 <> '' THEN $1 ELSE 'General' END, $2)
ON CONFLICT (key) DO UPDATE SET updated_at = departments.updated_at
RETURNING id`, departmentName, companyID).Scan(&departmentID); err != nil {
		return fmt.Errorf("department: %w", err)
	}

	adminID, err := upsertPrincipal(ctx, tx, admin, "employee")
	if err != nil {
		return fmt.Errorf("admin: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO employee_profiles (user_id, department, department_id, mattermost_username, active, directory_visible)
VALUES ($1, (SELECT name FROM departments WHERE id = $2), $2, $3, true, true)
ON CONFLICT (user_id) DO NOTHING`, adminID, departmentID, admin.Username); err != nil {
		return fmt.Errorf("admin profile: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO user_roles (user_id, role_id)
SELECT $1, id FROM roles WHERE key = 'super_admin'
ON CONFLICT (user_id) DO NOTHING`, adminID); err != nil {
		return fmt.Errorf("admin role: %w", err)
	}

	if _, err := upsertPrincipal(ctx, tx, bot, "service"); err != nil {
		return fmt.Errorf("bot: %w", err)
	}
	return tx.Commit()
}

type bootstrapPrincipal struct {
	Username     string
	Email        string
	MattermostID string
}

func upsertPrincipal(ctx context.Context, tx *sql.Tx, p bootstrapPrincipal, principalType string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `
INSERT INTO users (username, email, display_name, mattermost_user_id, principal_type, source)
VALUES ($1, NULLIF($2, ''), $1, $3, $4, 'mattermost')
ON CONFLICT (username) DO UPDATE
   SET mattermost_user_id = EXCLUDED.mattermost_user_id,
       principal_type = EXCLUDED.principal_type,
       updated_at = now()
RETURNING id`, p.Username, p.Email, p.MattermostID, principalType).Scan(&id)
	return id, err
}
