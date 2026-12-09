package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	feedPlanWorkbenchGoalOpen        = "plan_workbench_goal_open"
	feedPlanWorkbenchTaskAssigned    = "plan_workbench_task_assigned"
	workbenchDirectoryNotifyInterval = 5 * time.Minute
)

func (s *Service) dispatchWorkbenchDirectoryNotifications(ctx context.Context, now time.Time) {
	if s.db == nil || s.feed == nil || strings.TrimSpace(s.config.WorkbenchGoalsURL) == "" || strings.TrimSpace(s.config.WorkbenchTokenFile) == "" {
		return
	}
	if !s.workbenchDirectoryNotifiedAt.IsZero() && now.Sub(s.workbenchDirectoryNotifiedAt) < workbenchDirectoryNotifyInterval {
		return
	}
	s.workbenchDirectoryNotifiedAt = now
	if err := s.notifyWorkbenchDirectoryChanges(ctx); err != nil {
		log.Printf("worker workbench directory notify failed: %v", err)
	}
}

func (s *Service) notifyWorkbenchDirectoryChanges(ctx context.Context) error {
	eligible := map[string]bool{}
	allowed := func(username string) bool {
		if v, ok := eligible[username]; ok {
			return v
		}
		ok, err := s.workbenchGoalEligible(ctx, username)
		eligible[username] = err == nil && ok
		return eligible[username]
	}
	if goals, err := s.fetchWorkbenchGoals(ctx); err == nil && goals.ParticipantsSupported {
		if err := s.notifyWorkbenchGoalChanges(ctx, goals, allowed); err != nil {
			return err
		}
	}
	if tasks, err := s.fetchWorkbenchTasks(ctx); err == nil {
		if err := s.notifyWorkbenchTaskChanges(ctx, tasks, allowed); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) notifyWorkbenchGoalChanges(ctx context.Context, feed workbenchGoalFeed, allowed func(string) bool) error {
	current := map[string][]string{}
	for key, people := range feed.participants {
		names := []string{}
		for name := range people {
			names = append(names, name)
		}
		sort.Strings(names)
		current[key] = names
	}
	var previous map[string][]string
	found, err := s.loadWorkbenchDirectorySnapshot(ctx, "goals", &previous)
	if err != nil {
		return err
	}
	if found {
		byKey := map[string]WorkbenchGoal{}
		for _, g := range feed.Goals {
			byKey[workbenchGoalKey(g.ProjectID, g.CycleID)] = g
		}
		for key, names := range current {
			before := map[string]bool{}
			for _, n := range previous[key] {
				before[n] = true
			}
			goal, ok := byKey[key]
			if !ok {
				continue
			}
			for _, name := range names {
				if before[name] || !allowed(name) {
					continue
				}
				s.recordWorkbenchGoalOpen(ctx, goal, name)
			}
		}
	}
	return s.saveWorkbenchDirectorySnapshot(ctx, "goals", current)
}

func (s *Service) notifyWorkbenchTaskChanges(ctx context.Context, feed workbenchTaskFeed, allowed func(string) bool) error {
	current := map[string]string{}
	byID := map[string]WorkbenchTask{}
	for _, task := range feed.Tasks {
		current[task.ID] = task.Assignee.JClawUsername
		byID[task.ID] = task
	}
	var previous map[string]string
	found, err := s.loadWorkbenchDirectorySnapshot(ctx, "tasks", &previous)
	if err != nil {
		return err
	}
	if found {
		for id, assignee := range current {
			if assignee == "" || previous[id] == assignee || !allowed(assignee) {
				continue
			}
			s.recordWorkbenchTaskAssigned(ctx, byID[id], assignee)
		}
	}
	return s.saveWorkbenchDirectorySnapshot(ctx, "tasks", current)
}

func (s *Service) loadWorkbenchDirectorySnapshot(ctx context.Context, name string, out any) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT payload::text FROM workbench_directory_snapshots WHERE name = $1`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Service) saveWorkbenchDirectorySnapshot(ctx context.Context, name string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO workbench_directory_snapshots (name, payload, updated_at) VALUES ($1, $2::jsonb, now())
ON CONFLICT (name) DO UPDATE SET payload = EXCLUDED.payload, updated_at = now()`, name, string(raw))
	return err
}

func (s *Service) recordWorkbenchGoalOpen(ctx context.Context, goal WorkbenchGoal, username string) {
	ref := goal.ProjectID + ":" + goal.CycleID
	link := "/workbench-next/?open_work_goal=" + url.QueryEscape(ref)
	payload := map[string]any{"project_id": goal.ProjectID, "cycle_id": goal.CycleID, "project_name": goal.ProjectName,
		"goal_title": goal.Title, "due_at": goal.DueAt, "url": link, "ref_type": "workbench_goal", "ref_id": ref}
	s.recordWorkbenchDirectoryFeed(ctx, feedPlanWorkbenchGoalOpen, username, "workbench_goal", ref, payload,
		"wb-goal:"+goal.ProjectID+":"+goal.CycleID+":"+username, "新的项目目标："+firstString(goal.Title, goal.ProjectName), link)
}

func (s *Service) recordWorkbenchTaskAssigned(ctx context.Context, task WorkbenchTask, username string) {
	link := "/workbench-next/?open_work_task=" + url.QueryEscape(task.ID)
	payload := map[string]any{"task_id": task.ID, "task_title": task.Title, "project_id": task.ProjectID, "cycle_id": task.CycleID,
		"url": link, "ref_type": "workbench_task", "ref_id": task.ID}
	s.recordWorkbenchDirectoryFeed(ctx, feedPlanWorkbenchTaskAssigned, username, "workbench_task", task.ID, payload,
		"wb-task:"+task.ID+":"+username, "工作台给你派了任务："+task.Title, link)
}

func (s *Service) recordWorkbenchDirectoryFeed(ctx context.Context, kind, username, refType, refID string, payload map[string]any, dedupe, pushTitle, link string) {
	pushData := map[string]any{"kind": kind}
	for k, v := range payload {
		pushData[k] = v
	}
	s.recordFeed(ctx, FeedNotification{
		Recipients: []string{username},
		Kind:       kind,
		Title:      feedTitleKey(kind),
		RefType:    refType,
		RefID:      refID,
		Payload:    payload,
		DedupeKey:  dedupe,
		Push: &PushPayload{Title: "JClaw · " + pushTitle, Kind: kind, URL: link, Tag: dedupe,
			Sound: "default", Data: pushData},
	})
}
