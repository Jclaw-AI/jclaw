package worker

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *Service) executeTaskAgentEffect(ctx context.Context, job taskEffectJob) error {
	actionID := strings.TrimPrefix(job.EventType, "TASK_AGENT_ACTION:")
	decoded, err := hex.DecodeString(actionID)
	if err != nil || len(decoded) != 32 || job.ID != "task-agent:"+actionID || stringFromAny(job.Payload["action_hash"]) != actionID {
		return errors.New("invalid task action event")
	}
	var task TaskRecord
	raw, _ := json.Marshal(job.Payload["task"])
	if json.Unmarshal(raw, &task) != nil || task.ID == "" || task.ID != job.TaskID {
		return errors.New("task action payload mismatch")
	}
	actor := normalizeUsername(stringFromAny(job.Payload["actor"]))
	action := stringFromAny(job.Payload["action"])
	if actor == "" || (action != "edit" && action != "comment" && action != "delete") {
		return errors.New("invalid task action identity")
	}
	if action == "delete" {
		if s.voiceReminders != nil {
			return s.voiceReminders.CancelPending(ctx, task.ID, "", "task_deleted")
		}
		return nil
	}
	if s.feed == nil || s.db == nil {
		return errors.New("task notification storage unavailable")
	}
	if action == "edit" && boolFromAny(job.Payload["due_changed"]) {

		current, found, err := s.tasks.Get(ctx, task.ID)
		if err != nil {
			return err
		}
		if found {
			if s.voiceReminders != nil {
				if err = s.voiceReminders.CancelPending(ctx, task.ID, voiceTriggerDueSoon, "due_at_changed"); err != nil {
					return err
				}
			}
			if err = s.scheduleTaskVoiceReminders(ctx, current, time.Now()); err != nil {
				return err
			}
		}
	}
	recipients := []string{}
	for _, username := range normalizeWorkerUsernames(append(taskDedupAssignees(task), task.Creator)) {
		if username != actor {
			recipients = append(recipients, username)
		}
	}
	kind := feedTaskUpdated
	body := "任务内容已更新"
	var comment map[string]any
	if action == "comment" {
		response := mapFromAny(job.Payload["response"])
		comment = mapFromAny(response["comment"])
		if stringFromAny(comment["id"]) != "task-comment-"+actionID || stringFromAny(comment["task_id"]) != task.ID || normalizeUsername(stringFromAny(comment["author_username"])) != actor {
			return errors.New("task comment payload mismatch")
		}
		kind = feedTaskComment
		body = stringFromAny(comment["body"])
	}
	notification := taskAgentFeedNotification(job.ID, task, actor, kind, body, recipients)
	if err = s.recordFeedDurable(ctx, notification); err != nil {
		return err
	}

	if action == "comment" {
		return s.mirrorAgentTaskCommentOnce(ctx, task, comment)
	}
	return nil
}

func taskAgentFeedNotification(key string, task TaskRecord, actor, kind, body string, recipients []string) FeedNotification {
	preview := truncateRunes(strings.TrimSpace(body), 60)
	n := FeedNotification{Recipients: recipients, Kind: kind, Title: feedTitleKey(kind), Body: body,
		RefType: "task", RefID: task.ID, Actor: actor, DedupeKey: key,
		Payload: map[string]any{"task_id": task.ID, "task_title": task.Title, "actor": actor, "preview": preview, "url": taskFeedURL(task.ID)}}
	if kind == feedTaskComment {
		n.Push = &PushPayload{Title: "任务新留言", Body: "@" + actor + "：" + preview, Kind: "task-comment",
			URL: taskFeedURL(task.ID), Tag: "task-comment-" + task.ID, Sound: "default",
			Data: map[string]any{"kind": "task-comment", "task_id": task.ID, "url": taskFeedURL(task.ID)}}
	}
	return n
}

func (s *Service) mirrorAgentTaskCommentOnce(ctx context.Context, task TaskRecord, comment map[string]any) error {
	id := stringFromAny(comment["id"])
	legacy := taskRecordAsLegacy(task)
	if strings.TrimSpace(stringFromAny(legacy["source_channel_id"])) == "" || strings.TrimSpace(stringFromAny(legacy["source_post_id"])) == "" {
		_, err := s.db.ExecContext(ctx, `UPDATE task_comments SET metadata=jsonb_set(metadata,'{mm_sync_status}','"skipped"'::jsonb) WHERE legacy_id=$1 AND metadata->>'mm_sync_status'='pending'`, id)
		return err
	}
	client, err := s.workerMattermostClient(ctx)
	if err != nil {
		return err
	}
	rootID := strings.TrimSpace(stringFromAny(legacy["source_post_id"]))
	var thread struct {
		Posts map[string]struct {
			Props map[string]any `json:"props"`
		} `json:"posts"`
	}
	if err = client.doJSON(ctx, http.MethodGet, "/posts/"+url.PathEscape(rootID)+"/thread?perPage=200", nil, &thread); err != nil {
		return err
	}
	for _, post := range thread.Posts {
		if stringFromAny(post.Props["jclaw_approval_effect_key"]) == id {
			_, err = s.db.ExecContext(ctx, `UPDATE task_comments SET metadata=jsonb_set(metadata,'{mm_sync_status}','"synced"'::jsonb) WHERE legacy_id=$1`, id)
			return err
		}
	}
	changed, err := s.db.ExecContext(ctx, `UPDATE task_comments SET metadata=jsonb_set(metadata,'{mm_sync_status}','"sending"'::jsonb) WHERE legacy_id=$1 AND metadata->>'mm_sync_status'='pending'`, id)
	if err != nil {
		return err
	}
	count, err := changed.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		var state string
		if err = s.db.QueryRowContext(ctx, `SELECT COALESCE(metadata->>'mm_sync_status','') FROM task_comments WHERE legacy_id=$1`, id).Scan(&state); err != nil {
			return err
		}
		if state == "synced" || state == "skipped" {
			return nil
		}
		if state == "sending" {
			if _, err = s.db.ExecContext(ctx, `UPDATE task_comments SET metadata=jsonb_set(metadata,'{mm_sync_status}','"needs_review"'::jsonb) WHERE legacy_id=$1 AND metadata->>'mm_sync_status'='sending'`, id); err != nil {
				return err
			}
		}
		return errors.New("comment chat synchronization needs review; automatic resend disabled")
	}
	payload := map[string]any{"channel_id": stringFromAny(legacy["source_channel_id"]), "root_id": rootID,
		"message": "💬 @" + stringFromAny(comment["author_username"]) + " 留言：\n" + stringFromAny(comment["body"]),
		"props":   map[string]any{"jclaw_approval_effect_key": id, "jclaw_source": "agent-task-comment"}}
	var post workerMattermostPost
	sendErr := client.doJSON(ctx, http.MethodPost, "/posts", payload, &post)
	status := "synced"
	if sendErr != nil || strings.TrimSpace(post.ID) == "" || post.ChannelID != stringFromAny(legacy["source_channel_id"]) {
		status = "needs_review"
		if sendErr == nil {
			sendErr = errors.New("chat post receipt missing or destination mismatch")
		}
	}

	_, err = s.db.ExecContext(ctx, `UPDATE task_comments SET metadata=jsonb_set(metadata,'{mm_sync_status}',to_jsonb($2::text)) WHERE legacy_id=$1`, id, status)
	if err != nil {
		return err
	}
	return sendErr
}
