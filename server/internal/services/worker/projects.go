package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
)

func (s *Service) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	tasks, err := s.legacyTaskSnapshot()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	if identity, ok := s.sessionIdentity(r); ok && strings.TrimSpace(identity.Username) != "" {
		audience, err := s.taskAudienceFor(r.Context(), identity.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify task audience"})
			return
		}
		if audience.active() {
			kept := make([]map[string]any, 0, len(tasks))
			for _, task := range tasks {
				if audience.allowsLegacy(task) {
					kept = append(kept, task)
				}
			}
			tasks = kept
		}
	}
	projects := activeProjects(tasks)
	_, taskOnlySelf := s.taskOnlyUser(r)

	if taskOnlySelf || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("scope")), "viewer") {
		identity, _ := s.sessionIdentity(r)
		actor := normalizeUsername(identity.Username)
		if actor == "" {
			projects = []map[string]any{}
		} else if taskOnlySelf || !s.workerAdminLike(r) {
			projects = scopedProjects(projects, tasks, actor)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total": len(projects), "projects": projects})
}

func (s *Service) legacyTaskSnapshot() ([]map[string]any, error) {
	data, _, err := s.legacyTaskSnapshotWithSeq()
	return data, err
}

func (s *Service) legacyTaskSnapshotWithSeq() ([]map[string]any, uint64, error) {
	gen, cacheable := taskStoreGeneration(s.tasks)
	if !cacheable || s.db == nil {
		data, err := s.legacyTaskSnapshotUncached()
		return data, 0, err
	}
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	return s.legacyTaskSnapshotVersioned(gen)
}

func (s *Service) legacyTaskSnapshotUncached() ([]map[string]any, error) {
	sqlTasks, sqlErr := s.taskRecordsAsLegacySnapshot()
	if s.db != nil {
		return sqlTasks, sqlErr
	}
	file := strings.TrimSpace(s.config.LegacyTasksFile)
	if file == "" {
		file = strings.TrimSpace(s.config.TasksFile)
	}
	rows, err := readWorkerJSONL(file)
	if err == nil && len(rows) > 0 {
		return mergeLegacyAndSQLTasks(reduceLegacyTaskRows(rows), sqlTasks), nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return sqlTasks, sqlErr
}

func (s *Service) taskRecordsAsLegacySnapshot() ([]map[string]any, error) {

	result, err := s.queryTasksReported(context.Background(), "legacy-task-snapshot", TaskQuery{})
	if err != nil {
		return nil, err
	}
	records := result.Records
	out := make([]map[string]any, 0, len(records))
	for _, task := range records {
		out = append(out, taskRecordAsLegacy(task))
	}
	return out, nil
}

func readWorkerJSONL(file string) ([]map[string]any, error) {
	fh, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	scanner := bufio.NewScanner(fh)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	rows := []map[string]any{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		row := map[string]any{}
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		if err := decoder.Decode(&row); err == nil {
			rows = append(rows, row)
		}
	}
	return rows, scanner.Err()
}

func reduceLegacyTaskRows(rows []map[string]any) []map[string]any {
	byID := map[string]map[string]any{}
	for _, row := range rows {
		updateFor := strings.TrimSpace(stringFromAny(row["_update_for"]))
		if updateFor != "" {
			base := byID[updateFor]
			if base == nil {

				base = map[string]any{"id": updateFor, "_partial": true}
				byID[updateFor] = base
			}
			for key, value := range row {
				switch key {
				case "_update_for", "id", "created_at":
					continue
				case "at":
					base["last_update_at"] = value
				default:
					base[key] = value
				}
			}
			continue
		}
		id := strings.TrimSpace(stringFromAny(row["id"]))
		if id == "" {
			continue
		}
		byID[id] = cloneMap(row)
	}
	out := make([]map[string]any, 0, len(byID))
	for _, task := range byID {
		if boolFromAny(task["hard_deleted"]) {
			continue
		}
		out = append(out, task)
	}
	sort.Slice(out, func(i, j int) bool {
		return taskSortTime(out[i]) > taskSortTime(out[j])
	})
	return out
}

func mergeLegacyAndSQLTasks(legacy []map[string]any, sqlTasks []map[string]any) []map[string]any {

	partials := map[string]map[string]any{}
	seen := map[string]struct{}{}
	out := []map[string]any{}
	for _, task := range legacy {
		id := strings.TrimSpace(stringFromAny(task["id"]))
		if id == "" {
			continue
		}
		if boolFromAny(task["_partial"]) {
			partials[id] = task
			continue
		}
		out = append(out, task)
		seen[id] = struct{}{}
	}
	for _, task := range sqlTasks {
		id := strings.TrimSpace(stringFromAny(task["id"]))
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}

		if p, ok := partials[id]; ok {
			for k, v := range p {
				if k == "_partial" || k == "id" {
					continue
				}
				task[k] = v
			}
			delete(partials, id)
		}
		out = append(out, task)
		seen[id] = struct{}{}
	}

	sort.Slice(out, func(i, j int) bool {
		return taskSortTime(out[i]) > taskSortTime(out[j])
	})
	return out
}

func activeProjects(tasks []map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, task := range tasks {
		if strings.TrimSpace(stringFromAny(task["status"])) == "open" && (boolFromAny(task["is_project"]) || boolFromAny(task["is_parent"])) {
			out = append(out, task)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return taskSortTime(out[i]) > taskSortTime(out[j])
	})
	return out
}

func scopedProjects(projects []map[string]any, tasks []map[string]any, username string) []map[string]any {
	projectIDs := map[string]struct{}{}
	for _, project := range projects {
		if id := stringFromAny(project["id"]); id != "" {
			projectIDs[id] = struct{}{}
		}
	}
	taskMap := map[string]map[string]any{}
	for _, task := range tasks {
		if id := stringFromAny(task["id"]); id != "" {
			taskMap[id] = task
		}
	}
	out := []map[string]any{}
	for _, project := range projects {
		if taskHasUser(project, username) || normalizeUsername(stringFromAny(project["created_by"])) == username {
			out = append(out, project)
			continue
		}
		projectID := stringFromAny(project["id"])
		for _, task := range tasks {
			if stringFromAny(task["id"]) == projectID {
				continue
			}
			if projectIDForTask(task, projectIDs, taskMap) == projectID && taskHasUser(task, username) {
				out = append(out, project)
				break
			}
		}
	}
	return out
}

func projectIDForTask(task map[string]any, projectIDs map[string]struct{}, taskMap map[string]map[string]any) string {
	for _, key := range []string{"id", "parent_id", "root_id"} {
		id := stringFromAny(task[key])
		if _, ok := projectIDs[id]; ok {
			return id
		}
	}
	seen := map[string]struct{}{}
	current := task
	for {
		parentID := stringFromAny(current["parent_id"])
		if parentID == "" {
			break
		}
		if _, ok := seen[parentID]; ok {
			break
		}
		seen[parentID] = struct{}{}
		parent := taskMap[parentID]
		if parent == nil {
			break
		}
		if id := stringFromAny(parent["id"]); id != "" {
			if _, ok := projectIDs[id]; ok {
				return id
			}
		}
		current = parent
	}
	return ""
}

func taskHasUser(task map[string]any, username string) bool {
	for _, assignee := range anyStrings(task["assignees"]) {
		if normalizeUsername(assignee) == username {
			return true
		}
	}
	return false
}

func anyStrings(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := stringFromAny(item); text != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func boolFromAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(typed, "true") || typed == "1"
	default:
		return false
	}
}

func taskSortTime(task map[string]any) string {
	return firstString(stringFromAny(task["last_update_at"]), stringFromAny(task["created_at"]))
}

func cloneMap(input map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range input {
		out[key] = value
	}
	return out
}
