package worker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
)

const (
	workbenchDailyServiceID   = "workbench"
	workbenchDailyScope       = "plan.daily_work.read"
	workbenchDailyPageItems   = 200
	workbenchDailyMaxPages    = 10
	workbenchDailyMaxPeople   = 1000
	workbenchDailyMaxPage     = 1024 * 1024
	workbenchDailyMaxDays     = 31
	workbenchDailySnapshotTTL = 10 * time.Minute
)

var (
	workbenchDailyIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	workbenchDailyRepoPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	workbenchDailyShaPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	workbenchDailyTokyo        = mustLoadWorkbenchLocation("Asia/Tokyo")
	errWorkbenchDailyTooLarge  = errors.New("导出范围过大:请缩小日期范围")
	errWorkbenchDailyNoStorage = errors.New("日任务导出需要数据库")
)

func mustLoadWorkbenchLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone("JST", 9*3600)
	}
	return location
}

type workbenchDailyPerson struct {
	EmployeeID  string `json:"employee_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Active      bool   `json:"active"`
}

type workbenchDailySnapshot struct {
	ID        string
	AsOf      string
	From, To  string
	People    []workbenchDailyPerson
	Items     []map[string]any
	CreatedAt time.Time
}

type workbenchDailySnapshots struct {
	mu    sync.Mutex
	items map[string]*workbenchDailySnapshot
}

func (c *workbenchDailySnapshots) put(snapshot *workbenchDailySnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[string]*workbenchDailySnapshot{}
	}
	for id, existing := range c.items {
		if time.Since(existing.CreatedAt) > workbenchDailySnapshotTTL {
			delete(c.items, id)
		}
	}
	c.items[snapshot.ID] = snapshot
}

func (c *workbenchDailySnapshots) get(id string) *workbenchDailySnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot := c.items[id]
	if snapshot == nil || time.Since(snapshot.CreatedAt) > workbenchDailySnapshotTTL {
		return nil
	}
	return snapshot
}

func (s *Service) workbenchServiceTokenStatus(ctx context.Context, r *http.Request) int {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(header, "Bearer ") {
		return http.StatusUnauthorized
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, " \r\n\t") {
		return http.StatusUnauthorized
	}
	if s.db == nil {
		return http.StatusServiceUnavailable
	}
	sum := sha256.Sum256([]byte(token))
	var serviceID string
	var scopes []string
	var revoked, expired bool
	err := s.db.QueryRowContext(ctx, `
SELECT service_id, COALESCE(array_to_json(scopes)::text, '[]'), revoked_at IS NOT NULL, (expires_at IS NOT NULL AND expires_at <= now())
FROM service_tokens WHERE token_hash = $1`, hex.EncodeToString(sum[:])).Scan(&serviceID, jsonStringSlice{&scopes}, &revoked, &expired)
	if errors.Is(err, sql.ErrNoRows) {
		return http.StatusUnauthorized
	}
	if err != nil {
		return http.StatusServiceUnavailable
	}
	if revoked || expired {
		return http.StatusUnauthorized
	}
	if serviceID != workbenchDailyServiceID {
		return http.StatusForbidden
	}
	for _, scope := range scopes {
		if scope == workbenchDailyScope {
			return 0
		}
	}
	return http.StatusForbidden
}

type jsonStringSlice struct{ out *[]string }

func (j jsonStringSlice) Scan(value any) error {
	var raw []byte
	switch v := value.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	case nil:
		*j.out = nil
		return nil
	default:
		return fmt.Errorf("unexpected scopes type %T", value)
	}
	return json.Unmarshal(raw, j.out)
}

func (s *Service) handleWorkbenchDailyWork(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	switch s.workbenchServiceTokenStatus(r.Context(), r) {
	case 0:
	case http.StatusForbidden:
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "凭据无权读取日任务导出"})
		return
	case http.StatusServiceUnavailable:
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "暂时无法校验凭据"})
		return
	default:
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "缺少或错误的服务凭据"})
		return
	}
	query := r.URL.Query()
	from, to := strings.TrimSpace(query.Get("from")), strings.TrimSpace(query.Get("to"))
	fromDate, errFrom := time.Parse("2006-01-02", from)
	toDate, errTo := time.Parse("2006-01-02", to)
	if errFrom != nil || errTo != nil || toDate.Before(fromDate) || int(toDate.Sub(fromDate).Hours()/24)+1 > workbenchDailyMaxDays {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "from / to 必须是 YYYY-MM-DD 的东京日期,含起止日,1–31 天"})
		return
	}

	var snapshot *workbenchDailySnapshot
	page := 0
	if cursor := strings.TrimSpace(query.Get("cursor")); cursor != "" {
		id, pageText, found := strings.Cut(cursor, ":")
		n, err := strconv.Atoi(pageText)
		if !found || err != nil || n < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "游标格式不对"})
			return
		}
		snapshot = s.workbenchSnapshots.get(id)
		if snapshot == nil {
			writeJSON(w, http.StatusGone, map[string]any{"error": "快照已过期或不存在,请从第一页重新拉取"})
			return
		}
		if snapshot.From != from || snapshot.To != to || n*workbenchDailyPageItems >= len(snapshot.Items) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "游标与日期范围不匹配"})
			return
		}
		page = n
	} else {
		built, err := s.buildWorkbenchDailySnapshot(r.Context(), from, to)
		if errors.Is(err, errWorkbenchDailyTooLarge) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if err != nil {
			log.Printf("[workbench-daily-work] export failed from=%s to=%s: %v", from, to, err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "日任务导出暂时失败,请稍后重试"})
			return
		}
		snapshot = built
		s.workbenchSnapshots.put(snapshot)
	}

	start := page * workbenchDailyPageItems
	end := start + workbenchDailyPageItems
	if end > len(snapshot.Items) {
		end = len(snapshot.Items)
	}
	var next any
	if end < len(snapshot.Items) {
		next = snapshot.ID + ":" + strconv.Itoa(page+1)
	}
	body := map[string]any{
		"schema_version": 1,
		"source":         map[string]any{"instance": "jclaw-next", "company_id": orgboundary.HQCompanyID, "department": s.config.WorkbenchDepartment},
		"snapshot_id":    snapshot.ID,
		"as_of":          snapshot.AsOf,
		"from":           snapshot.From,
		"to":             snapshot.To,
		"next_cursor":    next,
		"people":         snapshot.People,
		"items":          snapshot.Items[start:end],
	}
	raw, err := json.Marshal(body)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "导出编码失败"})
		return
	}
	if len(raw) > workbenchDailyMaxPage {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "单页超过 1 MiB:请缩小日期范围"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

type workbenchDailyRow struct {
	taskID      string
	title       string
	status      string
	metadata    map[string]any
	updatedAt   time.Time
	completedAt string
	username    string
}

func (s *Service) buildWorkbenchDailySnapshot(ctx context.Context, from, to string) (*workbenchDailySnapshot, error) {
	if s.db == nil {
		return nil, errWorkbenchDailyNoStorage
	}
	directory, err := orgscope.Directory(ctx, s.db)
	if err != nil {
		return nil, err
	}
	ids, err := s.workbenchEmployeeIDs(ctx)
	if err != nil {
		return nil, err
	}
	resolver := s.companyResolver()
	inScope := map[string]workbenchDailyPerson{}
	locations := map[string]*time.Location{}
	for username, employee := range directory {
		if !sameDept(employee.Department, s.config.WorkbenchDepartment) || ids[username] == "" {
			continue
		}
		company, err := resolver.CompanyOf(ctx, username)
		if err != nil {
			return nil, err
		}
		if company.ID != orgboundary.HQCompanyID {
			continue
		}
		inScope[username] = workbenchDailyPerson{EmployeeID: ids[username], Username: username, DisplayName: truncateRunes(firstString(employee.DisplayName, username), 80), Active: employee.Active}
		locations[username] = workbenchEmployeeLocation(employee)
	}

	fromDate, _ := time.Parse("2006-01-02", from)
	toDate, _ := time.Parse("2006-01-02", to)
	rows, err := s.db.QueryContext(ctx, `
SELECT t.legacy_id, t.title, t.status, COALESCE(t.metadata, '{}'::jsonb)::text, t.updated_at, COALESCE(t.completed_at::text, ''), COALESCE(lower(u.username), '')
FROM tasks t LEFT JOIN users u ON u.id = t.assignee_user_id
WHERE COALESCE(t.metadata->>'plan_kind', '') <> ''
  AND t.metadata->>'plan_date' BETWEEN $1 AND $2`, fromDate.AddDate(0, 0, -1).Format("2006-01-02"), toDate.AddDate(0, 0, 1).Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	collected := []workbenchDailyRow{}
	for rows.Next() {
		var row workbenchDailyRow
		var metadata string
		if err := rows.Scan(&row.taskID, &row.title, &row.status, &metadata, &row.updatedAt, &row.completedAt, &row.username); err != nil {
			rows.Close()
			return nil, err
		}
		if json.Unmarshal([]byte(metadata), &row.metadata) != nil {
			rows.Close()
			return nil, fmt.Errorf("task %s metadata is not valid JSON", row.taskID)
		}
		collected = append(collected, row)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	type pending struct {
		person  workbenchDailyPerson
		date    string
		item    map[string]any
		row     workbenchDailyRow
		baseID  string
		prevRef string
	}
	work := []pending{}
	dateOf := map[string]string{}
	for _, row := range collected {
		owner := firstString(row.username, planItemOwner(TaskRecord{Metadata: row.metadata}))
		person, ok := inScope[owner]
		if !ok {
			continue
		}
		date, ok := workbenchWorkDate(row.metadata, locations[owner])
		if !ok {
			continue
		}
		dateOf[row.taskID] = date
		if date < from || date > to {
			continue
		}
		work = append(work, pending{person: person, date: date, row: row, baseID: row.taskID + "." + date, prevRef: stringFromAny(row.metadata["continues_from"])})
	}
	if len(work) > workbenchDailyPageItems*workbenchDailyMaxPages {
		return nil, errWorkbenchDailyTooLarge
	}

	exported := make([]workbenchDailyRow, 0, len(work))
	for _, p := range work {
		exported = append(exported, p.row)
	}
	rootTitles, err := s.workbenchRootWorkTitles(ctx, exported, collected)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	items := []map[string]any{}
	used := map[string]bool{}
	people := map[string]workbenchDailyPerson{}
	for _, p := range work {
		item := workbenchDailyItem(p.row, p.person.EmployeeID, p.date)
		workbenchApplyRootWork(item, p.row, rootTitles)
		if p.prevRef != "" {
			if prevDate := dateOf[p.prevRef]; prevDate != "" {
				item["continuation_of"] = p.prevRef + "." + prevDate
			} else if prevID, err := workbenchLatestExportID(ctx, tx, p.prevRef); err != nil {
				return nil, err
			} else if prevID != "" {
				item["continuation_of"] = prevID
			}
		}
		exportID, revision, err := workbenchAssignRevision(ctx, tx, p.baseID, p.row.taskID, p.person, p.date, item)
		if err != nil {
			return nil, err
		}
		item["id"], item["revision"] = exportID, revision
		used[exportID] = true
		people[p.person.EmployeeID] = p.person
		items = append(items, item)
	}

	vanished, err := workbenchVanishedItems(ctx, tx, from, to, used)
	if err != nil {
		return nil, err
	}
	for _, v := range vanished {
		items = append(items, v.item)
		person, ok := inScope[v.username]
		if !ok {
			employee := directory[v.username]
			person = workbenchDailyPerson{EmployeeID: v.employeeID, Username: firstString(v.username, v.employeeID), DisplayName: truncateRunes(firstString(employee.DisplayName, v.username, v.employeeID), 80), Active: employee.Active}
		}
		people[person.EmployeeID] = person
	}
	if len(items) > workbenchDailyPageItems*workbenchDailyMaxPages || len(people) > workbenchDailyMaxPeople {
		return nil, errWorkbenchDailyTooLarge
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if da, db := stringFromAny(a["work_date"]), stringFromAny(b["work_date"]); da != db {
			return da < db
		}
		if ea, eb := stringFromAny(a["employee_id"]), stringFromAny(b["employee_id"]); ea != eb {
			return ea < eb
		}
		return stringFromAny(a["id"]) < stringFromAny(b["id"])
	})
	directoryOut := make([]workbenchDailyPerson, 0, len(people))
	for _, person := range people {
		directoryOut = append(directoryOut, person)
	}
	sort.Slice(directoryOut, func(i, j int) bool { return directoryOut[i].EmployeeID < directoryOut[j].EmployeeID })
	return &workbenchDailySnapshot{
		ID: newWorkbenchSnapshotID(), AsOf: time.Now().In(workbenchDailyTokyo).Format(time.RFC3339),
		From: from, To: to, People: directoryOut, Items: items, CreatedAt: time.Now(),
	}, nil
}

func newWorkbenchSnapshotID() string {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return "snapshot-" + time.Now().In(workbenchDailyTokyo).Format("20060102-150405") + "-" + hex.EncodeToString(buf)
}

func (s *Service) workbenchEmployeeIDs(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT lower(username), CAST(id AS text) FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var username, id string
		if err := rows.Scan(&username, &id); err != nil {
			return nil, err
		}
		out[username] = id
	}
	return out, rows.Err()
}

func workbenchEmployeeLocation(employee orgscope.Employee) *time.Location {
	if name := strings.TrimSpace(employee.Timezone); name != "" {
		if location, err := time.LoadLocation(name); err == nil {
			return location
		}
	}
	return workbenchDailyTokyo
}

func workbenchWorkDate(metadata map[string]any, location *time.Location) (string, bool) {
	if start, ok := parseWorkerTime(stringFromAny(metadata["slot_start"])); ok && !start.IsZero() {
		return start.In(workbenchDailyTokyo).Format("2006-01-02"), true
	}
	planDate := validPlanDate(stringFromAny(metadata["plan_date"]))
	if planDate == "" {
		return "", false
	}
	if location == nil {
		location = workbenchDailyTokyo
	}
	local, err := time.ParseInLocation("2006-01-02", planDate, location)
	if err != nil {
		return "", false
	}
	return local.In(workbenchDailyTokyo).Format("2006-01-02"), true
}

func workbenchDailyStatus(status string, metadata map[string]any) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "cancelled", "declined":
		return "cancelled"
	case "done":
		return "completed"
	case "in_progress":
		return "in_progress"
	}
	if stringFromAny(metadata["started_at"]) != "" {
		return "in_progress"
	}
	return "planned"
}

func workbenchTokyoTime(value string) any {
	if t, ok := parseWorkerTime(value); ok && !t.IsZero() {
		return t.In(workbenchDailyTokyo).Format(time.RFC3339)
	}
	return nil
}

func workbenchDailyItem(row workbenchDailyRow, employeeID, workDate string) map[string]any {
	m := row.metadata
	status := workbenchDailyStatus(row.status, m)
	var completedAt any
	if status == "completed" {
		completedAt = workbenchTokyoTime(firstString(stringFromAny(m["settled_at"]), row.completedAt))
	}
	var projectID, cycleID, taskRef any
	if goal, ok := m["workbench_goal"].(map[string]any); ok {
		if id := stringFromAny(goal["project_id"]); workbenchDailyIDPattern.MatchString(id) {
			projectID = id
		}
		if id := stringFromAny(goal["cycle_id"]); workbenchDailyIDPattern.MatchString(id) {
			cycleID = id
		}
	}
	if task, ok := m["workbench_task"].(map[string]any); ok {
		if id := stringFromAny(task["id"]); workbenchDailyIDPattern.MatchString(id) {
			taskRef = id
		}
	}
	issueRefs, evidence := workbenchDailyRefs(m["workbench_refs"])
	return map[string]any{
		"employee_id":       employeeID,
		"work_date":         workDate,
		"project_id":        projectID,
		"cycle_id":          cycleID,
		"workspace_task_id": taskRef,
		"status":            status,
		"title":             truncateRunes(strings.TrimSpace(row.title), 200),
		"actual_result":     truncateRunes(strings.TrimSpace(stringFromAny(m["completion_note"])), 4000),
		"updated_at":        row.updatedAt.In(workbenchDailyTokyo).Format(time.RFC3339),
		"completed_at":      completedAt,
		"continuation_of":   nil,
		"issue_refs":        issueRefs,
		"evidence":          evidence,
	}
}

func workbenchDailyRefs(raw any) ([]map[string]any, []map[string]any) {
	issues, evidence := []map[string]any{}, []map[string]any{}
	refs, _ := raw.(map[string]any)
	for _, entry := range anyMaps(refs["issue_refs"]) {
		repo, number := stringFromAny(entry["repository"]), int64(numFromAny(entry["number"]))
		if workbenchDailyRepoPattern.MatchString(repo) && number > 0 && len(issues) < 20 {
			issues = append(issues, map[string]any{"repository": repo, "number": number})
		}
	}
	for _, entry := range anyMaps(refs["evidence"]) {
		if len(evidence) >= 30 {
			break
		}
		kind := stringFromAny(entry["kind"])
		repo := stringFromAny(entry["repository"])
		switch kind {
		case "pr", "test", "deployment":
			if number := int64(numFromAny(entry["number"])); workbenchDailyRepoPattern.MatchString(repo) && number > 0 {
				evidence = append(evidence, map[string]any{"kind": kind, "repository": repo, "number": number})
			}
		case "commit":
			if sha := stringFromAny(entry["sha"]); workbenchDailyRepoPattern.MatchString(repo) && workbenchDailyShaPattern.MatchString(sha) {
				evidence = append(evidence, map[string]any{"kind": kind, "repository": repo, "sha": sha})
			}
		case "document":
			title, url := truncateRunes(strings.TrimSpace(stringFromAny(entry["title"])), 200), strings.TrimSpace(stringFromAny(entry["url"]))
			if title != "" && strings.HasPrefix(url, "https://") && len(url) <= 2048 {
				evidence = append(evidence, map[string]any{"kind": kind, "title": title, "url": url})
			}
		}
	}
	return issues, evidence
}

func anyMaps(value any) []map[string]any {
	list, _ := value.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		if m, ok := entry.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func workbenchContentHash(item map[string]any) (string, []byte, error) {
	content := map[string]any{}
	for key, value := range item {
		if key != "revision" && key != "id" {
			content[key] = value
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), raw, nil
}

func workbenchAssignRevision(ctx context.Context, tx *sql.Tx, baseID, taskID string, person workbenchDailyPerson, workDate string, item map[string]any) (string, int64, error) {
	hash, _, err := workbenchContentHash(item)
	if err != nil {
		return "", 0, err
	}
	exportID := baseID
	for attempt := 0; attempt < 2; attempt++ {
		var stored struct {
			revision int64
			hash     string
			employee string
		}
		err := tx.QueryRowContext(ctx, `SELECT revision, content_hash, employee_id FROM workbench_daily_export_revisions WHERE export_id = $1 FOR UPDATE`, exportID).
			Scan(&stored.revision, &stored.hash, &stored.employee)
		if errors.Is(err, sql.ErrNoRows) {
			item["id"], item["revision"] = exportID, int64(1)
			payload, _ := json.Marshal(item)
			if _, err := tx.ExecContext(ctx, `
INSERT INTO workbench_daily_export_revisions (export_id, task_id, employee_id, username, work_date, revision, content_hash, payload)
VALUES ($1, $2, $3, $4, $5, 1, $6, $7)`, exportID, taskID, person.EmployeeID, person.Username, workDate, hash, string(payload)); err != nil {
				return "", 0, err
			}
			return exportID, 1, nil
		}
		if err != nil {
			return "", 0, err
		}
		if stored.employee != person.EmployeeID {
			exportID = baseID + "." + strings.ReplaceAll(person.EmployeeID, "-", "")[:8]
			continue
		}
		if stored.hash == hash {
			return exportID, stored.revision, nil
		}
		next := stored.revision + 1
		item["id"], item["revision"] = exportID, next
		payload, _ := json.Marshal(item)
		if _, err := tx.ExecContext(ctx, `
UPDATE workbench_daily_export_revisions SET revision = $2, content_hash = $3, payload = $4, username = $5, updated_at = now()
WHERE export_id = $1`, exportID, next, hash, string(payload), person.Username); err != nil {
			return "", 0, err
		}
		return exportID, next, nil
	}
	return "", 0, fmt.Errorf("export id collision for %s", baseID)
}

func workbenchLatestExportID(ctx context.Context, tx *sql.Tx, taskID string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT export_id FROM workbench_daily_export_revisions WHERE task_id = $1 ORDER BY work_date DESC, export_id DESC LIMIT 1`, taskID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

type workbenchVanished struct {
	item       map[string]any
	employeeID string
	username   string
}

func workbenchVanishedItems(ctx context.Context, tx *sql.Tx, from, to string, used map[string]bool) ([]workbenchVanished, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT export_id, employee_id, username, revision, payload::text
FROM workbench_daily_export_revisions
WHERE work_date BETWEEN $1 AND $2
ORDER BY export_id
FOR UPDATE`, from, to)
	if err != nil {
		return nil, err
	}
	type stored struct {
		id, employee, username string
		revision               int64
		payload                map[string]any
	}
	missing := []stored{}
	for rows.Next() {
		var s stored
		var payload string
		if err := rows.Scan(&s.id, &s.employee, &s.username, &s.revision, &payload); err != nil {
			rows.Close()
			return nil, err
		}
		if used[s.id] {
			continue
		}
		if err := json.Unmarshal([]byte(payload), &s.payload); err != nil {
			rows.Close()
			return nil, fmt.Errorf("stored export %s payload invalid: %w", s.id, err)
		}
		missing = append(missing, s)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	out := []workbenchVanished{}
	for _, s := range missing {
		item := s.payload
		item["id"] = s.id
		if stringFromAny(item["status"]) != "cancelled" {
			item["status"] = "cancelled"
			hash, _, err := workbenchContentHash(item)
			if err != nil {
				return nil, err
			}
			s.revision++
			item["revision"] = s.revision
			payload, _ := json.Marshal(item)
			if _, err := tx.ExecContext(ctx, `UPDATE workbench_daily_export_revisions SET revision = $2, content_hash = $3, payload = $4, updated_at = now() WHERE export_id = $1`, s.id, s.revision, hash, string(payload)); err != nil {
				return nil, err
			}
		}
		item["revision"] = s.revision
		out = append(out, workbenchVanished{item: item, employeeID: s.employee, username: s.username})
	}
	return out, nil
}

func workbenchRootWorkID(row workbenchDailyRow) string {
	return firstString(strings.TrimSpace(stringFromAny(row.metadata["series_id"])), row.taskID)
}

func workbenchRootWorkEligible(item map[string]any) bool {
	return item["project_id"] != nil && item["cycle_id"] != nil && item["workspace_task_id"] == nil
}

func workbenchApplyRootWork(item map[string]any, row workbenchDailyRow, titles map[string]string) {
	if !workbenchRootWorkEligible(item) {
		return
	}
	root := workbenchRootWorkID(row)
	if !workbenchDailyIDPattern.MatchString(root) {
		return
	}
	item["root_work_id"] = root
	item["root_work_title"] = truncateRunes(strings.TrimSpace(firstString(titles[root], row.title)), 200)
}

func (s *Service) workbenchRootWorkTitles(ctx context.Context, exported, collected []workbenchDailyRow) (map[string]string, error) {
	titles := map[string]string{}
	for _, row := range collected {
		titles[row.taskID] = row.title
	}
	missing := []string{}
	seen := map[string]bool{}
	for _, row := range exported {
		root := workbenchRootWorkID(row)
		if _, ok := titles[root]; ok || seen[root] {
			continue
		}
		seen[root] = true
		missing = append(missing, root)
	}
	if len(missing) == 0 {
		return titles, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT legacy_id, title FROM tasks WHERE legacy_id IN (SELECT jsonb_array_elements_text($1::jsonb))`, jsonText(missing))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		titles[id] = title
	}
	return titles, rows.Err()
}
