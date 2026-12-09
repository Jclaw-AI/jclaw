package resource

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

const maxResourceBulkImportBytes = 4 * 1024 * 1024

func (s *Service) handleResourceBulkImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || strings.TrimSpace(identity.Username) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not authenticated"})
		return
	}
	owner := identity.Username
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxResourceBulkImportBytes))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "body too large"})
		return
	}
	rows, err := parseResourceImportRows(raw, r.Header.Get("Content-Type"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	if len(rows) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "rows 为空"})
		return
	}
	if len(rows) > 500 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "单次最多 500 行"})
		return
	}
	created := []map[string]any{}
	failed := []map[string]any{}
	for i, row := range rows {
		title := strings.TrimSpace(stringFromAny(row["title"]))
		if title == "" {
			failed = append(failed, map[string]any{"row": i + 1, "title": "(空)", "reason": "title 必填"})
			continue
		}
		tags := toStringSlice(row["tags"])
		if len(tags) == 0 {
			tags = splitList(stringFromAny(row["tags"]))
		}
		acl := mapFromAny(row["acl"])
		if len(acl) == 0 {
			acl = map[string]any{
				"users":    splitList(stringFromAny(row["acl_users"])),
				"projects": splitList(stringFromAny(row["acl_projects"])),
				"roles":    splitList(stringFromAny(row["acl_roles"])),
			}
			if boolish(row["acl_public"]) {
				acl["public"] = true
			}
		}
		metadata := mapFromAny(row["metadata"])
		payload, err := resourcePayloadFromWriteBody(row)
		if err != nil {
			failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": err.Error()})
			continue
		}
		effectiveAt, err := resourceTimeFromWriteBody(row, "effective_at", "effectiveAt", "effectiveat")
		if err != nil {
			failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": "effective_at must be RFC3339 or YYYY-MM-DD: " + err.Error()})
			continue
		}
		expiresAt, err := resourceTimeFromWriteBody(row, "expires_at", "expiresAt", "expiresat")
		if err != nil {
			failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": "expires_at must be RFC3339 or YYYY-MM-DD: " + err.Error()})
			continue
		}
		secretPayload := strings.TrimSpace(stringFromAny(row["secret_payload"]))
		record := ResourceRecord{
			Category:    normalizeResourceCategory(stringFromAny(row["category"])),
			Type:        stringFromAny(row["type"]),
			Title:       truncate(title, 200),
			Summary:     truncate(stringFromAny(row["summary"]), 500),
			Details:     truncate(stringFromAny(row["details"]), 4000),
			Owner:       owner,
			Visibility:  firstString(stringFromAny(row["visibility"]), "private"),
			Tags:        tags,
			ACL:         acl,
			HasSecret:   secretPayload != "",
			Metadata:    metadata,
			Payload:     payload,
			EffectiveAt: effectiveAt,
			ExpiresAt:   expiresAt,
		}
		if secretPayload != "" {
			protected, err := s.protectResourceCredential(secretPayload)
			if err != nil {
				failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": err.Error()})
				continue
			}
			if record.Metadata == nil {
				record.Metadata = map[string]any{}
			}
			record.Metadata["secret_payload"] = protected
		}
		if err := s.validateResourceRecordForWrite(r.Context(), record); err != nil {
			failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": err.Error()})
			continue
		}
		if identity, ok := s.sessionIdentity(r); ok && strings.TrimSpace(identity.Username) != "" {
			if err := s.validateResourceCompanyGrants(r.Context(), identity, record.Visibility, record.ACL, record.Payload); err != nil {
				failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": orgboundary.ErrorCode})
				continue
			}
		}
		createdRecord, err := s.store.Create(r.Context(), record)
		if err != nil {
			failed = append(failed, map[string]any{"row": i + 1, "title": title, "reason": err.Error()})
			continue
		}
		created = append(created, map[string]any{"id": createdRecord.ID, "title": createdRecord.Title, "has_secret": record.HasSecret})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": len(created), "failed": failed, "created": created, "total": len(rows)})
}

func parseResourceImportRows(raw []byte, contentType string) ([]map[string]any, error) {
	contentType = strings.ToLower(contentType)
	if strings.Contains(contentType, "text/csv") || strings.Contains(contentType, "text/plain") {
		return parseResourceImportCSV(string(raw))
	}
	var body map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	for _, item := range anySlice(body["rows"]) {
		if row := mapFromAny(item); len(row) > 0 {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func parseResourceImportCSV(raw string) ([]map[string]any, error) {
	reader := csv.NewReader(strings.NewReader(raw))
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, nil
	}
	headers := records[0]
	rows := make([]map[string]any, 0, len(records)-1)
	for _, record := range records[1:] {
		row := map[string]any{}
		for i, header := range headers {
			if i >= len(record) {
				continue
			}
			row[strings.TrimSpace(header)] = strings.TrimSpace(record[i])
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func anySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	default:
		return nil
	}
}

func splitList(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == '|' || r == '，' || r == '、'
	})
	out := []string{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func boolish(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(typed, "true") || typed == "1" || strings.EqualFold(typed, "yes")
	default:
		return false
	}
}
