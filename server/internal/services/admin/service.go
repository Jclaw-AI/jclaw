package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type Config struct {
	Addr                   string
	Environment            string
	SessionSecret          string
	SettingsFile           string
	AuditFile              string
	LogsDir                string
	HarnessDir             string
	HolidaysFile           string
	SkillLabelsFile        string
	AutoHolidaySyncEnabled bool
	AutoHolidaySyncHour    int
	AutoHolidaySyncMinute  int
	DatabaseDriver         string
	DatabaseURL            string
}

type Service struct {
	config         Config
	store          AdminStore
	db             *sql.DB
	backgroundOnce sync.Once

	boundary *orgboundary.Resolver
}

func ConfigFromEnv() Config {
	dbConfig := database.ConfigFromEnv()
	harnessDir := env("JCLAW_ADMIN_HARNESS_DIR", env("JCLAW_HARNESS_DIR", filepath.Join("apps", "harness")))
	return Config{
		Addr:                   env("JCLAW_ADMIN_ADDR", ":3467"),
		Environment:            firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development"),
		SessionSecret:          firstEnv("JCLAW_ADMIN_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		SettingsFile:           env("JCLAW_ADMIN_SETTINGS_FILE", filepath.Join("data", "settings.json")),
		AuditFile:              env("JCLAW_ADMIN_AUDIT_FILE", filepath.Join("data", "audit-events.json")),
		LogsDir:                env("JCLAW_ADMIN_LOGS_DIR", env("JCLAW_LOGS_DIR", "/opt/jclaw/logs")),
		HarnessDir:             harnessDir,
		HolidaysFile:           env("JCLAW_ADMIN_HOLIDAYS_FILE", filepath.Join(harnessDir, "data", "holidays.json")),
		SkillLabelsFile:        env("JCLAW_ADMIN_SKILL_LABELS_FILE", filepath.Join(harnessDir, "skills", "_shared", "skill-labels.json")),
		AutoHolidaySyncEnabled: boolEnv("JCLAW_ADMIN_HOLIDAY_SYNC_ENABLED", true),
		AutoHolidaySyncHour:    intEnv("JCLAW_ADMIN_HOLIDAY_SYNC_HOUR_JST", 3),
		AutoHolidaySyncMinute:  intEnv("JCLAW_ADMIN_HOLIDAY_SYNC_MINUTE_JST", 10),
		DatabaseDriver:         dbConfig.Driver,
		DatabaseURL:            dbConfig.URL,
	}
}

func New(config Config) (*Service, error) {
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	var err error
	var db *sql.DB
	var store AdminStore
	if strings.TrimSpace(config.DatabaseURL) != "" {
		dbConfig := database.ConfigFromEnv()
		dbConfig.Driver = firstNonEmpty(config.DatabaseDriver, dbConfig.Driver)
		dbConfig.URL = config.DatabaseURL
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		db, err = database.Open(ctx, dbConfig)
		if err != nil {
			return nil, err
		}

		store = NewSQLAdminStore(db, config.SettingsFile)
	} else {
		store = NewFileAdminStore(config.SettingsFile, config.AuditFile)
	}

	return &Service{config: config, store: store, db: db, boundary: orgboundary.New(db)}, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	adminAgentCatalog.Mount(mux)
	mux.HandleFunc("/api/health", s.overviewReadOnly(s.handleAPIHealth))
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	mux.HandleFunc("/api/admin/compat", s.handleCompat)
	mux.HandleFunc("/api/settings", s.adminOnly(s.handleSettings))
	mux.HandleFunc("/api/llm-config", s.adminOnly(s.handleLLMConfig))
	mux.HandleFunc("/api/llm-control-plane/discover-models", s.adminOnly(s.handleLLMControlProviderDiscover))
	mux.HandleFunc("/api/llm-control-plane/import-from-settings", s.adminOnly(s.handleLLMControlImport))
	mux.HandleFunc("/api/llm-control-plane", s.adminOnly(s.handleLLMControlPlane))
	mux.HandleFunc("/api/audit/events", s.adminOnly(s.handleAuditEvents))
	mux.HandleFunc("/api/system", s.systemReadOnly(s.handleSystem))
	mux.HandleFunc("/api/logs", s.adminOnly(s.handleLogsRoot))
	mux.HandleFunc("/api/logs/", s.adminOnly(s.handleLogsNested))
	mux.HandleFunc("/api/admin/llm-debug", s.adminOnly(s.handleAdminLLMDebug))
	mux.HandleFunc("/api/skill-labels", s.requireAnyPermission([]string{
		"people.employee.write",
		"admin.system.read",
		"admin.system.write",
		"admin.settings",
	}, "people.profile.write required", s.handleSkillLabels))

	mux.HandleFunc("/api/holidays", s.adminOnly(s.handleHolidays))
	mux.HandleFunc("/api/holidays/calendar", s.holidayCalendarOnly(s.handleHolidayCalendar))
	mux.HandleFunc("/api/holidays/sync", s.adminOnly(s.handleHolidaysSync))
	mux.HandleFunc("/api/holidays/status", s.adminOnly(s.handleHolidaysStatus))
	mux.HandleFunc("/api/holidays/", s.adminOnly(s.handleHolidaysNested))
	return mux
}

func (s *Service) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func adminBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-admin",
		Name:        "JClaw Admin",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "Admin domain facade for system settings, LLM routes, logs, audit events and holidays.",
		Health:      "/healthz",
		Entry:       "/api/admin/compat",
		Menus: []manifest.MenuItem{
			{Key: "admin.settings", Label: "系统信息", Path: "/api/settings", Icon: "settings", Permission: "admin.settings", Order: 40, UIPaths: []string{"/vue/admin?tab=system", "/vue/admin?tab=holidays"}, UISection: "system"},
			{Key: "admin.logs", Label: "日志", Path: "/api/logs", Icon: "scroll-text", Permission: "admin.logs", Order: 30, UIPath: "/vue/admin?tab=logs", UISection: "system"},
			{Key: "admin.audit", Label: "审计事件", Path: "/api/audit/events", Icon: "shield-alert", Permission: "audit.view", Order: 20, UIPath: "/vue/admin?tab=audit", UISection: "system"},
			{Key: "admin.keywords", Label: "关键词库", Path: "/api/keywords", Icon: "book-open", Permission: "people.employee.write", Order: 30, UIPath: "/vue/admin?tab=keywords", UISection: "content"},
		},
		Permissions: []manifest.Permission{
			{Key: "admin.settings", Label: "系统设置"},
			{Key: "admin.holidays.read", Label: "查看节假日"},
			{Key: "admin.logs", Label: "查看日志"},
			{Key: "admin.audit", Label: "审计"},
		},
		API: manifest.APIContract{OpenAPI: "/openapi.json"},
		Events: manifest.EventContract{
			Publishes: []string{
				"settings.updated",
				"audit.event_recorded",
			},
			Subscribes: []string{
				"employee.updated",
				"task.updated",
				"resource.updated",
			},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	return adminAgentCatalog.DecorateManifest(manifest.LoadRuntime(adminBaseManifest(), "JCLAW_ADMIN_MANIFEST_FILE"))
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-admin",
		"mode":    "go-admin-owned",
	}))
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-admin",
		"mode":    "go-admin-owned",
		"next": []string{
			"Split remaining /api/admin/* endpoints into owned services as they are migrated.",
		},
	})
}

func (s *Service) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		settings, err := s.store.GetSettings(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, settings)
	case http.MethodPut:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		identity, _ := requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
		settings, err := s.store.PutSettings(r.Context(), body, identity.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": settings})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleLLMConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		config, err := s.store.GetLLMConfig(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, config)
	case http.MethodPut:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		identity, _ := requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
		if err := s.store.PutLLMConfig(r.Context(), body, identity.Username); err != nil {
			if errors.Is(err, ErrLLMConfigWriteGone) {

				writeJSON(w, http.StatusGone, map[string]any{"error": "旧版 LLM 配置写入口已下线,请使用 /api/llm-control-plane(管理后台「LLM 中心」)", "use": "/api/llm-control-plane"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleLLMControlPlane(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		payload, err := s.store.GetLLMControlPlane(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		revision, err := llmControlPlaneRevisionFromPayload(payload)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", llmControlPlaneETag(revision))
		writeJSON(w, http.StatusOK, payload)
	case http.MethodPut:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		expectedRevision, err := parseLLMControlPlaneExpectedRevision(r, body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "invalid_revision_precondition"})
			return
		}
		identity, _ := requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
		revision, err := s.store.SaveLLMControlPlane(r.Context(), body, identity.Username, expectedRevision)
		if errors.Is(err, ErrLLMControlPlaneRevisionConflict) {
			w.Header().Set("ETag", llmControlPlaneETag(revision))
			writeJSON(w, http.StatusPreconditionFailed, map[string]any{
				"ok":               false,
				"error":            err.Error(),
				"code":             "revision_conflict",
				"current_revision": revision,
				"revision":         revision,
			})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("ETag", llmControlPlaneETag(revision))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revision": revision})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleLLMControlImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, _ := requestauth.SignedIdentityFromRequest(r, s.config.SessionSecret)
	summary, err := s.store.ImportSettingsIntoControlPlane(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if revision, ok := summary["revision"].(string); ok && validLLMControlPlaneRevision(revision) {
		w.Header().Set("ETag", llmControlPlaneETag(revision))
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Service) handleAuditEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := s.store.ListAuditEvents(r.Context(), AuditFilter{
		Actor:        r.URL.Query().Get("actor"),
		Action:       r.URL.Query().Get("action"),
		ResourceType: firstNonEmpty(r.URL.Query().Get("resource_type"), r.URL.Query().Get("target_type")),
		ResourceID:   firstNonEmpty(r.URL.Query().Get("resource_id"), r.URL.Query().Get("target_id")),
		From:         r.URL.Query().Get("from"),
		To:           r.URL.Query().Get("to"),
		Limit:        limit,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "events": events})
}

func (s *Service) handleSystem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	envKeys := []string{
		"JCLAW_MM_URL",
		"JCLAW_MM_API_URL",
		"VLLM_HOST",
		"VLLM_MODEL",
		"MATTERMOST_BOT_USER_ID",
		"JCLAW_BOT_USER_ID",
		"LLM_DEFAULT_MODEL",
		"LLM_UPSTREAM_BASE",
		"DASHBOARD_PORT",
		"MATTERMOST_BOT_TOKEN",
		"JCLAW_BOT_TOKEN",
		"LLM_UPSTREAM_KEY",
	}
	envValues := map[string]string{}
	for _, key := range envKeys {
		if value, ok := os.LookupEnv(key); ok {
			envValues[key] = sanitizeEnvValue(key, value)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"go_version":  runtime.Version(),
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"service":     "jclaw-admin",
		"settings_db": strings.TrimSpace(s.config.DatabaseURL) != "",
		"env":         envValues,
	})
}

func (s *Service) handleSkillLabels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	if raw, handled, err := s.loadJSONSetting(r.Context(), skillLabelsSettingsKey); handled {
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"labels": mapFrom(raw["labels"])})
		return
	}
	file := strings.TrimSpace(s.config.SkillLabelsFile)
	if file == "" {
		file = filepath.Join(s.config.HarnessDir, "skills", "_shared", "skill-labels.json")
	}
	body, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"labels": map[string]any{}})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	labels := mapFrom(raw["labels"])
	writeJSON(w, http.StatusOK, map[string]any{"labels": labels})
}

func (s *Service) handleHolidays(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		holidays, _, err := s.loadHolidays()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"holidays": holidays,
			"stats":    holidayStats(holidays),
		})
	case http.MethodPost:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		startDate := strings.TrimSpace(firstNonEmpty(stringFromAny(body["start_date"]), stringFromAny(body["date"])))
		endDate := strings.TrimSpace(firstNonEmpty(stringFromAny(body["end_date"]), startDate))
		if len(startDate) >= len("2006-01-02") {
			startDate = startDate[:len("2006-01-02")]
		}
		if len(endDate) >= len("2006-01-02") {
			endDate = endDate[:len("2006-01-02")]
		}
		start, startErr := time.Parse("2006-01-02", startDate)
		end, endErr := time.Parse("2006-01-02", endDate)
		if startErr != nil || endErr != nil || end.Before(start) || end.Sub(start) > 366*24*time.Hour {
			writeJSON(w, http.StatusOK, map[string]any{"error": "date/start_date/end_date must be a valid range of at most 366 days"})
			return
		}
		country := strings.ToUpper(trimRunes(firstNonEmpty(stringFromAny(body["country"]), "CUSTOM"), 8))
		if country != "JP" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "country must be JP"})
			return
		}
		name := trimRunes(firstNonEmpty(stringFromAny(body["name"]), "自定义"), 80)
		status := normalizeHolidayStatus(stringFromAny(body["status"]), "approved")
		holidayType := strings.ToLower(strings.TrimSpace(firstNonEmpty(stringFromAny(body["holiday_type"]), "public")))
		if holidayType != "public" && holidayType != "company_special" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "holiday_type must be public or company_special"})
			return
		}
		now := time.Now().UTC().Format(time.RFC3339)
		holidays, raw, err := s.loadHolidays()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		entries := []map[string]any{}
		for date := start; !date.After(end); date = date.AddDate(0, 0, 1) {
			entry := map[string]any{
				"date":         date.Format("2006-01-02"),
				"country":      country,
				"name":         name,
				"source":       "manual",
				"status":       status,
				"holiday_type": holidayType,
				"added_at":     now,
			}
			holidays = upsertHoliday(holidays, entry)
			entries = append(entries, entry)
		}
		if err := s.saveHolidays(raw, holidays, "last_updated_at", now); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		result := map[string]any{"ok": true, "entries": entries, "created": len(entries)}
		if len(entries) == 1 {
			result["entry"] = entries[0]
		}
		writeJSON(w, http.StatusOK, result)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleHolidayCalendar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	holidays, _, err := s.loadHolidays()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, holidayCalendarDTO(holidays))
}

func (s *Service) handleHolidaysStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		holidays, raw, err := s.loadHolidays()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"stats":    holidayStats(holidays),
			"meta":     raw,
			"holidays": holidays,
		})
		return
	}
	if r.Method != http.MethodPut {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	updates := holidayStatusUpdates(body)
	if len(updates) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": 0})
		return
	}
	holidays, raw, err := s.loadHolidays()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	byKey := map[string]map[string]any{}
	for _, holiday := range holidays {
		byKey[holidayKey(holiday)] = holiday
	}
	now := time.Now().UTC().Format(time.RFC3339)
	changed := 0
	for _, update := range updates {
		holiday := byKey[update.Key]
		if holiday == nil || update.Status == "" {
			continue
		}
		holiday["status"] = update.Status
		holiday["updated_at"] = now
		changed++
	}
	sortHolidays(holidays)
	if err := s.saveHolidays(raw, holidays, "last_updated_at", now); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": changed})
}

func (s *Service) handleHolidaysNested(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	encoded := strings.TrimPrefix(r.URL.Path, "/api/holidays/")
	if encoded == "" || strings.Contains(strings.Trim(encoded, "/"), "/") {
		http.NotFound(w, r)
		return
	}
	decoded, err := url.PathUnescape(encoded)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid holiday key"})
		return
	}
	holidays, raw, err := s.loadHolidays()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	next := make([]map[string]any, 0, len(holidays))
	for _, holiday := range holidays {
		if holidayKey(holiday) != decoded {
			next = append(next, holiday)
		}
	}
	if len(next) == len(holidays) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "not found"})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if err := s.saveHolidays(raw, next, "last_updated_at", now); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": decoded})
}

func (s *Service) handleHolidaysSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	year := intFromAny(body["year"])
	if year <= 0 {
		year = time.Now().Year()
	}
	countries := holidayCountries(body["countries"])

	syncStatus := "approved"
	if truthy(stringFromAny(body["review"])) {
		syncStatus = "pending"
	}
	pulled := []map[string]any{}
	errorsOut := []string{}
	syncedCountries := []string{}
	client := &http.Client{Timeout: 15 * time.Second}
	for _, country := range countries {
		items, err := fetchPublicHolidays(r.Context(), client, year, country)
		if err != nil {
			errorsOut = append(errorsOut, country+": "+err.Error())
			continue
		}
		pulled = append(pulled, items...)
		syncedCountries = append(syncedCountries, country)
	}
	holidays, raw, err := s.loadHolidays()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	holidays, added, updated, removed := reconcileSyncedHolidays(holidays, pulled, year, syncedCountries, syncStatus, now)
	sortHolidays(holidays)
	if err := s.saveHolidays(raw, holidays, "last_synced_at", now); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"year":             year,
		"countries":        countries,
		"synced_countries": syncedCountries,
		"pulled":           len(pulled),
		"added":            len(added),
		"updated":          updated,
		"removed_stale":    removed,
		"sync_status":      syncStatus,
		"errors":           errorsOut,
		"added_preview":    sliceHolidayPreview(added, 20),
	})
}

func reconcileSyncedHolidays(holidays, pulled []map[string]any, year int, countries []string, newStatus, now string) ([]map[string]any, []map[string]any, int, int) {
	scope := map[string]bool{}
	for _, country := range countries {
		scope[strings.ToUpper(country)] = true
	}
	pulledByKey := map[string]map[string]any{}
	for _, item := range pulled {
		pulledByKey[holidayKey(item)] = item
	}
	kept := make([]map[string]any, 0, len(holidays)+len(pulled))
	existing := map[string]map[string]any{}
	removed := 0
	for _, holiday := range holidays {
		date := strings.TrimSpace(stringFromAny(holiday["date"]))
		country := strings.ToUpper(strings.TrimSpace(stringFromAny(holiday["country"])))
		key := holidayKey(holiday)
		inScope := strings.HasPrefix(date, fmt.Sprintf("%04d-", year)) && scope[country]
		if inScope && isSyncedHolidaySource(strings.TrimSpace(stringFromAny(holiday["source"]))) {
			if _, ok := pulledByKey[key]; !ok {
				removed++
				continue
			}
		}
		kept = append(kept, holiday)
		existing[key] = holiday
	}
	added := []map[string]any{}
	updated := 0
	for key, item := range pulledByKey {
		if current, ok := existing[key]; ok {
			if !isSyncedHolidaySource(strings.TrimSpace(stringFromAny(current["source"]))) {
				continue
			}
			status := normalizeHolidayStatus(stringFromAny(current["status"]), newStatus)
			for field, value := range item {
				current[field] = value
			}
			current["status"] = status
			current["updated_at"] = now
			updated++
			continue
		}
		item["status"] = newStatus
		item["added_at"] = now
		kept = append(kept, item)
		added = append(added, item)
	}
	return kept, added, updated, removed
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func readJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return nil, false
	}
	if body == nil {
		body = map[string]any{}
	}
	return body, true
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}

func boolEnv(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	switch strings.ToLower(value) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func intEnv(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func sanitizeEnvValue(key string, value string) string {
	upper := strings.ToUpper(key)
	if strings.Contains(upper, "TOKEN") || strings.Contains(upper, "KEY") || strings.Contains(upper, "SECRET") {
		return maskSecret(value)
	}
	return value
}

func (s *Service) loadHolidays() ([]map[string]any, map[string]any, error) {
	if holidays, raw, handled, err := s.loadHolidaysFromDB(context.Background()); handled {
		return holidays, raw, err
	}
	file := strings.TrimSpace(s.config.HolidaysFile)
	if file == "" {
		file = filepath.Join(s.config.HarnessDir, "data", "holidays.json")
	}
	body, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return []map[string]any{}, map[string]any{}, nil
		}
		return nil, nil, err
	}
	raw := map[string]any{}
	holidays := []map[string]any{}
	var arrayRaw []any
	if err := json.Unmarshal(body, &arrayRaw); err == nil && arrayRaw != nil {
		for _, item := range arrayRaw {
			date := strings.TrimSpace(stringFromAny(item))
			if date == "" {
				continue
			}
			holidays = append(holidays, map[string]any{
				"date":     date,
				"name":     "",
				"country":  "",
				"status":   "approved",
				"source":   "legacy",
				"added_at": nil,
			})
		}
		sortHolidays(holidays)
		return holidays, raw, nil
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, nil, err
	}
	for _, item := range anySlice(raw["holidays"]) {
		holiday := mapFrom(item)
		if date := strings.TrimSpace(stringFromAny(holiday["date"])); date != "" {
			holiday["date"] = date
			holiday["status"] = normalizeHolidayStatus(stringFromAny(holiday["status"]), "approved")
			holidays = append(holidays, holiday)
		}
	}
	sortHolidays(holidays)
	return holidays, raw, nil
}

func (s *Service) saveHolidays(raw map[string]any, holidays []map[string]any, timestampKey string, timestamp string) error {
	if s.db != nil {
		return s.saveHolidaysToDB(context.Background(), raw, holidays, timestampKey, timestamp)
	}
	file := strings.TrimSpace(s.config.HolidaysFile)
	if file == "" {
		file = filepath.Join(s.config.HarnessDir, "data", "holidays.json")
	}
	if raw == nil {
		raw = map[string]any{}
	}
	sortHolidays(holidays)
	raw["holidays"] = holidays
	if timestampKey != "" {
		raw[timestampKey] = timestamp
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	body, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	return os.WriteFile(file, body, 0o600)
}

func stringSliceFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := strings.TrimSpace(stringFromAny(item)); text != "" {
				out = append(out, text)
			}
		}
		return out
	case nil:
		return []string{}
	default:
		text := strings.TrimSpace(stringFromAny(typed))
		if text == "" {
			return []string{}
		}
		return []string{text}
	}
}

func anySlice(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func validHolidayDate(value string) bool {
	if len(value) != len("2006-01-02") {
		return false
	}
	_, err := time.Parse("2006-01-02", value)
	return err == nil
}

func normalizeHolidayStatus(value string, fallback string) string {
	status := strings.ToLower(strings.TrimSpace(value))
	switch status {
	case "approved", "pending", "rejected":
		return status
	default:
		return fallback
	}
}

func holidayKey(holiday map[string]any) string {
	return strings.TrimSpace(stringFromAny(holiday["date"])) + "|" + strings.TrimSpace(stringFromAny(holiday["country"]))
}

func sortHolidays(holidays []map[string]any) {
	sort.Slice(holidays, func(i, j int) bool {
		return strings.TrimSpace(stringFromAny(holidays[i]["date"])) < strings.TrimSpace(stringFromAny(holidays[j]["date"]))
	})
}

func upsertHoliday(holidays []map[string]any, entry map[string]any) []map[string]any {
	key := holidayKey(entry)
	for i, holiday := range holidays {
		if holidayKey(holiday) == key {
			next := cloneMap(holiday)
			for k, v := range entry {
				next[k] = v
			}
			holidays[i] = next
			sortHolidays(holidays)
			return holidays
		}
	}
	holidays = append(holidays, entry)
	sortHolidays(holidays)
	return holidays
}

type holidayStatusUpdate struct {
	Key    string
	Status string
}

func holidayStatusUpdates(body map[string]any) []holidayStatusUpdate {
	updates := []holidayStatusUpdate{}
	for _, item := range anySlice(body["updates"]) {
		update := mapFrom(item)
		key := strings.TrimSpace(stringFromAny(update["key"]))
		if key == "" && stringFromAny(update["date"]) != "" {
			key = strings.TrimSpace(stringFromAny(update["date"])) + "|" + strings.TrimSpace(stringFromAny(update["country"]))
		}
		status := normalizeHolidayStatus(stringFromAny(update["status"]), "")
		if key != "" && status != "" {
			updates = append(updates, holidayStatusUpdate{Key: key, Status: status})
		}
	}
	for _, key := range stringSliceFromAny(body["approve"]) {
		if key = strings.TrimSpace(key); key != "" {
			updates = append(updates, holidayStatusUpdate{Key: key, Status: "approved"})
		}
	}
	for _, key := range stringSliceFromAny(body["reject"]) {
		if key = strings.TrimSpace(key); key != "" {
			updates = append(updates, holidayStatusUpdate{Key: key, Status: "rejected"})
		}
	}
	return updates
}

func holidayStats(holidays []map[string]any) map[string]any {
	return holidayStatsAt(holidays, time.Now())
}

func holidayStatsAt(holidays []map[string]any, now time.Time) map[string]any {
	today := now.In(jstLocation()).Format("2006-01-02")
	stats := map[string]any{
		"total":             len(holidays),
		"approved":          0,
		"pending":           0,
		"rejected":          0,
		"upcoming_approved": 0,
	}
	for _, holiday := range holidays {
		status := normalizeHolidayStatus(stringFromAny(holiday["status"]), "approved")
		stats[status] = intFromAny(stats[status]) + 1
		if status == "approved" && strings.TrimSpace(stringFromAny(holiday["date"])) >= today {
			stats["upcoming_approved"] = intFromAny(stats["upcoming_approved"]) + 1
		}
	}
	return stats
}

func holidayCalendarDTO(holidays []map[string]any) holidayListResponse {
	items := make([]holidayReadItem, 0, len(holidays))
	for _, holiday := range holidays {
		if normalizeHolidayStatus(stringFromAny(holiday["status"]), "") != "approved" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(stringFromAny(holiday["holiday_type"])), "makeup_workday") {
			continue
		}
		date := strings.TrimSpace(stringFromAny(holiday["date"]))
		if !validHolidayDate(date) {
			continue
		}
		items = append(items, holidayReadItem{
			Date:    date,
			Country: strings.ToUpper(strings.TrimSpace(stringFromAny(holiday["country"]))),
			Name:    trimRunes(strings.TrimSpace(stringFromAny(holiday["name"])), 80),
			Status:  "approved",
		})
	}
	approved := len(items)
	upcoming := 0
	today := time.Now().UTC().Format("2006-01-02")
	for _, item := range items {
		if item.Date >= today {
			upcoming++
		}
	}
	return holidayListResponse{
		Holidays: items,
		Stats: holidayReadStats{
			Total: approved, Approved: approved, UpcomingApproved: upcoming,
		},
	}
}

func holidayCountries(value any) []string {
	raw := stringSliceFromAny(value)
	if len(raw) == 0 {
		raw = []string{"JP"}
	}
	seen := map[string]struct{}{}
	out := []string{}
	for _, item := range raw {
		country := strings.ToUpper(trimRunes(strings.TrimSpace(item), 2))
		if country != "JP" {
			continue
		}
		if _, ok := seen[country]; ok {
			continue
		}
		seen[country] = struct{}{}
		out = append(out, country)
	}
	if len(out) == 0 {
		return []string{"JP"}
	}
	return out
}

func fetchPublicHolidays(ctx context.Context, client *http.Client, year int, country string) ([]map[string]any, error) {
	if country == "JP" {
		return fetchOfficialJapanCalendar(ctx, client, year)
	}
	return nil, fmt.Errorf("unsupported holiday country: %s", country)
}

func sliceHolidayPreview(values []map[string]any, limit int) []map[string]any {
	if limit <= 0 || len(values) <= limit {
		return values
	}
	return values[:limit]
}

func trimRunes(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func intFromAny(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		i, _ := strconv.Atoi(typed.String())
		return i
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(typed))
		return i
	default:
		return 0
	}
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case nil:
		return ""
	default:
		return strings.Trim(strings.TrimSpace(toJSON(typed)), `"`)
	}
}
