package call

import "context"

func (s *Service) taskOnlyRestricted(ctx context.Context, username string) bool {
	if s.db == nil {
		return false
	}
	username = normalizeUsername(username)
	if username == "" {
		return false
	}
	var v bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT task_only FROM chat_user_restrictions WHERE username = $1`, username).Scan(&v); err != nil {
		return false
	}
	return v
}

const taskOnlyCallError = "管理员已将你的账号设为仅任务模式，无法使用通话功能"
