package worker

import (
	"net/http"
	"strings"
)

func (s *Service) legacyTaskListVisible(w http.ResponseWriter, r *http.Request, tasks []map[string]any) ([]map[string]any, string, bool) {

	if selfUser, restricted := s.taskOnlyUser(r); restricted {
		tasks = filterTasksToOwn(tasks, selfUser)
	}

	audienceMode := ""
	if identity, ok := s.sessionIdentity(r); ok && strings.TrimSpace(identity.Username) != "" {
		company, viewerHQ, err := s.taskCompanyScope(r.Context(), identity)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
			return nil, "", false
		}
		if company != nil {
			kept := tasks[:0:0]
			for _, task := range tasks {
				if taskRecordCompanyVisible(task, company, viewerHQ) {
					kept = append(kept, task)
				}
			}
			tasks = kept
		}

		audience, err := s.taskAudienceFor(r.Context(), identity.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task audience"})
			return nil, "", false
		}
		if audience.active() {
			kept := tasks[:0:0]
			for _, task := range tasks {
				if audience.allowsLegacy(task) {
					kept = append(kept, task)
				}
			}
			tasks = kept
		}
		audienceMode = audience.Mode
	}
	return tasks, audienceMode, true
}

func (s *Service) legacyTaskListFilter(r *http.Request, tasks []map[string]any, status, pool string) []map[string]any {
	filtered := []map[string]any{}
	for _, task := range tasks {

		if hardDeletedTask(task) ||
			strings.TrimSpace(stringFromAny(task["deleted_at"])) != "" ||
			strings.TrimSpace(stringFromAny(task["deleted_by"])) != "" {
			continue
		}
		if isUnapprovedPlanItem(task) {
			continue
		}
		filtered = append(filtered, task)
	}
	tasks = filtered
	if status != "" {
		filtered := []map[string]any{}
		for _, task := range tasks {
			if strings.EqualFold(stringFromAny(task["status"]), status) {
				filtered = append(filtered, task)
			}
		}
		tasks = filtered
	}
	if pool != "" {
		filtered = []map[string]any{}
		for _, task := range tasks {
			if strings.EqualFold(stringFromAny(task["pool_status"]), "available") && len(anyStrings(task["assignees"])) == 0 {
				filtered = append(filtered, task)
			}
		}
		tasks = filtered

		if !s.workerAdminLike(r) {
			poolIdentity, _ := s.sessionIdentity(r)
			tasks = s.filterPoolTasksByDept(tasks, normalizeUsername(poolIdentity.Username))
		}
	}
	return tasks
}
