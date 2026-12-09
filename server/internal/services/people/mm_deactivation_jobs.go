package people

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	mmsync "github.com/Jclaw-AI/jclaw/server/internal/services/mattermost"
)

type employeeLifecycleIntent int

const (
	lifecycleNone employeeLifecycleIntent = iota
	lifecycleOffboard
	lifecycleReactivate
)

const (
	mmDeactivationMaxAttempts    = 12
	mmDeactivationLease          = 2 * time.Minute
	mmDeactivationAttemptTimeout = 15 * time.Second
	mmDeactivationPollInterval   = 30 * time.Second
	mmDeactivationDrainBatch     = 20
)

type mmAccountDeactivator interface {
	Deactivate(ctx context.Context, userID string) error
}

type mmDeactivationStatus struct {
	State           string     `json:"state"`
	LocalDisabled   bool       `json:"local_disabled"`
	ChatDeactivated bool       `json:"chat_deactivated"`
	MMUserID        string     `json:"mm_user_id,omitempty"`
	Attempts        int        `json:"attempts"`
	MaxAttempts     int        `json:"max_attempts"`
	LastError       string     `json:"last_error,omitempty"`
	NextAttemptAt   *time.Time `json:"next_attempt_at,omitempty"`
	LastAttemptAt   *time.Time `json:"last_attempt_at,omitempty"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	UpdatedAt       *time.Time `json:"updated_at,omitempty"`
}

type mmDeactivationJob struct {
	UserID   string
	Username string
	MMUserID string
	Attempts int
}

func enqueueMMDeactivationTx(ctx context.Context, tx *sql.Tx, userID, username, mmUserID string) error {
	mmUserID = strings.TrimSpace(mmUserID)
	if userID == "" || mmUserID == "" {
		return nil
	}

	_, err := tx.ExecContext(ctx, `
INSERT INTO employee_mm_deactivation_jobs (user_id, username, mm_user_id, state, attempts, next_attempt_at, lease_until, last_error, completed_at, created_at, updated_at)
VALUES ($1::uuid, $2, $3, 'pending', 0, now(), NULL, '', NULL, now(), now())
ON CONFLICT (user_id) DO UPDATE SET
  username = EXCLUDED.username,
  mm_user_id = EXCLUDED.mm_user_id,
  state = 'pending',
  attempts = 0,
  next_attempt_at = now(),
  lease_until = NULL,
  completed_at = NULL,
  updated_at = now()
WHERE NOT (employee_mm_deactivation_jobs.state = 'processing' AND employee_mm_deactivation_jobs.lease_until > now())`,
		userID, username, mmUserID)
	return err
}

func cancelMMDeactivationTx(ctx context.Context, tx *sql.Tx, userID string) error {
	if userID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
UPDATE employee_mm_deactivation_jobs
SET state = 'cancelled', lease_until = NULL, updated_at = now()
WHERE user_id = $1::uuid AND state IN ('pending', 'processing', 'failed')`, userID)
	return err
}

func (s *Service) mmDeactivator() mmAccountDeactivator {
	if s.mmDeactivatorOverride != nil {
		return s.mmDeactivatorOverride
	}
	client := s.mattermostAdminClient()
	if client == nil {
		return nil
	}
	return client
}

func (s *Service) mmDeactivationAttemptTimeout() time.Duration {
	if s.mmDeactivationTimeout > 0 {
		return s.mmDeactivationTimeout
	}
	return mmDeactivationAttemptTimeout
}

func mmDeactivationRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 6 {
		attempt = 6
	}
	return time.Duration(1<<(attempt-1)) * 15 * time.Second
}

func (s *Service) claimMMDeactivationJob(ctx context.Context, username string) (mmDeactivationJob, bool, error) {
	var job mmDeactivationJob
	err := s.db.QueryRowContext(ctx, `
WITH candidate AS (
  SELECT user_id FROM employee_mm_deactivation_jobs
  WHERE ($1 = '' OR username = $1)
    AND ((state = 'pending' AND next_attempt_at <= now()) OR (state = 'processing' AND lease_until < now()))
  ORDER BY next_attempt_at, created_at
  LIMIT 1
  FOR UPDATE SKIP LOCKED
)
UPDATE employee_mm_deactivation_jobs j
SET state = 'processing', attempts = j.attempts + 1, lease_until = now() + make_interval(secs => $2),
    last_attempt_at = now(), updated_at = now()
FROM candidate c
WHERE j.user_id = c.user_id
RETURNING j.user_id::text, j.username, j.mm_user_id, j.attempts`, username, mmDeactivationLease.Seconds()).
		Scan(&job.UserID, &job.Username, &job.MMUserID, &job.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return mmDeactivationJob{}, false, nil
	}
	if err != nil {
		return mmDeactivationJob{}, false, err
	}
	return job, true, nil
}

func (s *Service) runMMDeactivationJob(ctx context.Context, client mmAccountDeactivator, job mmDeactivationJob) (string, error) {

	persistCtx := context.WithoutCancel(ctx)
	var status string
	if err := s.db.QueryRowContext(ctx, `SELECT status FROM users WHERE id = $1::uuid`, job.UserID).Scan(&status); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s.markMMDeactivationFailure(persistCtx, job, fmt.Errorf("读取本地账号状态失败: %w", err))
	}
	if status != "disabled" {

		return s.finishMMDeactivation(persistCtx, job, "cancelled")
	}
	attemptCtx, cancel := context.WithTimeout(ctx, s.mmDeactivationAttemptTimeout())
	err := client.Deactivate(attemptCtx, job.MMUserID)
	cancel()
	if err != nil && !errors.Is(err, mmsync.ErrUserNotFound) {
		return s.markMMDeactivationFailure(persistCtx, job, err)
	}

	return s.finishMMDeactivation(persistCtx, job, "done")
}

func (s *Service) finishMMDeactivation(ctx context.Context, job mmDeactivationJob, state string) (string, error) {
	result, err := s.db.ExecContext(ctx, `
UPDATE employee_mm_deactivation_jobs
SET state = $3, lease_until = NULL, last_error = '', completed_at = CASE WHEN $3 = 'done' THEN now() ELSE completed_at END, updated_at = now()
WHERE user_id = $1::uuid AND state = 'processing' AND attempts = $2`, job.UserID, job.Attempts, state)
	if err != nil {
		return "processing", err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return "processing", errors.New("MM 停用任务租约已失效(可能已复职取消或被其它进程接手)")
	}
	return state, nil
}

func (s *Service) markMMDeactivationFailure(ctx context.Context, job mmDeactivationJob, cause error) (string, error) {
	nextState := "pending"
	if job.Attempts >= mmDeactivationMaxAttempts {
		nextState = "failed"
	}
	next := time.Now().UTC().Add(mmDeactivationRetryDelay(job.Attempts))
	result, err := s.db.ExecContext(ctx, `
UPDATE employee_mm_deactivation_jobs
SET state = $3, next_attempt_at = $4, lease_until = NULL, last_error = $5, updated_at = now()
WHERE user_id = $1::uuid AND state = 'processing' AND attempts = $2`,
		job.UserID, job.Attempts, nextState, next, truncatePeopleText(cause.Error(), 1000))
	if err != nil {
		return "processing", fmt.Errorf("MM 停用失败: %v; 记录重试失败: %w", cause, err)
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return "processing", fmt.Errorf("MM 停用失败: %v; 租约已失效", cause)
	}
	if nextState == "failed" {
		log.Printf("[people] MM deactivation dead-letter user=%s mm_user_id=%s attempts=%d error=%s", job.Username, job.MMUserID, job.Attempts, truncatePeopleText(cause.Error(), 1000))
	}
	return nextState, cause
}

func (s *Service) processMMDeactivationFor(ctx context.Context, username string) error {
	client := s.mmDeactivator()
	if s.db == nil || client == nil {
		return nil
	}
	job, found, err := s.claimMMDeactivationJob(ctx, username)
	if err != nil || !found {
		return err
	}
	_, err = s.runMMDeactivationJob(ctx, client, job)
	return err
}

func (s *Service) DrainMMDeactivationJobs(ctx context.Context, limit int) (int, error) {
	client := s.mmDeactivator()
	if s.db == nil || client == nil {
		return 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = mmDeactivationDrainBatch
	}
	processed := 0
	for i := 0; i < limit; i++ {
		job, found, err := s.claimMMDeactivationJob(ctx, "")
		if err != nil {
			return processed, err
		}
		if !found {
			return processed, nil
		}
		processed++
		if _, err := s.runMMDeactivationJob(ctx, client, job); err != nil {
			log.Printf("[people] MM deactivation retry user=%s attempt=%d: %v", job.Username, job.Attempts, err)
		}
	}
	return processed, nil
}

func (s *Service) RunBackground(ctx context.Context) {
	if s.db == nil || s.mmDeactivator() == nil {
		return
	}
	interval := s.mmDeactivationPoll
	if interval <= 0 {
		interval = mmDeactivationPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := s.DrainMMDeactivationJobs(ctx, mmDeactivationDrainBatch); err != nil && ctx.Err() == nil {
			log.Printf("[people] MM deactivation drain: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) mmDeactivationStatusFor(ctx context.Context, username string) (*mmDeactivationStatus, error) {
	if s.db == nil {
		return nil, nil
	}
	var out mmDeactivationStatus
	var userStatus string
	var next, lastAttempt, completed, updated sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT j.state, j.mm_user_id, j.attempts, j.last_error, j.next_attempt_at, j.last_attempt_at, j.completed_at, j.updated_at, u.status
FROM employee_mm_deactivation_jobs j
JOIN users u ON u.id = j.user_id
WHERE u.username = $1`, normalizeUsername(username)).
		Scan(&out.State, &out.MMUserID, &out.Attempts, &out.LastError, &next, &lastAttempt, &completed, &updated, &userStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out.LocalDisabled = userStatus == "disabled"
	out.ChatDeactivated = out.State == "done"
	out.MaxAttempts = mmDeactivationMaxAttempts
	if next.Valid && (out.State == "pending" || out.State == "processing") {
		out.NextAttemptAt = &next.Time
	}
	if lastAttempt.Valid {
		out.LastAttemptAt = &lastAttempt.Time
	}
	if completed.Valid {
		out.CompletedAt = &completed.Time
	}
	if updated.Valid {
		out.UpdatedAt = &updated.Time
	}
	return &out, nil
}

func (s *Service) offboardMattermost(ctx context.Context, record EmployeeRecord) (bool, string, *mmDeactivationStatus) {
	if s.db == nil {
		deactivated, warning := s.deactivateMattermostUser(ctx, record)
		return deactivated, warning, nil
	}
	username := record.stringValue("username")
	attemptErr := s.processMMDeactivationFor(ctx, username)
	status, err := s.mmDeactivationStatusFor(context.WithoutCancel(ctx), username)
	if err != nil {
		return false, "MM 停用状态读取失败:" + err.Error() + "(jclaw 已记 disabled,后台会继续重试)", nil
	}
	if status == nil {
		if strings.TrimSpace(record.stringValue("mm_user_id")) == "" {
			return false, "", &mmDeactivationStatus{State: "not_applicable", LocalDisabled: true, MaxAttempts: mmDeactivationMaxAttempts}
		}
		return false, "MM 停用任务未入队(jclaw 已记 disabled,请再次执行离职)", nil
	}
	switch status.State {
	case "done":
		return true, "", status
	case "failed":
		return false, fmt.Sprintf("MM 停用失败,已重试 %d 次仍未成功:%s(jclaw 已记 disabled;再次执行离职可重新排队,或在 MM 管理后台手动停用)", status.Attempts, status.LastError), status
	case "pending", "processing":
		if s.mmDeactivator() == nil {

			return false, "", status
		}
		reason := status.LastError
		if reason == "" && attemptErr != nil {
			reason = attemptErr.Error()
		}
		if reason == "" {
			reason = "等待后台处理"
		}
		return false, fmt.Sprintf("MM 停用未完成:%s(jclaw 已记 disabled;已记入待同步队列,后台自动重试,当前第 %d/%d 次)", reason, status.Attempts, mmDeactivationMaxAttempts), status
	default:
		return false, "", status
	}
}
