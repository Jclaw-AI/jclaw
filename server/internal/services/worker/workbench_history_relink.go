package worker

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const workbenchHistoryLockedMessage = "该计划已同步给工作台且不在本周进行中，按规定保持原关联状态，不能事后补选或更改工作台任务 / 目标"

var workbenchLinkNow = time.Now

func workbenchTokyoWeek(now time.Time) (string, string) {
	day := now.In(workbenchDailyTokyo)
	offset := (int(day.Weekday()) + 6) % 7
	monday := time.Date(day.Year(), day.Month(), day.Day()-offset, 0, 0, 0, 0, workbenchDailyTokyo)
	return monday.Format("2006-01-02"), monday.AddDate(0, 0, 6).Format("2006-01-02")
}

func (s *Service) workbenchHistoryLocked(ctx context.Context, rec TaskRecord) (bool, error) {
	if s.db == nil || strings.TrimSpace(rec.ID) == "" {
		return false, nil
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM workbench_daily_export_revisions WHERE task_id = $1 LIMIT 1`, rec.ID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return workbenchHistoryLockedRule(rec, true, workbenchLinkNow()), nil
}

func workbenchHistoryLockedRule(rec TaskRecord, exported bool, now time.Time) bool {
	if !exported {
		return false
	}
	monday, sunday := workbenchTokyoWeek(now)
	planDate := strings.TrimSpace(stringFromAny(rec.Metadata["plan_date"]))
	if planDate == "" || planDate < monday || planDate > sunday {
		return true
	}
	switch workbenchDailyStatus(rec.Status, rec.Metadata) {
	case "planned", "in_progress":
		return false
	}
	return true
}

func (s *Service) applyWorkbenchLinkLocks(ctx context.Context, items []TaskRecord, views []map[string]any) {
	if s.db == nil || len(items) == 0 || len(items) != len(views) {
		return
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if id := strings.TrimSpace(it.ID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT task_id FROM workbench_daily_export_revisions WHERE task_id = ANY($1)`, ids)
	if err != nil {
		return
	}
	defer rows.Close()
	exported := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			exported[id] = true
		}
	}
	if rows.Err() != nil {
		return
	}
	now := workbenchLinkNow()
	for i, it := range items {
		if workbenchHistoryLockedRule(it, exported[it.ID], now) {
			views[i]["workbench_link_locked"] = true
			views[i]["workbench_link_locked_reason"] = workbenchHistoryLockedMessage
		}
	}
}

func workbenchLinkChange(body map[string]any, meta map[string]any) bool {
	for _, key := range []string{"workbench_task", "workbench_goal"} {
		requested, present := body[key]
		if !present {
			continue
		}
		if key == "workbench_task" {
			if stringFromAny(mapFromAny(requested)["id"]) != stringFromAny(mapFromAny(meta[key])["id"]) || (requested == nil) != (meta[key] == nil) {
				return true
			}
			continue
		}

		req, cur := mapFromAny(requested), mapFromAny(meta[key])
		if (requested == nil) != (meta[key] == nil) || stringFromAny(req["project_id"]) != stringFromAny(cur["project_id"]) || stringFromAny(req["cycle_id"]) != stringFromAny(cur["cycle_id"]) {
			return true
		}
	}
	return false
}
