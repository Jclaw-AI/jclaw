package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type logSource struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Type      string `json:"type"`
	Path      string `json:"-"`
	ErrPath   string `json:"-"`
	Container string `json:"-"`
	Unit      string `json:"-"`
}

func (s *Service) handleLogsRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/logs" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": publicLogSources(s.logSources())})
}

func (s *Service) handleLogsNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/logs/"), "/")
	if rest == "" || rest == "sources" {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sources": publicLogSources(s.logSources())})
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	sourceID := strings.Split(rest, "/")[0]
	lines, sourceName, regexMode, err := s.logLines(r.Context(), sourceID, r)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"source":   sourceName,
		"trace_id": strings.TrimSpace(r.URL.Query().Get("trace_id")),
		"regex":    regexMode,
		"lines":    lines,
		"count":    len(lines),
		"now":      time.Now().UnixMilli(),
	})
}

func (s *Service) logLines(ctx context.Context, sourceID string, r *http.Request) ([]string, string, bool, error) {
	tail := clampInt(queryInt(r, "tail", 200), 10, 2000)
	filter := strings.TrimSpace(r.URL.Query().Get("filter"))
	traceID := strings.TrimSpace(r.URL.Query().Get("trace_id"))
	regexMode := truthy(r.URL.Query().Get("regex"))
	if traceID != "" {
		lines, err := s.readTraceLines(ctx, traceID, tail)
		return lines, "trace", regexMode || parseSlashRegex(filter) != nil, err
	}
	var source logSource
	found := false
	for _, item := range s.logSources() {
		if item.ID == sourceID {
			source = item
			found = true
			break
		}
	}
	if !found {
		return nil, "", false, errors.New("未知日志源")
	}
	lines, err := readLogSource(ctx, source, tail)
	if err != nil {
		return nil, sourceID, false, err
	}
	lines, regexMode = filterLines(lines, filter, regexMode)
	return lines, sourceID, regexMode, nil
}

func (s *Service) readTraceLines(ctx context.Context, traceID string, tail int) ([]string, error) {
	out := []string{}
	for _, sourceID := range []string{"harness-listener", "gateway", "events"} {
		var source logSource
		found := false
		for _, item := range s.logSources() {
			if item.ID == sourceID {
				source = item
				found = true
				break
			}
		}
		if !found {
			continue
		}
		lines, err := readLogSource(ctx, source, tail)
		if err != nil {
			continue
		}
		for _, line := range lines {
			if lineHasTraceID(line, traceID) {
				out = append(out, "["+sourceID+"] "+line)
			}
		}
	}
	sortLinesByTime(out)
	if len(out) > tail {
		out = out[len(out)-tail:]
	}
	return out, nil
}

func (s *Service) logSources() []logSource {
	logsDir := firstNonEmpty(s.config.LogsDir, "/opt/jclaw/logs")
	harnessDir := firstNonEmpty(s.config.HarnessDir, filepath.Join("apps", "harness"))
	return []logSource{
		{ID: "harness-listener", Label: "Worker 兼容事件（legacy harness-listener）", Type: "journal", Unit: "jclaw@jclaw-worker.service", Path: filepath.Join(logsDir, "harness-listener.out.log"), ErrPath: filepath.Join(logsDir, "harness-listener.err.log")},
		{ID: "gateway", Label: "Gateway（MM / LLM / 通话）", Type: "journal", Unit: "jclaw@jclaw-gateway.service", Path: filepath.Join(logsDir, "gateway.out.log"), ErrPath: filepath.Join(logsDir, "gateway.err.log")},
		{ID: "dashboard", Label: "后台本身", Type: "journal", Unit: "jclaw@jclaw-admin.service", Path: filepath.Join(logsDir, "dashboard.out.log"), ErrPath: filepath.Join(logsDir, "dashboard.err.log")},
		{ID: "llm-adapter", Label: "LLM 适配器", Type: "journal", Unit: "jclaw@jclaw-llm-adapter.service", Path: filepath.Join(logsDir, "llm-adapter.out.log")},
		{ID: "harness-audio", Label: "语音转写（legacy local，默认停用）", Type: "journal", Unit: "jclaw@jclaw-call.service", Path: filepath.Join(logsDir, "harness-audio.out.log")},
		{ID: "bot", Label: "MM 基础 bot", Type: "file", Path: filepath.Join(logsDir, "bot.out.log")},
		{ID: "events", Label: "业务事件（task.* call.* 等）", Type: "jsonl", Path: filepath.Join(harnessDir, "data", "events.jsonl")},
		{ID: "mattermost", Label: "Mattermost 容器", Type: "docker", Container: "jclaw-mattermost"},
	}
}

func publicLogSources(sources []logSource) []map[string]string {
	out := make([]map[string]string, 0, len(sources))
	for _, source := range sources {
		out = append(out, map[string]string{"id": source.ID, "label": source.Label, "type": source.Type})
	}
	return out
}

func readLogSource(ctx context.Context, source logSource, tail int) ([]string, error) {
	switch source.Type {
	case "file", "jsonl":
		return readFileLogSource(source, tail)
	case "journal":
		lines := []string{}
		journalLines, journalErr := readJournalLogs(ctx, source.Unit, tail)
		if journalErr == nil {
			lines = append(lines, journalLines...)
		}
		fileLines, fileErr := readFileLogSource(source, tail)
		if fileErr == nil {
			lines = append(lines, fileLines...)
		}
		if len(lines) == 0 {
			if fileErr != nil {
				return nil, fileErr
			}
			if journalErr != nil {
				return nil, journalErr
			}
		}
		sortLinesByTime(lines)
		if len(lines) > tail {
			lines = lines[len(lines)-tail:]
		}
		return lines, nil
	case "docker":
		return readDockerLogs(ctx, source.Container, tail)
	default:
		return nil, errors.New("unsupported log source")
	}
}

func readFileLogSource(source logSource, tail int) ([]string, error) {
	lines, err := readFileTail(source.Path, tail)
	if err != nil {
		return nil, err
	}
	if source.ErrPath != "" {
		errLines, err := readFileTail(source.ErrPath, tail)
		if err == nil {
			for i := range errLines {
				errLines[i] = "[stderr] " + errLines[i]
			}
			lines = append(lines, errLines...)
			sortLinesByTime(lines)
			if len(lines) > tail {
				lines = lines[len(lines)-tail:]
			}
		}
	}
	return lines, nil
}

func readFileTail(path string, tail int) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	lines := []string{}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
			if len(lines) > tail {
				lines = lines[len(lines)-tail:]
			}
		}
	}
	return lines, scanner.Err()
}

func readDockerLogs(ctx context.Context, container string, tail int) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "logs", "--tail", stringInt(tail), container)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return splitLines(string(out)), nil
}

func readJournalLogs(ctx context.Context, unit string, tail int) ([]string, error) {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		return []string{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", "-u", unit, "-n", stringInt(tail), "--no-pager", "-o", "short-iso")
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return splitLines(string(out)), nil
}

func filterLines(lines []string, filter string, regexMode bool) ([]string, bool) {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return lines, regexMode
	}
	pattern := regexp.QuoteMeta(filter)
	flags := "(?i)"
	if parsed := parseSlashRegex(filter); parsed != nil {
		pattern = parsed.pattern
		flags = parsed.flags
		regexMode = true
	} else if regexMode {
		pattern = filter
	}
	re, err := regexp.Compile(flags + pattern)
	if err != nil {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(filter))
		regexMode = false
	}
	out := []string{}
	for _, line := range lines {
		if re.MatchString(line) {
			out = append(out, line)
		}
	}
	return out, regexMode
}

type slashRegex struct {
	pattern string
	flags   string
}

func parseSlashRegex(input string) *slashRegex {
	matches := regexp.MustCompile(`^/(.*)/([ims]*)$`).FindStringSubmatch(input)
	if matches == nil {
		return nil
	}
	flags := matches[2]
	if flags == "" {
		flags = "i"
	}
	prefix := ""
	if strings.Contains(flags, "i") {
		prefix += "(?i)"
	}
	if strings.Contains(flags, "m") {
		prefix += "(?m)"
	}
	if strings.Contains(flags, "s") {
		prefix += "(?s)"
	}
	return &slashRegex{pattern: matches[1], flags: prefix}
}

func lineHasTraceID(line string, traceID string) bool {
	wanted := strings.TrimSpace(traceID)
	if wanted == "" {
		return false
	}
	raw := strings.TrimSpace(line)
	if index := strings.Index(raw, "{"); index >= 0 {
		var record map[string]any
		if json.Unmarshal([]byte(raw[index:]), &record) == nil {
			if stringValue(record["trace_id"]) == wanted || stringValue(record["traceId"]) == wanted {
				return true
			}
		}
	}
	return strings.Contains(raw, wanted)
}

func sortLinesByTime(lines []string) {
	sort.SliceStable(lines, func(i, j int) bool {
		left := timestampPrefix(lines[i])
		right := timestampPrefix(lines[j])
		if left == "" || right == "" {
			return false
		}
		return left < right
	})
}

func timestampPrefix(line string) string {
	re := regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ][0-9:]{8}`)
	return re.FindString(line)
}

func splitLines(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func queryInt(r *http.Request, key string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get(key)))
	if err != nil {
		return fallback
	}
	return value
}

func clampInt(value int, min int, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "y":
		return true
	default:
		return false
	}
}

func stringInt(value int) string {
	return strconv.Itoa(value)
}
