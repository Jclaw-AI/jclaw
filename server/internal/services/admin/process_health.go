package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var adminHealthUnits = []string{
	"jclaw@jclaw-core.service",
	"jclaw@jclaw-auth.service",
	"jclaw@jclaw-chat.service",
	"jclaw@jclaw-resource.service",
	"jclaw@jclaw-admin.service",
	"jclaw@jclaw-people.service",
	"jclaw@jclaw-worker.service",
	"jclaw@jclaw-call.service",
	"jclaw@jclaw-ai.service",
}

func adminHealthPM2Compat(ctx context.Context) []map[string]any {
	rows, err := collectSystemdPM2Compat(ctx, adminHealthUnits)
	if err == nil && len(rows) > 0 {
		return rows
	}
	return []map[string]any{{
		"name":       "jclaw-admin",
		"status":     "online",
		"pid":        os.Getpid(),
		"mem_mb":     currentProcessMemMB(),
		"restarts":   0,
		"uptime_sec": processUptimeSec(),
	}}
}

type adminHealthItem struct {
	Name      string `json:"name"`
	Label     string `json:"label,omitempty"`
	Group     string `json:"group"`
	Kind      string `json:"kind,omitempty"`
	Status    string `json:"status"`
	Endpoint  string `json:"endpoint,omitempty"`
	Detail    string `json:"detail,omitempty"`
	PID       int64  `json:"pid,omitempty"`
	MemMB     int64  `json:"mem_mb,omitempty"`
	Restarts  int64  `json:"restarts,omitempty"`
	UptimeSec int64  `json:"uptime_sec,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
}

type adminHealthGroup struct {
	Key     string            `json:"key"`
	Label   string            `json:"label"`
	Total   int               `json:"total"`
	Online  int               `json:"online"`
	Warning int               `json:"warning"`
	Offline int               `json:"offline"`
	Items   []adminHealthItem `json:"items"`
}

type adminHTTPHealthTarget struct {
	Name         string
	Label        string
	Kind         string
	EnvKeys      []string
	DefaultURL   string
	HealthPath   string
	Reachability string
}

var adminJClawHealthTargets = []adminHTTPHealthTarget{
	{Name: "jclaw-core", Label: "Core 网关", Kind: "go-service", EnvKeys: []string{"JCLAW_CORE_ADDR"}, DefaultURL: "http://127.0.0.1:4100", HealthPath: "/healthz"},
	{Name: "jclaw-auth", Label: "认证服务", Kind: "go-service", EnvKeys: []string{"JCLAW_AUTH_ADDR"}, DefaultURL: "http://127.0.0.1:3463", HealthPath: "/healthz"},
	{Name: "jclaw-chat", Label: "聊天服务", Kind: "go-service", EnvKeys: []string{"JCLAW_CHAT_ADDR"}, DefaultURL: "http://127.0.0.1:3464", HealthPath: "/healthz"},
	{Name: "jclaw-resource", Label: "资料库服务", Kind: "go-service", EnvKeys: []string{"JCLAW_RESOURCE_ADDR"}, DefaultURL: "http://127.0.0.1:3462", HealthPath: "/healthz"},
	{Name: "jclaw-admin", Label: "管理中心", Kind: "go-service", EnvKeys: []string{"JCLAW_ADMIN_ADDR"}, DefaultURL: "http://127.0.0.1:3467", HealthPath: "/healthz"},
	{Name: "jclaw-people", Label: "人员服务", Kind: "go-service", EnvKeys: []string{"JCLAW_PEOPLE_ADDR"}, DefaultURL: "http://127.0.0.1:3465", HealthPath: "/healthz"},
	{Name: "jclaw-worker", Label: "任务服务", Kind: "go-service", EnvKeys: []string{"JCLAW_WORKER_ADDR"}, DefaultURL: "http://127.0.0.1:3461", HealthPath: "/healthz"},
	{Name: "jclaw-call", Label: "通话服务", Kind: "go-service", EnvKeys: []string{"JCLAW_CALL_ADDR"}, DefaultURL: "http://127.0.0.1:3460", HealthPath: "/healthz"},
	{Name: "jclaw-ai", Label: "AI 适配器", Kind: "go-service", EnvKeys: []string{"JCLAW_AI_ADDR"}, DefaultURL: "http://127.0.0.1:3457", HealthPath: "/healthz"},
}

var adminFoundationHealthTargets = []adminHTTPHealthTarget{
	{Name: "mattermost", Label: "Mattermost", Kind: "foundation", EnvKeys: []string{"JCLAW_MM_API_URL", "JCLAW_AUTH_MATTERMOST_API_URL", "JCLAW_CHAT_MATTERMOST_API_URL", "JCLAW_CALL_MATTERMOST_API_URL", "JCLAW_PEOPLE_MATTERMOST_API_URL"}, DefaultURL: "http://127.0.0.1:8065/api/v4", HealthPath: "/system/ping"},
	{Name: "livekit", Label: "LiveKit", Kind: "foundation", EnvKeys: []string{"LIVEKIT_API_URL"}, DefaultURL: "http://127.0.0.1:7880", Reachability: "tcp"},
	{Name: "qdrant", Label: "Qdrant", Kind: "foundation", EnvKeys: []string{"QDRANT_URL", "JCLAW_QDRANT_URL"}, DefaultURL: "http://127.0.0.1:6333", HealthPath: "/healthz"},
	{Name: "file-storage", Label: "文件存储", Kind: "foundation", EnvKeys: []string{"FILE_SERVICE_S3_ENDPOINT", "S3_ENDPOINT"}, DefaultURL: "http://127.0.0.1:8333", Reachability: "tcp"},
	{Name: "nginx", Label: "Nginx / 公网入口", Kind: "foundation", EnvKeys: []string{"JCLAW_NGINX_HEALTH_URL", "JCLAW_PUBLIC_BASE_URL", "PUBLIC_BASE_URL"}, Reachability: "http"},
	{Name: "redis", Label: "Redis", Kind: "foundation", EnvKeys: []string{"LIVEKIT_REDIS_ADDR", "REDIS_ADDR", "REDIS_URL"}, Reachability: "tcp"},
}

func (s *Service) adminHealthSnapshot(ctx context.Context) map[string]any {
	pm2 := adminHealthPM2Compat(ctx)
	groups := []adminHealthGroup{
		buildAdminHealthGroup("jclaw", "JClaw Go 服务", s.collectJClawHealth(ctx, pm2)),
		buildAdminHealthGroup("foundation", "底座服务", s.collectFoundationHealth(ctx)),
	}
	if apps := s.collectRegisteredAppHealth(ctx); len(apps) > 0 {
		groups = append(groups, buildAdminHealthGroup("apps", "平台注册应用", apps))
	}

	services := make([]adminHealthItem, 0)
	summary := map[string]int{"total": 0, "online": 0, "warning": 0, "offline": 0}
	for _, group := range groups {
		services = append(services, group.Items...)
		summary["total"] += group.Total
		summary["online"] += group.Online
		summary["warning"] += group.Warning
		summary["offline"] += group.Offline
	}

	return map[string]any{
		"pm2":        pm2,
		"services":   services,
		"groups":     groups,
		"summary":    summary,
		"ts":         time.Now().UnixMilli(),
		"go":         true,
		"service":    "jclaw-admin",
		"checked_at": time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Service) collectJClawHealth(ctx context.Context, pm2 []map[string]any) []adminHealthItem {
	processes := map[string]map[string]any{}
	for _, row := range pm2 {
		name := strings.TrimSpace(stringFromAny(row["name"]))
		if name != "" {
			processes[name] = row
			if !strings.HasPrefix(name, "jclaw-") {
				processes["jclaw-"+name] = row
			}
		}
	}

	results := make([]adminHealthItem, len(adminJClawHealthTargets))
	type itemResult struct {
		index int
		item  adminHealthItem
	}
	ch := make(chan itemResult, len(adminJClawHealthTargets))
	for idx, target := range adminJClawHealthTargets {
		go func(index int, target adminHTTPHealthTarget) {
			item := healthItemFromTarget(ctx, "jclaw", target)
			if row, ok := processes[target.Name]; ok {
				status := strings.ToLower(strings.TrimSpace(stringFromAny(row["status"])))
				if status == "online" {
					item.Status = "online"
					item.Detail = firstNonEmpty(item.Detail, "systemd active")
				}
				item.PID = int64FromAny(row["pid"])
				item.MemMB = int64FromAny(row["mem_mb"])
				item.Restarts = int64FromAny(row["restarts"])
				item.UptimeSec = int64FromAny(row["uptime_sec"])
			}
			ch <- itemResult{index: index, item: item}
		}(idx, target)
	}
	for range adminJClawHealthTargets {
		res := <-ch
		results[res.index] = res.item
	}
	return results
}

func (s *Service) collectFoundationHealth(ctx context.Context) []adminHealthItem {
	items := make([]adminHealthItem, 0, 1+len(adminFoundationHealthTargets))
	items = append(items, s.collectDatabaseHealth(ctx))
	type itemResult struct {
		index int
		item  adminHealthItem
	}
	ch := make(chan itemResult, len(adminFoundationHealthTargets))
	for idx, target := range adminFoundationHealthTargets {
		go func(index int, target adminHTTPHealthTarget) {
			ch <- itemResult{index: index, item: healthItemFromTarget(ctx, "foundation", target)}
		}(idx, target)
	}
	results := make([]adminHealthItem, len(adminFoundationHealthTargets))
	for range adminFoundationHealthTargets {
		res := <-ch
		results[res.index] = res.item
	}
	items = append(items, results...)
	return items
}

func (s *Service) collectDatabaseHealth(ctx context.Context) adminHealthItem {
	item := adminHealthItem{
		Name:      "postgres",
		Label:     "Postgres",
		Group:     "foundation",
		Kind:      "database",
		Status:    "warning",
		Endpoint:  "JCLAW_DATABASE_URL",
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if strings.TrimSpace(s.config.DatabaseURL) == "" {
		item.Detail = "未配置 JCLAW_DATABASE_URL，当前可能是文件模式"
		return item
	}
	if s.db == nil {
		item.Status = "offline"
		item.Detail = "数据库未连接"
		return item
	}
	pingCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	if err := s.db.PingContext(pingCtx); err != nil {
		item.Status = "offline"
		item.Detail = err.Error()
		return item
	}
	item.Status = "online"
	item.Detail = "ping ok"
	return item
}

func (s *Service) collectRegisteredAppHealth(ctx context.Context) []adminHealthItem {
	if s.db == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, COALESCE(NULLIF(name, ''), id), COALESCE(type, ''), COALESCE(base_url, ''), COALESCE(status, ''), COALESCE(last_error, '')
FROM apps
ORDER BY id
`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	items := []adminHealthItem{}
	for rows.Next() {
		var id, name, typ, baseURL, status, lastError string
		if err := rows.Scan(&id, &name, &typ, &baseURL, &status, &lastError); err != nil {
			continue
		}
		normalized := normalizeHealthStatus(status)
		if normalized == "unknown" {
			normalized = "warning"
		}
		items = append(items, adminHealthItem{
			Name:      id,
			Label:     name,
			Group:     "apps",
			Kind:      typ,
			Status:    normalized,
			Endpoint:  sanitizeHealthEndpoint(baseURL),
			Detail:    lastError,
			CheckedAt: time.Now().UTC().Format(time.RFC3339),
		})
	}
	return items
}

func healthItemFromTarget(ctx context.Context, group string, target adminHTTPHealthTarget) adminHealthItem {
	raw := healthTargetURL(target)
	item := adminHealthItem{
		Name:      target.Name,
		Label:     target.Label,
		Group:     group,
		Kind:      target.Kind,
		Status:    "warning",
		Endpoint:  sanitizeHealthEndpoint(raw),
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if strings.TrimSpace(raw) == "" {
		item.Detail = "未配置"
		return item
	}
	status, detail := checkAdminHealthTarget(ctx, raw, target)
	item.Status = status
	item.Detail = detail
	return item
}

func healthTargetURL(target adminHTTPHealthTarget) string {
	for _, key := range target.EnvKeys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			if strings.Contains(value, "://") {
				return value
			}
			return "http://" + value
		}
	}
	return target.DefaultURL
}

func checkAdminHealthTarget(ctx context.Context, raw string, target adminHTTPHealthTarget) (string, string) {
	mode := strings.TrimSpace(strings.ToLower(target.Reachability))
	if mode == "tcp" {
		return tcpHealthStatus(ctx, raw)
	}
	status, detail := httpHealthStatus(ctx, raw, target.HealthPath)
	if status == "offline" && mode == "http" {
		return status, detail
	}
	if status == "offline" && target.HealthPath != "" {
		if tcpStatus, tcpDetail := tcpHealthStatus(ctx, raw); tcpStatus == "online" {
			return "warning", "HTTP health failed: " + detail + "; TCP ok: " + tcpDetail
		}
	}
	return status, detail
}

func httpHealthStatus(ctx context.Context, raw string, healthPath string) (string, string) {
	endpoint, err := healthHTTPURL(raw, healthPath)
	if err != nil {
		return "offline", err.Error()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "offline", err.Error()
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "offline", err.Error()
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 400 {
		return "online", "HTTP " + strconv.Itoa(res.StatusCode)
	}
	if res.StatusCode < 500 {
		return "warning", "HTTP " + strconv.Itoa(res.StatusCode)
	}
	return "offline", "HTTP " + strconv.Itoa(res.StatusCode)
}

func tcpHealthStatus(ctx context.Context, raw string) (string, string) {
	host, err := healthTargetHost(raw)
	if err != nil {
		return "offline", err.Error()
	}
	dialer := &net.Dialer{Timeout: 1200 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return "offline", err.Error()
	}
	_ = conn.Close()
	return "online", "TCP reachable"
}

func healthHTTPURL(raw string, healthPath string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("empty endpoint")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("invalid endpoint")
	}
	if strings.TrimSpace(healthPath) != "" {
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/" + strings.TrimLeft(healthPath, "/")
		parsed.RawQuery = ""
		parsed.Fragment = ""
	}
	return parsed.String(), nil
}

func healthTargetHost(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("empty endpoint")
	}
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") || strings.Contains(raw, "://") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		if parsed.Host == "" {
			return "", errors.New("missing host")
		}
		return parsed.Host, nil
	}
	return raw, nil
}

func buildAdminHealthGroup(key string, label string, items []adminHealthItem) adminHealthGroup {
	group := adminHealthGroup{Key: key, Label: label, Items: items, Total: len(items)}
	for _, item := range items {
		switch normalizeHealthStatus(item.Status) {
		case "online":
			group.Online++
		case "offline":
			group.Offline++
		default:
			group.Warning++
		}
	}
	return group
}

func normalizeHealthStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "online", "ok", "active", "healthy", "running":
		return "online"
	case "offline", "failed", "down", "error", "unhealthy", "inactive":
		return "offline"
	case "warning", "warn", "degraded", "unknown":
		return "warning"
	default:
		if strings.TrimSpace(status) == "" {
			return "unknown"
		}
		return strings.ToLower(strings.TrimSpace(status))
	}
}

func sanitizeHealthEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if parsed.User != nil {
		parsed.User = url.User(parsed.User.Username())
	}
	if strings.EqualFold(parsed.Hostname(), "127.0.0.1") || strings.EqualFold(parsed.Hostname(), "localhost") {
		return parsed.String()
	}
	if parsed.Scheme == "http" && strings.Contains(parsed.Host, ":") {
		return fmt.Sprintf("%s://%s", parsed.Scheme, parsed.Host)
	}
	return parsed.String()
}

func int64FromAny(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case float64:
		return int64(typed)
	case float32:
		return int64(typed)
	case json.Number:
		parsed, _ := strconv.ParseInt(typed.String(), 10, 64)
		return parsed
	case string:
		return int64FromString(typed)
	default:
		return 0
	}
}

func collectSystemdPM2Compat(ctx context.Context, units []string) ([]map[string]any, error) {
	if len(units) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	args := []string{
		"show",
		"--no-pager",
		"-p", "Id",
		"-p", "ActiveState",
		"-p", "MainPID",
		"-p", "NRestarts",
		"-p", "MemoryCurrent",
		"-p", "ActiveEnterTimestampMonotonic",
	}
	args = append(args, units...)
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil {
		return nil, err
	}
	blocks := parseSystemctlShowBlocks(out)
	rows := make([]map[string]any, 0, len(blocks))
	uptime := systemUptimeSec()
	for _, block := range blocks {
		name := unitProcessName(block["Id"])
		if name == "" {
			continue
		}
		rows = append(rows, map[string]any{
			"name":       name,
			"status":     pm2StatusFromSystemd(block["ActiveState"]),
			"pid":        int64FromString(block["MainPID"]),
			"mem_mb":     bytesToMegabytes(int64FromString(block["MemoryCurrent"])),
			"restarts":   int64FromString(block["NRestarts"]),
			"uptime_sec": uptimeFromMonotonic(uptime, int64FromString(block["ActiveEnterTimestampMonotonic"])),
		})
	}
	return rows, nil
}

func parseSystemctlShowBlocks(out []byte) []map[string]string {
	parts := bytes.Split(bytes.TrimSpace(out), []byte("\n\n"))
	blocks := make([]map[string]string, 0, len(parts))
	for _, part := range parts {
		block := map[string]string{}
		for _, line := range bytes.Split(part, []byte("\n")) {
			key, value, ok := bytes.Cut(line, []byte("="))
			if !ok {
				continue
			}
			block[string(key)] = string(value)
		}
		if len(block) > 0 {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

func unitProcessName(unit string) string {
	unit = strings.TrimSuffix(strings.TrimSpace(unit), ".service")
	unit = strings.TrimPrefix(unit, "jclaw@")
	return unit
}

func pm2StatusFromSystemd(state string) string {
	switch strings.TrimSpace(strings.ToLower(state)) {
	case "active":
		return "online"
	case "":
		return "unknown"
	default:
		return state
	}
}

func int64FromString(value string) int64 {
	out, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || out < 0 {
		return 0
	}
	return out
}

func bytesToMegabytes(value int64) int64 {
	if value <= 0 {
		return 0
	}
	return value / 1024 / 1024
}

func uptimeFromMonotonic(systemUptimeSec float64, activeEnterUSec int64) int64 {
	if systemUptimeSec <= 0 || activeEnterUSec <= 0 {
		return 0
	}
	uptime := int64(systemUptimeSec - float64(activeEnterUSec)/1_000_000)
	if uptime < 0 {
		return 0
	}
	return uptime
}

func systemUptimeSec() float64 {
	body, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	first := strings.Fields(string(body))
	if len(first) == 0 {
		return 0
	}
	out, err := strconv.ParseFloat(first[0], 64)
	if err != nil {
		return 0
	}
	return out
}

func currentProcessMemMB() int64 {
	body, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(body))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return bytesToMegabytes(pages * int64(os.Getpagesize()))
}

func processUptimeSec() int64 {
	return int64(time.Since(startedAt).Seconds())
}

var startedAt = time.Now()
