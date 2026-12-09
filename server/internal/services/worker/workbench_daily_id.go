package worker

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

func (s *Service) handleWorkbenchDailyID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := taskWorkflowIdentity(w, r, s.config.SessionSecret)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.URL.Query().Get("item_id"))
	if !workbenchDailyIDPattern.MatchString(itemID) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "item_id 必填且格式正确"})
		return
	}
	rec, found, err := s.tasks.Get(r.Context(), itemID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法读取计划项"})
		return
	}
	if !found || !isPlanItem(rec) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "计划项不存在"})
		return
	}
	owner := normalizeUsername(planItemOwner(rec))
	if !s.canManagePlanOf(r, identity.Username, owner) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "无权查看该计划"})
		return
	}
	out := map[string]any{"item_id": itemID, "available": false}
	taskID := stringFromAny(mapFromAny(rec.Metadata["workbench_task"])["id"])
	if taskID == "" {
		out["reason"] = "not_linked"
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["workspace_task_id"] = taskID
	dailyID, workDate, err := s.workbenchDailyIDFor(r.Context(), rec, owner)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂无法核对工作台同步记录"})
		return
	}
	if workDate != "" {
		out["work_date"] = workDate
	}
	if dailyID == "" {
		out["reason"] = "not_synced"
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["available"], out["daily_item_id"] = true, dailyID
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) workbenchDailyIDFor(ctx context.Context, rec TaskRecord, owner string) (string, string, error) {
	if s.db == nil {
		return "", "", nil
	}
	location := workbenchDailyTokyo
	if directory, err := orgscope.Directory(ctx, s.db); err != nil {
		return "", "", err
	} else if employee, ok := directory[owner]; ok {
		location = workbenchEmployeeLocation(employee)
	}
	workDate, ok := workbenchWorkDate(rec.Metadata, location)
	if !ok {
		return "", "", nil
	}
	employeeID, err := s.workbenchEmployeeID(ctx, owner)
	if err != nil || employeeID == "" {
		return "", workDate, err
	}
	return workbenchExportIDLookup(ctx, s.db, rec.ID, employeeID, workDate)
}

func workbenchExportIDLookup(ctx context.Context, db *sql.DB, taskID, employeeID, workDate string) (string, string, error) {
	if _, err := time.Parse("2006-01-02", workDate); err != nil {
		return "", workDate, nil
	}
	var id string
	err := db.QueryRowContext(ctx, `
SELECT export_id FROM workbench_daily_export_revisions
WHERE task_id = $1 AND employee_id = $2 AND work_date = $3::date
ORDER BY updated_at DESC, export_id DESC LIMIT 1`, taskID, employeeID, workDate).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", workDate, nil
	}
	return id, workDate, err
}
