package worker

import (
	"context"
	"net/http"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/userlimits"
)

func (s *Service) taskOnlyRestricted(ctx context.Context, username string) bool {
	return userlimits.TaskOnly(ctx, s.db, normalizeUsername(username))
}

func (s *Service) taskOnlyUser(r *http.Request) (string, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		return "", false
	}
	username := normalizeUsername(identity.Username)
	if !s.taskOnlyRestricted(r.Context(), username) {
		return "", false
	}
	return username, true
}

func taskBelongsToUser(task map[string]any, username string) bool {
	if containsWorkerUsername(anyStrings(task["assignees"]), username) {
		return true
	}
	if normalizeUsername(stringFromAny(task["assignee"])) == username {
		return true
	}
	creator := firstNonEmpty(stringFromAny(task["created_by"]), stringFromAny(task["creator_username"]), stringFromAny(task["creator"]))
	return normalizeUsername(creator) == username
}

func filterTasksToOwn(tasks []map[string]any, username string) []map[string]any {
	out := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		if taskBelongsToUser(task, username) {
			out = append(out, task)
		}
	}
	return out
}

const taskOnlyPoolError = "管理员已将你的账号设为仅任务模式，任务池不可用"

func forceTaskPageFilterToSelf(filter taskPageFilter, username string) taskPageFilter {
	filter.Assignee = username
	filter.Creator = ""
	filter.Participants = nil
	return filter
}
