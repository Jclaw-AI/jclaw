package resource

import (
	"bufio"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Service) handleResourcesAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	limit := intQuery(r, "limit", 200, 1, 1000)
	resourceID := strings.TrimSpace(r.URL.Query().Get("resource_id"))
	viewer := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("viewer")))
	events, err := s.loadResourceAuditEvents()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := []map[string]any{}
	for i := len(events) - 1; i >= 0 && len(out) < limit; i-- {
		event := events[i]
		if !strings.HasPrefix(stringFrom(event, "type"), "resource.") {
			continue
		}
		if resourceID != "" && stringFrom(event, "resource_id") != resourceID {
			continue
		}
		if viewer != "" {
			actor := strings.ToLower(firstString(
				stringFrom(event, "viewer"),
				stringFrom(event, "owner"),
				stringFrom(event, "editor"),
				stringFrom(event, "by"),
			))
			if actor != viewer {
				continue
			}
		}
		out = append(out, event)
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "count": len(out)})
}

func (s *Service) loadResourceAuditEvents() ([]map[string]any, error) {
	file := s.resourceAuditFile()
	fh, err := os.Open(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []map[string]any{}, nil
		}
		return nil, err
	}
	defer fh.Close()
	scanner := bufio.NewScanner(fh)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	events := []map[string]any{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event map[string]any
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		if err := decoder.Decode(&event); err != nil || event == nil {
			continue
		}
		events = append(events, event)
	}
	return events, scanner.Err()
}

func (s *Service) appendResourceAuditEvent(event map[string]any) error {
	file := s.resourceAuditFile()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if event == nil {
		event = map[string]any{}
	}
	if _, ok := event["ts"]; !ok {
		event["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	fh, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	return json.NewEncoder(fh).Encode(event)
}

func (s *Service) resourceAuditFile() string {
	file := strings.TrimSpace(s.config.AuditFile)
	if file == "" {
		file = filepath.Join(s.config.HarnessDir, "harness", "deploy-log", "events.jsonl")
	}
	return file
}
