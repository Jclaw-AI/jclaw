package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	resourceTypeArticle    = "article"
	resourceTypeTable      = "table"
	resourceTypeFile       = "file"
	resourceTypeCredential = "credential"

	maxResourcePayloadBytes = 256 * 1024
	maxArticlePayloadText   = 200 * 1024
	maxTableColumns         = 64
	maxTableRows            = 500
)

var validTableColumnTypes = map[string]struct{}{
	"text":     {},
	"number":   {},
	"date":     {},
	"datetime": {},
	"boolean":  {},
	"select":   {},
	"url":      {},

	"textarea": {},
	"user":     {},
	"phone":    {},
	"email":    {},
	"file":     {},
}

func normalizeResourceType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case resourceTypeArticle, "doc", "document", "note", "link", "contact", "misc":
		return resourceTypeArticle
	case resourceTypeTable, "sheet", "spreadsheet":
		return resourceTypeTable
	case resourceTypeFile, "attachment", "binary":
		return resourceTypeFile
	case resourceTypeCredential, "api_key", "apikey", "secret":
		return resourceTypeCredential
	default:
		return ""
	}
}

func inferResourceType(record ResourceRecord) string {
	if typ := normalizeResourceType(record.Type); typ != "" {
		return typ
	}
	raw := strings.ToLower(strings.TrimSpace(record.Type))
	if raw != "" {
		return raw
	}
	category := normalizeResourceCategory(record.Category)
	if category == "credential" || category == "api_key" || record.HasSecret || strings.TrimSpace(stringFromAny(record.Metadata["secret_payload"])) != "" {
		return resourceTypeCredential
	}
	return resourceTypeArticle
}

func resourcePayloadFromWriteBody(body map[string]any) (map[string]any, error) {
	value, ok := body["payload"]
	if !ok || value == nil {
		return map[string]any{}, nil
	}
	payload, err := resourcePayloadFromAny(value)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func normalizeResourceWritePatch(patch map[string]any) (map[string]any, error) {
	if patch == nil {
		return patch, nil
	}
	out := map[string]any{}
	for key, value := range patch {
		out[key] = value
	}
	if value, ok := firstPresentAny(out, "effective_at", "effectiveAt", "effectiveat"); ok {
		parsed, err := parseResourceOptionalTime(value)
		if err != nil {
			return nil, fmt.Errorf("effective_at must be RFC3339 or YYYY-MM-DD: %w", err)
		}
		out["effective_at"] = parsed
	}
	if value, ok := firstPresentAny(out, "expires_at", "expiresAt", "expiresat"); ok {
		parsed, err := parseResourceOptionalTime(value)
		if err != nil {
			return nil, fmt.Errorf("expires_at must be RFC3339 or YYYY-MM-DD: %w", err)
		}
		out["expires_at"] = parsed
	}
	if value, ok := out["payload"]; ok {
		payload, err := resourcePayloadFromAny(value)
		if err != nil {
			return nil, err
		}
		out["payload"] = payload
	}
	return out, nil
}

func resourcePayloadFromAny(value any) (map[string]any, error) {
	switch typed := value.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		if typed == nil {
			return map[string]any{}, nil
		}
		return typed, nil
	case string:
		raw := strings.TrimSpace(typed)
		if raw == "" {
			return map[string]any{}, nil
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return nil, fmt.Errorf("payload must be a JSON object: %w", err)
		}
		if payload == nil {
			return map[string]any{}, nil
		}
		return payload, nil
	default:
		return nil, errors.New("payload must be a JSON object")
	}
}

func firstPresentAny(body map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, ok := body[key]; ok {
			return value, true
		}
	}
	return nil, false
}

func resourceTimeFromWriteBody(body map[string]any, keys ...string) (*time.Time, error) {
	value, ok := firstPresentAny(body, keys...)
	if !ok {
		return nil, nil
	}
	return parseResourceOptionalTime(value)
}

func parseResourceOptionalTime(value any) (*time.Time, error) {
	switch typed := value.(type) {
	case nil:
		return nil, nil
	case time.Time:
		t := typed.UTC()
		return &t, nil
	case *time.Time:
		if typed == nil {
			return nil, nil
		}
		t := typed.UTC()
		return &t, nil
	case string:
		raw := strings.TrimSpace(typed)
		if raw == "" {
			return nil, nil
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
			parsed, err := time.Parse(layout, raw)
			if err == nil {
				t := parsed.UTC()
				return &t, nil
			}
		}
		return nil, fmt.Errorf("invalid timestamp %q", raw)
	default:
		return nil, fmt.Errorf("invalid timestamp value %T", value)
	}
}

func mustResourceTimePointer(value any) *time.Time {
	parsed, err := parseResourceOptionalTime(value)
	if err != nil {
		return nil
	}
	return parsed
}

func (s *Service) validateResourceRecordForWrite(ctx context.Context, record ResourceRecord) error {
	record = normalizeResource(record)
	if normalizeResourceType(record.Type) == "" {
		return fmt.Errorf("invalid resource type %q", record.Type)
	}
	if record.EffectiveAt != nil && record.ExpiresAt != nil && !record.ExpiresAt.After(*record.EffectiveAt) {
		return errors.New("expires_at must be after effective_at")
	}
	payloadBody, err := json.Marshal(record.Payload)
	if err != nil {
		return fmt.Errorf("payload must be JSON serializable: %w", err)
	}
	if len(payloadBody) > maxResourcePayloadBytes {
		return fmt.Errorf("payload too large: max %d bytes", maxResourcePayloadBytes)
	}
	if err := rejectSecretLikePayloadKeys(record.Payload, "payload"); err != nil {
		return err
	}
	switch record.Type {
	case resourceTypeArticle:
		return validateArticlePayload(record.Payload)
	case resourceTypeTable:
		return validateTablePayload(record.Payload)
	case resourceTypeFile:
		return s.validateFilePayload(ctx, record.Payload)
	case resourceTypeCredential:
		return validateCredentialPayload(record.Payload)
	default:
		return fmt.Errorf("invalid resource type %q", record.Type)
	}
}

func rejectSecretLikePayloadKeys(value any, path string) error {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			lower := strings.ToLower(strings.TrimSpace(key))
			if isSecretLikePayloadKey(lower) {
				return fmt.Errorf("%s.%s must not contain credential plaintext; use top-level secret_payload + reveal", path, key)
			}
			if err := rejectSecretLikePayloadKeys(child, path+"."+key); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range typed {
			if err := rejectSecretLikePayloadKeys(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func isSecretLikePayloadKey(key string) bool {
	switch key {
	case "secret", "secrets", "password", "passwd", "pwd", "token", "access_token", "refresh_token", "api_key", "apikey", "private_key", "credential_plaintext", "plaintext", "secret_payload":
		return true
	default:
		return strings.Contains(key, "password") || strings.Contains(key, "secret") || strings.Contains(key, "token") || strings.Contains(key, "private_key")
	}
}

func validateArticlePayload(payload map[string]any) error {
	if len(payload) == 0 {
		return nil
	}
	if format := strings.ToLower(strings.TrimSpace(stringFromAny(payload["format"]))); format != "" {
		switch format {
		case "markdown", "plain", "text", "html":
		default:
			return errors.New("article payload.format must be markdown, plain, text or html")
		}
	}
	for _, key := range []string{"content_md", "content_text", "excerpt"} {
		if value, ok := payload[key]; ok && len(stringFromAny(value)) > maxArticlePayloadText {
			return fmt.Errorf("article payload.%s too large", key)
		}
	}
	if raw := strings.TrimSpace(stringFromAny(payload["source_url"])); raw != "" {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return errors.New("article payload.source_url must be an absolute URL")
		}
	}
	return nil
}

func validateTablePayload(payload map[string]any) error {
	columns := anySlice(payload["columns"])
	if len(columns) == 0 {

		if stringFromAny(payload["source"]) == "database" {
			return nil
		}
		return errors.New("table payload.columns must be a non-empty array")
	}
	if len(columns) > maxTableColumns {
		return fmt.Errorf("table payload.columns max %d", maxTableColumns)
	}
	seen := map[string]struct{}{}
	for i, raw := range columns {
		column := mapFromAny(raw)
		key := strings.TrimSpace(stringFromAny(column["key"]))
		if key == "" {
			return fmt.Errorf("table payload.columns[%d].key required", i)
		}
		if isSecretLikePayloadKey(strings.ToLower(key)) {
			return fmt.Errorf("table payload.columns[%d].key must not describe credential plaintext", i)
		}
		if _, ok := seen[key]; ok {
			return fmt.Errorf("table payload.columns[%d].key duplicate", i)
		}
		seen[key] = struct{}{}
		label := strings.TrimSpace(stringFromAny(column["label"]))
		if label == "" {
			return fmt.Errorf("table payload.columns[%d].label required", i)
		}
		columnType := strings.ToLower(strings.TrimSpace(firstString(stringFromAny(column["type"]), "text")))
		if _, ok := validTableColumnTypes[columnType]; !ok {
			return fmt.Errorf("table payload.columns[%d].type invalid", i)
		}
		if options, present := column["options"]; present && options != nil {
			if columnType != "select" {
				return fmt.Errorf("table payload.columns[%d].options only valid for select", i)
			}
			if len(toStringSlice(options)) == 0 {
				return fmt.Errorf("table payload.columns[%d].options must be a non-empty string array", i)
			}
		}
	}
	rows := anySlice(payload["rows"])

	if boolish(payload["row_storage"]) && len(rows) > 0 {
		return errors.New("row-storage dataset must not inline payload.rows; use /api/resources/{id}/rows")
	}
	if len(rows) > maxTableRows {
		return fmt.Errorf("table payload.rows max %d", maxTableRows)
	}
	for i, raw := range rows {
		if row := mapFromAny(raw); len(row) == 0 && raw != nil {
			return fmt.Errorf("table payload.rows[%d] must be an object", i)
		}
	}
	return nil
}

func (s *Service) validateFilePayload(ctx context.Context, payload map[string]any) error {
	fileID := strings.TrimSpace(stringFromAny(payload["file_id"]))
	if fileID == "" {
		return errors.New("file payload.file_id required")
	}
	if s.files == nil {
		return errors.New("file-service store is not configured")
	}
	file, found, err := s.files.GetFile(ctx, fileID)
	if err != nil {
		return fmt.Errorf("file payload.file_id lookup failed: %w", err)
	}
	if !found || file.Status != "ready" {
		return errors.New("file payload.file_id must reference a ready file-service file")
	}
	return nil
}

func validateCredentialPayload(payload map[string]any) error {
	if len(payload) == 0 {
		return nil
	}
	for _, key := range []string{"username", "account", "provider", "login_url", "notes", "rotation_due_at"} {
		if value, ok := payload[key]; ok {
			if _, isString := value.(string); !isString && value != nil {
				return fmt.Errorf("credential payload.%s must be a string", key)
			}
		}
	}
	if raw := strings.TrimSpace(stringFromAny(payload["login_url"])); raw != "" {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return errors.New("credential payload.login_url must be an absolute URL")
		}
	}
	return nil
}
