package resource

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type tableColumn struct {
	Key      string
	Label    string
	Type     string
	Required bool
	Unique   bool
	Options  []string
}

func isRowStorageDataset(record ResourceRecord) bool {
	return normalizeResourceType(record.Type) == resourceTypeTable && boolish(record.Payload["row_storage"])
}

func datasetColumns(record ResourceRecord) []tableColumn {
	out := []tableColumn{}
	for _, raw := range anySlice(record.Payload["columns"]) {
		col := mapFromAny(raw)
		key := strings.TrimSpace(stringFromAny(col["key"]))
		if key == "" {
			continue
		}
		out = append(out, tableColumn{
			Key:      key,
			Label:    firstString(strings.TrimSpace(stringFromAny(col["label"])), key),
			Type:     strings.ToLower(firstString(strings.TrimSpace(stringFromAny(col["type"])), "text")),
			Required: boolish(col["required"]),
			Unique:   boolish(col["unique"]),
			Options:  toStringSlice(col["options"]),
		})
	}
	return out
}

var datasetAdminRoleTokens = []string{"system_admin", "super_admin", "admin", "boss", "ceo", "president", "founder"}

func rolesContainDatasetAdmin(roles []string) bool {
	for _, role := range roles {
		lower := strings.ToLower(strings.TrimSpace(role))
		for _, want := range datasetAdminRoleTokens {
			if lower == want {
				return true
			}
		}
	}
	return false
}

func principalIsResourceAdmin(p resourcePrincipal) bool {
	return rolesContainDatasetAdmin(p.Roles)
}

func (s *Service) principalIsDatasetAdmin(ctx context.Context, p resourcePrincipal) bool {
	if principalIsResourceAdmin(p) {
		return true
	}
	if s.db == nil {
		return false
	}
	var roles string
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(string_agg(DISTINCT r.key, ' '), '')
FROM users u
JOIN user_roles ur ON ur.user_id = u.id
JOIN roles r ON r.id = ur.role_id
WHERE lower(u.username) = lower($1)
  AND u.principal_type = 'employee'`, p.Username).Scan(&roles)
	if err == nil && rolesContainDatasetAdmin(strings.Fields(roles)) {
		return true
	}

	var position string
	err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(ep.position, '')
FROM users u
JOIN employee_profiles ep ON ep.user_id = u.id
WHERE lower(u.username) = lower($1)
  AND u.principal_type = 'employee'
  AND ep.active
  AND ep.directory_visible
LIMIT 1`, p.Username).Scan(&position)
	if err != nil {
		return false
	}
	return rolesContainDatasetAdmin(strings.Fields(position))
}

type authzBossCacheEntry struct {
	boss bool
	at   time.Time
}

var (
	authzBossMu    sync.Mutex
	authzBossCache = map[string]authzBossCacheEntry{}
)

func (s *Service) authzSaysBoss(r *http.Request, username string) bool {
	if username == "" {
		return false
	}
	authzBossMu.Lock()
	if e, ok := authzBossCache[username]; ok && time.Since(e.at) < 5*time.Minute {
		authzBossMu.Unlock()
		return e.boss
	}
	authzBossMu.Unlock()
	base := firstString(s.config.AuthURL, "http://127.0.0.1:3463")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(base, "/")+"/api/authz/me", nil)
	if err != nil {
		return false
	}
	if c := r.Header.Get("Cookie"); c != "" {
		req.Header.Set("Cookie", c)
	}
	if a := r.Header.Get("Authorization"); a != "" {
		req.Header.Set("Authorization", a)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return false
	}
	var parsed struct {
		IsAdmin bool `json:"is_admin"`
		IsBoss  bool `json:"is_boss"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&parsed); err != nil {
		return false
	}
	boss := parsed.IsAdmin || parsed.IsBoss
	authzBossMu.Lock()
	authzBossCache[username] = authzBossCacheEntry{boss: boss, at: time.Now()}
	authzBossMu.Unlock()
	return boss
}

func (s *Service) requestIsDatasetAdmin(r *http.Request, p resourcePrincipal) bool {
	if s.principalIsDatasetAdmin(r.Context(), p) {
		return true
	}
	return s.authzSaysBoss(r, p.Username)
}

func (s *Service) handleDatasetPermissions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	principal, ok := s.resourcePrincipalFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"can_create":  true,
		"can_company": s.requestIsDatasetAdmin(r, principal),
	})
}

func (s *Service) canEditDatasetRows(r *http.Request, rr *aclResolver, record ResourceRecord, p resourcePrincipal) bool {
	return s.requestIsDatasetAdmin(r, p) || rr.canEditResolved(record, p)
}

func (s *Service) canAppendDatasetRows(r *http.Request, rr *aclResolver, record ResourceRecord, p resourcePrincipal) bool {
	if s.canEditDatasetRows(r, rr, record, p) {
		return true
	}
	return aclListMatches(normalizeResource(record).ACL["row_writers"], []string{p.Username})
}

func (s *Service) canTouchDatasetRow(r *http.Request, rr *aclResolver, record ResourceRecord, p resourcePrincipal, row TableRow) bool {
	if s.canEditDatasetRows(r, rr, record, p) {
		return true
	}
	return aclListMatches(normalizeResource(record).ACL["row_writers"], []string{p.Username}) &&
		normalizeUsername(row.CreatedBy) == p.Username
}

var (
	rowPhoneRe = regexp.MustCompile(`^[+0-9][0-9 ()\-]{4,24}$`)
	rowEmailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

func stringInSlice(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func validateRowData(cols []tableColumn, data map[string]any, partial bool) (map[string]any, error) {
	if data == nil {
		data = map[string]any{}
	}
	out := map[string]any{}
	for _, col := range cols {
		value, present := data[col.Key]
		text := strings.TrimSpace(stringFromAny(value))
		if !present || text == "" {
			if col.Required && !partial {
				return nil, fmt.Errorf("「%s」为必填", col.Label)
			}
			if present && col.Required && partial {
				return nil, fmt.Errorf("「%s」为必填,不能清空", col.Label)
			}
			if present {
				out[col.Key] = ""
			}
			continue
		}
		switch col.Type {
		case "number":
			parsed, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", ""), 64)
			if err != nil {
				return nil, fmt.Errorf("「%s」必须是数字:%q", col.Label, text)
			}
			out[col.Key] = parsed
		case "date":
			if _, err := time.Parse("2006-01-02", text); err != nil {
				return nil, fmt.Errorf("「%s」日期格式须为 YYYY-MM-DD:%q", col.Label, text)
			}
			out[col.Key] = text
		case "datetime":
			ok := false
			for _, layout := range []string{time.RFC3339, "2006-01-02 15:04", "2006-01-02T15:04"} {
				if _, err := time.Parse(layout, text); err == nil {
					ok = true
					break
				}
			}
			if !ok {
				return nil, fmt.Errorf("「%s」时间格式无效:%q", col.Label, text)
			}
			out[col.Key] = text
		case "boolean":
			out[col.Key] = boolish(value) || text == "true" || text == "1" || text == "是"
		case "select":
			if len(col.Options) > 0 && !stringInSlice(col.Options, text) {
				return nil, fmt.Errorf("「%s」必须是 %s 之一:%q", col.Label, strings.Join(col.Options, "/"), text)
			}
			out[col.Key] = text
		case "url":
			if u, err := url.Parse(text); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				return nil, fmt.Errorf("「%s」必须是 http(s) 链接:%q", col.Label, text)
			}
			out[col.Key] = text
		case "phone":
			if !rowPhoneRe.MatchString(text) {
				return nil, fmt.Errorf("「%s」电话格式无效:%q", col.Label, text)
			}
			out[col.Key] = text
		case "email":
			if !rowEmailRe.MatchString(text) {
				return nil, fmt.Errorf("「%s」邮箱格式无效:%q", col.Label, text)
			}
			out[col.Key] = text
		default:
			out[col.Key] = text
		}
	}
	return out, nil
}

func (s *Service) checkRowUnique(ctx context.Context, resourceID string, cols []tableColumn, data map[string]any, excludeRowID string) error {
	for _, col := range cols {
		if !col.Unique {
			continue
		}
		value := strings.TrimSpace(stringFromAny(data[col.Key]))
		if value == "" {
			continue
		}
		exists, err := s.rows.ValueExists(ctx, resourceID, col.Key, value, excludeRowID)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("「%s」已存在相同值:%q", col.Label, value)
		}
	}
	return nil
}

func (s *Service) handleResourceRows(w http.ResponseWriter, r *http.Request, parts []string) {
	principal, ok := s.resourcePrincipalFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	record, found, err := s.store.Get(r.Context(), parts[0])
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	resolver := s.newResolver(r.Context())
	if !found || !resolver.canReadResolved(record, principal) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	if !isRowStorageDataset(record) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "resource is not a row-storage dataset (payload.row_storage 必须为 true)"})
		return
	}
	switch {
	case len(parts) == 2:
		switch r.Method {
		case http.MethodGet:
			s.handleRowsList(w, r, record, principal)
		case http.MethodPost:
			s.handleRowCreate(w, r, record, resolver, principal)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		}
	case len(parts) == 3 && parts[2] == "bulk":
		s.handleRowsBulk(w, r, record, resolver, principal)
	case len(parts) == 3 && parts[2] == "export":
		s.handleRowsExport(w, r, record, principal)
	case len(parts) == 3:
		s.handleRowByID(w, r, record, resolver, principal, parts[2])
	default:
		http.NotFound(w, r)
	}
}

func rowQueryFromRequest(r *http.Request) RowQuery {
	q := RowQuery{
		Cursor: r.URL.Query().Get("cursor"),
		Limit:  intQuery(r, "limit", 50, 1, 500),
		Sort:   strings.TrimSpace(r.URL.Query().Get("sort")),
		Desc:   strings.EqualFold(r.URL.Query().Get("order"), "desc"),
		Query:  strings.TrimSpace(r.URL.Query().Get("q")),
	}
	for key, values := range r.URL.Query() {
		if !strings.HasPrefix(key, "filter[") || len(values) == 0 {
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(key, "filter["), "]")
		col, op := inner, "eq"
		if i := strings.Index(inner, "]["); i >= 0 {
			col, op = inner[:i], inner[i+2:]
		}
		switch op {
		case "eq", "gte", "lte", "contains":
		default:
			op = "eq"
		}
		if strings.TrimSpace(col) != "" && strings.TrimSpace(values[0]) != "" {
			q.Filters = append(q.Filters, RowFilter{Col: col, Op: op, Value: values[0]})
		}
	}
	return q
}

func (s *Service) handleRowsList(w http.ResponseWriter, r *http.Request, record ResourceRecord, _ resourcePrincipal) {
	page, err := s.rows.List(r.Context(), record.ID, rowQueryFromRequest(r))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "resource_id": record.ID, "rows": page.Rows, "total": page.Total, "next_cursor": page.NextCursor,
	})
}

func (s *Service) handleRowCreate(w http.ResponseWriter, r *http.Request, record ResourceRecord, resolver *aclResolver, principal resourcePrincipal) {
	if !s.canAppendDatasetRows(r, resolver, record, principal) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "no permission to add rows"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	cols := datasetColumns(record)
	data, err := validateRowData(cols, mapFromAny(firstNonNil(body["data"], body)), false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := s.checkRowUnique(r.Context(), record.ID, cols, data, ""); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	row, err := s.rows.Create(r.Context(), TableRow{ResourceID: record.ID, Data: data, CreatedBy: principal.Username})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.auditRowEvent("resource.row.create", record.ID, row.ID, principal.Username, nil)
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "row": row})
}

func (s *Service) handleRowByID(w http.ResponseWriter, r *http.Request, record ResourceRecord, resolver *aclResolver, principal resourcePrincipal, rowID string) {
	row, found, err := s.rows.Get(r.Context(), record.ID, rowID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "resource_id": record.ID, "row": row})
	case http.MethodPatch, http.MethodPut:
		if !s.canTouchDatasetRow(r, resolver, record, principal, row) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "no permission to edit this row"})
			return
		}
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		cols := datasetColumns(record)
		patch, err := validateRowData(cols, mapFromAny(firstNonNil(body["data"], body)), true)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		merged := map[string]any{}
		for k, v := range row.Data {
			merged[k] = v
		}
		for k, v := range patch {
			merged[k] = v
		}
		if err := s.checkRowUnique(r.Context(), record.ID, cols, patch, rowID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		updated, found, err := s.rows.Update(r.Context(), record.ID, rowID, merged)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		s.auditRowEvent("resource.row.update", record.ID, rowID, principal.Username, patch)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "row": updated})
	case http.MethodDelete:
		if !s.canTouchDatasetRow(r, resolver, record, principal, row) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "no permission to delete this row"})
			return
		}
		deleted, err := s.rows.SoftDelete(r.Context(), record.ID, rowID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !deleted {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		s.auditRowEvent("resource.row.delete", record.ID, rowID, principal.Username, nil)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": rowID})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

const maxBulkRows = 5000

func (s *Service) handleRowsBulk(w http.ResponseWriter, r *http.Request, record ResourceRecord, resolver *aclResolver, principal resourcePrincipal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	mode := firstString(strings.ToLower(strings.TrimSpace(stringFrom(body, "mode"))), "append")
	if mode != "append" && mode != "replace" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "mode must be append or replace"})
		return
	}

	if mode == "replace" && !s.canEditDatasetRows(r, resolver, record, principal) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "replace requires edit permission"})
		return
	}
	if !s.canAppendDatasetRows(r, resolver, record, principal) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "no permission to add rows"})
		return
	}
	items := anySlice(body["rows"])
	if len(items) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "rows must be a non-empty array"})
		return
	}
	if len(items) > maxBulkRows {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("rows max %d per request", maxBulkRows)})
		return
	}
	if mode == "replace" {
		if _, err := s.rows.SoftDeleteAll(r.Context(), record.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	cols := datasetColumns(record)
	type bulkFailure struct {
		Row    int    `json:"row"`
		Reason string `json:"reason"`
	}
	failed := []bulkFailure{}
	inserted := 0
	seenUnique := map[string]map[string]bool{}
	for _, col := range cols {
		if col.Unique {
			seenUnique[col.Key] = map[string]bool{}
		}
	}
	for i, raw := range items {
		data, err := validateRowData(cols, mapFromAny(raw), false)
		if err == nil {
			for _, col := range cols {
				if !col.Unique {
					continue
				}
				value := strings.TrimSpace(stringFromAny(data[col.Key]))
				if value == "" {
					continue
				}
				if seenUnique[col.Key][value] {
					err = fmt.Errorf("「%s」在本批内重复:%q", col.Label, value)
					break
				}
			}
		}
		if err == nil {
			err = s.checkRowUnique(r.Context(), record.ID, cols, data, "")
		}
		if err != nil {
			failed = append(failed, bulkFailure{Row: i + 1, Reason: err.Error()})
			continue
		}
		if _, err := s.rows.Create(r.Context(), TableRow{
			ResourceID: record.ID, Data: data, Source: "excel", CreatedBy: principal.Username,
		}); err != nil {
			failed = append(failed, bulkFailure{Row: i + 1, Reason: err.Error()})
			continue
		}
		for _, col := range cols {
			if col.Unique {
				if value := strings.TrimSpace(stringFromAny(data[col.Key])); value != "" {
					seenUnique[col.Key][value] = true
				}
			}
		}
		inserted++
	}
	s.auditRowEvent("resource.row.bulk_import", record.ID, "", principal.Username,
		map[string]any{"mode": mode, "inserted": inserted, "failed": len(failed)})
	if inserted > 0 || mode == "replace" {
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "inserted": inserted, "failed": failed, "mode": mode})
}

func (s *Service) handleRowsExport(w http.ResponseWriter, r *http.Request, record ResourceRecord, _ resourcePrincipal) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	cols := datasetColumns(record)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename*=UTF-8''%s.csv`, url.PathEscape(firstString(record.Title, record.ID))))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	writer := csv.NewWriter(w)
	header := make([]string, 0, len(cols))
	for _, col := range cols {
		header = append(header, col.Label)
	}
	_ = writer.Write(header)
	q := rowQueryFromRequest(r)
	q.Cursor, q.Limit = "", 500
	for {
		page, err := s.rows.List(r.Context(), record.ID, q)
		if err != nil {
			break
		}
		for _, row := range page.Rows {
			line := make([]string, 0, len(cols))
			for _, col := range cols {
				line = append(line, stringFromAny(row.Data[col.Key]))
			}
			_ = writer.Write(line)
		}
		writer.Flush()
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}
	writer.Flush()
}

func (s *Service) auditRowEvent(kind, resourceID, rowID, by string, extra map[string]any) {
	event := map[string]any{
		"type": kind, "resource_id": resourceID, "by": by,
		"at": time.Now().UTC().Format(time.RFC3339),
	}
	if rowID != "" {
		event["row_id"] = rowID
	}
	for k, v := range extra {
		event[k] = v
	}
	_ = s.appendResourceAuditEvent(event)
}
