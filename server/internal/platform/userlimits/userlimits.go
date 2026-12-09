package userlimits

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
)

func TaskOnly(ctx context.Context, db *sql.DB, username string) bool {
	restricted, err := TaskOnlyStrict(ctx, db, username)
	if err != nil {

		etagjson.MarkDegraded(ctx)
		return false
	}
	return restricted
}

func TaskOnlyStrict(ctx context.Context, db *sql.DB, username string) (bool, error) {
	if db == nil {
		return false, nil
	}
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" {
		return false, nil
	}
	var restricted bool
	err := db.QueryRowContext(ctx,
		`SELECT task_only FROM chat_user_restrictions WHERE username = $1`, username).Scan(&restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return restricted, nil
}
