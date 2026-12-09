package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgscope"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

type Config struct {
	WorkbenchGoalsURL   string
	WorkbenchTokenFile  string
	WorkbenchDepartment string

	WorkbenchWorkItemsURL string

	WorkbenchAcceptancesURL string

	WorkbenchFactsURL string

	WorkbenchGoalFactsURL    string
	Addr                     string
	Environment              string
	SessionSecret            string
	PushDevicesFile          string
	PushHistoryFile          string
	TasksFile                string
	LegacyTasksFile          string
	TaskCommentsFile         string
	TaskAttachmentsDir       string
	RemindersFile            string
	PreferencesFile          string
	MobileBundlesFile        string
	PendingIntakesFile       string
	SettingsFile             string
	NotificationsFile        string
	TaskDedupWindow          time.Duration
	TaskActionSecret         string
	SummaryTasksEnabled      bool
	PushDispatchToken        string
	ResourceURL              string
	PeopleURL                string
	EventsURL                string
	MattermostAPIURL         string
	MattermostBotToken       string
	MattermostBotUserID      string
	ProjectChannelID         string
	FeedPushEnabled          bool
	BackgroundEnabled        bool
	BackgroundInterval       time.Duration
	SlotReminderEnabled      bool
	SlotLeadTime             time.Duration
	SlotNagInterval          time.Duration
	PlanMaxRollovers         int
	PlanChainCapRatio        float64
	SlotPostEndInterval      time.Duration
	SlotPostEndWindow        time.Duration
	DailyPlannerEnabled      bool
	DailyPlannerInterval     time.Duration
	ReplannerEnabled         bool
	ReplannerInterval        time.Duration
	DigestEnabled            bool
	NotificationPolicyMode   string
	NotificationMergeWindow  time.Duration
	NotificationHourlyLimit  int
	NotificationDailyLimit   int
	NotificationIntentMaxAge time.Duration
	ChaserEscalateAfter      int
	ReplannerSkipWeekend     bool
	ChaserStaleAfter         time.Duration
	ChaserDueSoon            time.Duration
	ChaserCooldown           time.Duration
	VoiceEscalateEnabled     bool
	VoiceEscalateAfter       time.Duration
	VoiceMaxCalls            int
	VoiceCallCooldown        time.Duration
	VoiceQuietStart          string
	VoiceQuietEnd            string
	CallServiceURL           string
	VoiceDispatchToken       string
	InternalEventToken       string
	VoiceEscalateAllowlist   string
	TaskVoiceEnabled         bool
	DueSoonCallEnabled       bool
	VoiceSchedulerInterval   time.Duration
	DueSoonCallBefore        time.Duration
	DueSoonRetryBefore       time.Duration
	VoiceCoalesceWindow      time.Duration
	VAPIDPublicKey           string
	VAPIDPrivateKey          string
	VAPIDKeysFile            string
	VAPIDSubject             string
	HarnessDir               string
	DesktopReleaseFile       string
	APNSKeyPath              string
	APNSKeyID                string
	APNSTeamID               string
	APNSBundleID             string
	APNSVoIPTopic            string
	APNSProduction           bool
	FCMServiceJSON           string
	FCMServiceJSONPath       string
	FCMProjectID             string
	FCMTokenURL              string
	FCMEndpoint              string
	DatabaseDriver           string
	DatabaseURL              string
}

type Service struct {
	planWeekListFlight singleflight.Group

	planWeekCache planWeekResponseCache

	pageFastOverride *etagjson.VersionCache

	workbenchSnapshots workbenchDailySnapshots

	workbenchHTTPClient *http.Client

	workbenchAcceptances workbenchAcceptanceCache

	workbenchReviewNotifiedAt time.Time

	workbenchDirectoryNotifiedAt time.Time
	config                       Config
	push                         PushDeviceStore
	tasks                        TaskStore
	taskComments                 TaskCommentStore
	notifications                WorkerNotificationStore
	pushHistory                  PushHistoryStore
	pendingIntakes               PendingIntakeStore
	recurringTasks               RecurringTaskStore
	mobileBundles                MobileBundleStore
	remind                       ReminderStore
	prefs                        NotificationPreferenceStore
	feed                         *SQLNotificationFeedStore
	pushIntents                  *SQLPushIntentStore
	voiceReminders               TaskVoiceReminderStore
	adminLookup                  func(context.Context) ([]string, error)
	db                           *sql.DB

	boundary         *orgboundary.Resolver
	backgroundOnce   sync.Once
	dailyPlannerMu   sync.Mutex
	dailyPlannerLast time.Time
	replannerMu      sync.Mutex
	replannerLast    time.Time
	apnsJWTMu        sync.Mutex
	apnsJWTCache     string
	apnsJWTAt        time.Time

	pushTokenSender func(context.Context, PushTokenRecord, PushPayload) error

	snapMu sync.Mutex

	taskAudience taskAudienceDirectory
	snap         taskSnapshotState

	legacyTaskListCache legacyTaskListResponseCache
}

func ConfigFromEnv() Config {
	dbConfig := database.ConfigFromEnv()
	return Config{
		WorkbenchGoalsURL:       strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_GOALS_URL")),
		WorkbenchTokenFile:      strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_TOKEN_FILE")),
		WorkbenchDepartment:     strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_DEPARTMENT")),
		WorkbenchWorkItemsURL:   strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_WORK_ITEMS_URL")),
		WorkbenchAcceptancesURL: strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_ACCEPTANCES_URL")),
		WorkbenchFactsURL:       strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_FACTS_URL")),
		WorkbenchGoalFactsURL:   strings.TrimSpace(os.Getenv("JCLAW_WORKBENCH_GOAL_FACTS_URL")),
		Addr:                    env("JCLAW_WORKER_ADDR", ":3461"),

		Environment:         firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development"),
		SessionSecret:       firstEnv("JCLAW_WORKER_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		PushDevicesFile:     env("JCLAW_WORKER_PUSH_DEVICES_FILE", filepath.Join("data", "push-devices.json")),
		PushHistoryFile:     env("JCLAW_WORKER_PUSH_HISTORY_FILE", filepath.Join("data", "push-history.jsonl")),
		TasksFile:           env("JCLAW_WORKER_TASKS_FILE", filepath.Join("data", "tasks.json")),
		LegacyTasksFile:     firstEnv("JCLAW_WORKER_TASKS_JSONL_FILE", "JCLAW_TASKS_FILE"),
		TaskCommentsFile:    env("JCLAW_WORKER_TASK_COMMENTS_FILE", filepath.Join("data", "task-comments.jsonl")),
		TaskAttachmentsDir:  firstEnv("JCLAW_WORKER_TASK_ATTACHMENTS_DIR", "JCLAW_TASK_ATTACHMENTS_DIR"),
		RemindersFile:       env("JCLAW_WORKER_REMINDERS_FILE", filepath.Join("data", "reminders.json")),
		PreferencesFile:     env("JCLAW_WORKER_NOTIFICATION_PREFERENCES_FILE", filepath.Join("data", "notification-preferences.json")),
		MobileBundlesFile:   env("JCLAW_MOBILE_BUNDLES_FILE", filepath.Join("data", "m-bundles.json")),
		PendingIntakesFile:  firstEnv("JCLAW_WORKER_PENDING_INTAKES_FILE", "JCLAW_PENDING_INTAKES_FILE"),
		SettingsFile:        firstEnv("JCLAW_WORKER_SETTINGS_FILE", "JCLAW_SETTINGS_FILE"),
		NotificationsFile:   firstEnv("JCLAW_WORKER_NOTIFICATIONS_FILE", "JCLAW_NOTIFICATIONS_FILE"),
		TaskDedupWindow:     durationEnvMS("JCLAW_TASK_DEDUP_WINDOW_MS", 120000),
		TaskActionSecret:    firstEnv("JCLAW_TASK_ACTION_SECRET", "JCLAW_BOT_TOKEN", "MATTERMOST_BOT_TOKEN", "CHAT_TOKEN"),
		SummaryTasksEnabled: boolEnv("JCLAW_CALL_SUMMARY_TASKS_ENABLED", false),
		PushDispatchToken:   firstEnv("JCLAW_PUSH_DISPATCH_TOKEN", "JCLAW_TASK_ACTION_SECRET", "CHAT_TOKEN"),
		ResourceURL:         firstNonEmpty(firstEnv("JCLAW_RESOURCE_URL", "RESOURCE_URL"), "http://127.0.0.1:3462"),
		PeopleURL:           firstNonEmpty(firstEnv("JCLAW_PEOPLE_URL", "PEOPLE_URL"), "http://127.0.0.1:3465"),
		EventsURL:           firstNonEmpty(firstEnv("JCLAW_WORKER_EVENTS_URL", "JCLAW_EVENTS_URL", "JCLAW_EVENTS_URL"), "http://127.0.0.1:3464"),
		MattermostAPIURL:    firstEnv("JCLAW_WORKER_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "JCLAW_CHAT_MATTERMOST_API_URL"),
		MattermostBotToken:  firstEnv("JCLAW_WORKER_MATTERMOST_BOT_TOKEN", "MATTERMOST_BOT_TOKEN", "JCLAW_BOT_TOKEN", "MM_TOKEN"),
		MattermostBotUserID: firstEnv("JCLAW_WORKER_MATTERMOST_BOT_USER_ID", "JCLAW_BOT_USER_ID", "MATTERMOST_BOT_USER_ID"),
		ProjectChannelID:    firstEnv("JCLAW_WORKER_CHANNEL_PROJECTS", "JCLAW_CHANNEL_PROJECTS"),
		FeedPushEnabled:     boolEnv("JCLAW_WORKER_FEED_PUSH_ENABLED", true),
		BackgroundEnabled:   boolEnv("JCLAW_WORKER_BACKGROUND_ENABLED", true),
		BackgroundInterval:  durationEnvMS("JCLAW_WORKER_BACKGROUND_INTERVAL_MS", 60000),
		SlotReminderEnabled: boolEnv("JCLAW_WORKER_SLOT_REMINDER_ENABLED", true),
		SlotLeadTime:        durationEnvMS("JCLAW_WORKER_SLOT_LEAD_MS", 10*60*1000),
		PlanMaxRollovers:    intEnv("JCLAW_WORKER_PLAN_MAX_ROLLOVERS", 1),
		PlanChainCapRatio:   floatEnv("JCLAW_WORKER_PLAN_CHAIN_CAP_RATIO", 1.0),
		SlotNagInterval:     durationEnvMS("JCLAW_WORKER_SLOT_NAG_INTERVAL_MS", 30*60*1000),
		SlotPostEndInterval: durationEnvMS("JCLAW_WORKER_SLOT_POST_END_INTERVAL_MS", 60*60*1000),
		SlotPostEndWindow:   durationEnvMS("JCLAW_WORKER_SLOT_POST_END_WINDOW_MS", 60*60*1000),

		DailyPlannerEnabled:      boolEnv("JCLAW_WORKER_DAILY_PLANNER_ENABLED", false),
		DailyPlannerInterval:     durationEnvMS("JCLAW_WORKER_DAILY_PLANNER_INTERVAL_MS", 5*60*1000),
		ReplannerEnabled:         boolEnv("JCLAW_WORKER_REPLANNER_ENABLED", true),
		DigestEnabled:            boolEnv("JCLAW_WORKER_DIGEST_ENABLED", true),
		NotificationPolicyMode:   strings.ToLower(strings.TrimSpace(env("JCLAW_WORKER_NOTIFICATION_POLICY_MODE", pushPolicyShadow))),
		NotificationMergeWindow:  durationEnvMS("JCLAW_WORKER_NOTIFICATION_MERGE_WINDOW_MS", 30*60*1000),
		NotificationHourlyLimit:  intEnv("JCLAW_WORKER_NOTIFICATION_HOURLY_LIMIT", 2),
		NotificationDailyLimit:   intEnv("JCLAW_WORKER_NOTIFICATION_DAILY_LIMIT", 4),
		NotificationIntentMaxAge: durationEnvMS("JCLAW_WORKER_NOTIFICATION_INTENT_MAX_AGE_MS", 26*60*60*1000),
		ChaserEscalateAfter:      intEnv("JCLAW_WORKER_CHASER_ESCALATE_AFTER", 3),
		ReplannerInterval:        durationEnvMS("JCLAW_WORKER_REPLANNER_INTERVAL_MS", 120*60*1000),
		ReplannerSkipWeekend:     boolEnv("JCLAW_WORKER_REPLANNER_SKIP_WEEKEND", true),
		ChaserStaleAfter:         durationEnvMS("JCLAW_WORKER_CHASER_STALE_AFTER_MS", 24*60*60*1000),
		ChaserDueSoon:            durationEnvMS("JCLAW_WORKER_CHASER_DUE_SOON_MS", 10*60*1000),
		ChaserCooldown:           durationEnvMS("JCLAW_WORKER_CHASER_COOLDOWN_MS", 24*60*60*1000),

		VoiceEscalateEnabled: boolEnv("JCLAW_WORKER_VOICE_ESCALATE_ENABLED", false),
		VoiceEscalateAfter:   durationEnvMS("JCLAW_WORKER_VOICE_ESCALATE_AFTER_MS", 10*60*1000),
		VoiceMaxCalls:        intEnv("JCLAW_WORKER_VOICE_MAX_CALLS", 2),
		VoiceCallCooldown:    durationEnvMS("JCLAW_WORKER_VOICE_CALL_COOLDOWN_MS", 10*60*1000),

		VoiceQuietStart: env("JCLAW_WORKER_VOICE_QUIET_START", "22:00"),
		VoiceQuietEnd:   env("JCLAW_WORKER_VOICE_QUIET_END", "10:00"),
		CallServiceURL:  firstNonEmpty(firstEnv("JCLAW_CALL_URL", "CALL_URL"), "http://127.0.0.1:3460"),
		VoiceDispatchToken: firstEnv(
			"JCLAW_VOICE_DISPATCH_TOKEN",
			"JCLAW_INTERNAL_EVENT_TOKEN",
			"JCLAW_CALLS_BRIDGE_SHARED_TOKEN",
			"CALLS_BRIDGE_SHARED_TOKEN",
			"JCLAW_PUSH_DISPATCH_TOKEN",
			"JCLAW_CALL_PUSH_DISPATCH_TOKEN",
			"CHAT_TOKEN",
			"JCLAW_INTERNAL_TOKEN",
			"JCLAW_TASK_ACTION_SECRET",
		),

		InternalEventToken: firstEnv("JCLAW_INTERNAL_EVENT_TOKEN", "JCLAW_INTERNAL_TOKEN", "CHAT_TOKEN"),

		VoiceEscalateAllowlist: env("JCLAW_WORKER_VOICE_ESCALATE_ALLOWLIST", ""),
		TaskVoiceEnabled:       boolEnv("JCLAW_WORKER_TASK_VOICE_REMINDERS_ENABLED", false),
		DueSoonCallEnabled:     boolEnv("JCLAW_WORKER_DUE_SOON_CALL_ENABLED", false),
		VoiceSchedulerInterval: durationEnvMS("JCLAW_WORKER_BOSS_CALL_SCAN_INTERVAL_MS", 10*1000),
		DueSoonCallBefore:      durationEnvMS("JCLAW_WORKER_DUE_SOON_CALL_BEFORE_MS", 5*60*1000),
		DueSoonRetryBefore:     durationEnvMS("JCLAW_WORKER_DUE_SOON_CALL_RETRY_BEFORE_MS", 3*60*1000),
		VoiceCoalesceWindow:    durationEnvMS("JCLAW_WORKER_VOICE_COALESCE_WINDOW_MS", 30*60*1000),
		VAPIDPublicKey:         firstEnv("JCLAW_WORKER_VAPID_PUBLIC", "JCLAW_VAPID_PUBLIC"),
		VAPIDPrivateKey:        firstEnv("JCLAW_WORKER_VAPID_PRIVATE", "JCLAW_VAPID_PRIVATE"),
		VAPIDKeysFile:          firstEnv("JCLAW_WORKER_VAPID_KEYS_FILE", "JCLAW_VAPID_KEYS_FILE"),
		VAPIDSubject:           firstNonEmpty(firstEnv("JCLAW_VAPID_SUBJECT", "JCLAW_WORKER_VAPID_SUBJECT"), "mailto:admin@jclaw.local"),
		HarnessDir:             env("JCLAW_WORKER_HARNESS_DIR", env("JCLAW_HARNESS_DIR", filepath.Join("apps", "harness"))),
		DesktopReleaseFile:     firstEnv("JCLAW_DESKTOP_RELEASE_FILE", "JCLAW_WORKER_DESKTOP_RELEASE_FILE"),
		APNSKeyPath:            firstEnv("APNS_KEY_PATH", "JCLAW_APNS_KEY_PATH"),
		APNSKeyID:              firstEnv("APNS_KEY_ID", "JCLAW_APNS_KEY_ID"),
		APNSTeamID:             firstEnv("APNS_TEAM_ID", "JCLAW_APNS_TEAM_ID"),
		APNSBundleID:           firstNonEmpty(firstEnv("APNS_BUNDLE_ID", "JCLAW_APNS_BUNDLE_ID"), "com.example.jclaw"),
		APNSVoIPTopic:          firstEnv("APNS_VOIP_TOPIC", "JCLAW_APNS_VOIP_TOPIC"),
		APNSProduction:         boolEnv("APNS_PRODUCTION", false),
		FCMServiceJSON:         firstEnv("JCLAW_FCM_SERVICE_ACCOUNT_JSON", "FCM_SERVICE_ACCOUNT_JSON"),
		FCMServiceJSONPath:     firstEnv("JCLAW_FCM_SERVICE_ACCOUNT_JSON_PATH", "JCLAW_FCM_SERVICE_ACCOUNT_PATH", "FCM_SERVICE_ACCOUNT_JSON_PATH"),
		FCMProjectID:           firstEnv("JCLAW_FCM_PROJECT_ID", "FCM_PROJECT_ID", "GOOGLE_CLOUD_PROJECT"),
		FCMTokenURL:            env("JCLAW_FCM_TOKEN_URL", "https://oauth2.googleapis.com/token"),
		FCMEndpoint:            env("JCLAW_FCM_ENDPOINT", "https://fcm.googleapis.com"),
		DatabaseDriver:         dbConfig.Driver,
		DatabaseURL:            dbConfig.URL,
	}
}

func New(config Config) (*Service, error) {
	if config.DesktopReleaseFile == "" && strings.TrimSpace(config.HarnessDir) != "" {
		config.DesktopReleaseFile = filepath.Join(config.HarnessDir, "data", "desktop-release.json")
	}
	if config.PendingIntakesFile == "" && strings.TrimSpace(config.HarnessDir) != "" {
		config.PendingIntakesFile = filepath.Join(config.HarnessDir, "data", "pending-intakes.json")
	}
	if config.SettingsFile == "" && strings.TrimSpace(config.HarnessDir) != "" {
		config.SettingsFile = filepath.Join(config.HarnessDir, "data", "settings.json")
	}
	if config.NotificationsFile == "" && strings.TrimSpace(config.HarnessDir) != "" {
		config.NotificationsFile = filepath.Join(config.HarnessDir, "data", "notifications.jsonl")
	}
	if config.TaskAttachmentsDir == "" {
		if strings.TrimSpace(config.HarnessDir) != "" {
			config.TaskAttachmentsDir = filepath.Join(config.HarnessDir, "data", "task-attachments")
		} else {
			config.TaskAttachmentsDir = filepath.Join("data", "task-attachments")
		}
	}
	if config.TaskDedupWindow <= 0 {
		config.TaskDedupWindow = 120 * time.Second
	}
	if config.ResourceURL == "" {
		config.ResourceURL = "http://127.0.0.1:3462"
	}
	if config.PeopleURL == "" {
		config.PeopleURL = "http://127.0.0.1:3465"
	}
	if config.SlotLeadTime < 0 {
		config.SlotLeadTime = 0
	}
	if config.SlotNagInterval <= 0 {
		config.SlotNagInterval = 30 * time.Minute
	}
	if config.SlotPostEndInterval <= 0 {
		config.SlotPostEndInterval = time.Hour
	}
	if config.SlotPostEndWindow <= 0 {
		config.SlotPostEndWindow = time.Hour
	}
	if config.ReplannerInterval <= 0 {
		config.ReplannerInterval = 2 * time.Hour
	}
	if config.NotificationMergeWindow <= 0 {
		config.NotificationMergeWindow = 30 * time.Minute
	}
	if config.NotificationHourlyLimit <= 0 {
		config.NotificationHourlyLimit = 2
	}
	if config.NotificationDailyLimit <= 0 {
		config.NotificationDailyLimit = 4
	}
	if config.NotificationIntentMaxAge <= 0 {
		config.NotificationIntentMaxAge = 26 * time.Hour
	}
	if strings.TrimSpace(config.NotificationPolicyMode) == "" {
		config.NotificationPolicyMode = pushPolicyShadow
	}
	switch config.NotificationPolicyMode {
	case pushPolicyLegacy, pushPolicyShadow, pushPolicyEnforce:
	default:
		return nil, fmt.Errorf("JCLAW_WORKER_NOTIFICATION_POLICY_MODE must be legacy, shadow, or enforce")
	}
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	var err error
	var db *sql.DB
	var push PushDeviceStore
	var tasks TaskStore
	var taskComments TaskCommentStore
	var notifications WorkerNotificationStore
	var pushHistory PushHistoryStore
	var pendingIntakes PendingIntakeStore
	var recurringTasks RecurringTaskStore
	var mobileBundles MobileBundleStore
	var remind ReminderStore
	var prefs NotificationPreferenceStore
	var feed *SQLNotificationFeedStore
	var voiceReminders TaskVoiceReminderStore
	var pushIntents *SQLPushIntentStore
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
		push = NewSQLPushDeviceStore(db)
		tasks = NewSQLTaskStore(db)
		taskComments = NewSQLTaskCommentStore(db)
		notifications = NewSQLWorkerNotificationStore(db)
		pushHistory = NewSQLPushHistoryStore(db)
		pendingIntakes = NewSQLPendingIntakeStore(db)
		recurringTasks = NewSQLRecurringTaskStore(db)
		mobileBundles = NewSQLMobileBundleStore(db)
		remind = NewSQLReminderStore(db)
		prefs = NewSQLNotificationPreferenceStore(db)
		feed = NewSQLNotificationFeedStore(db)
		voiceReminders = newSQLTaskVoiceReminderStore(db)
		pushIntents = NewSQLPushIntentStore(db)
	} else {
		push = NewFilePushDeviceStore(config.PushDevicesFile)
		tasks = NewFileTaskStore(config.TasksFile)
		remind = NewFileReminderStore(config.RemindersFile)
		prefs = NewFileNotificationPreferenceStore(config.PreferencesFile)
		voiceReminders = newMemoryTaskVoiceReminderStore()
	}

	tasks = newGenerationTaskStore(tasks)
	svc := &Service{config: config, push: push, tasks: tasks, taskComments: taskComments, notifications: notifications, pushHistory: pushHistory, pendingIntakes: pendingIntakes, recurringTasks: recurringTasks, mobileBundles: mobileBundles, remind: remind, prefs: prefs, feed: feed, pushIntents: pushIntents, voiceReminders: voiceReminders, db: db, boundary: orgboundary.New(db)}
	svc.installRecurringIndexRefresher()
	return svc, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	workerAgentCatalog.Mount(mux)
	mux.HandleFunc("/api/agent-actions/openapi.json", s.handleAgentActionsOpenAPI)
	mux.HandleFunc("/api/agent-actions/tasks/assignable-people", s.handleAssignableTaskPeople)
	mux.HandleFunc("/api/agent-actions/tasks", s.handleAgentCreateTask)
	mux.HandleFunc("/api/agent-actions/department-progress", s.handleAgentDepartmentProgress)
	mux.HandleFunc("/api/worker/compat", s.handleCompat)
	mux.HandleFunc("/api/feedback", s.handleFeedback)
	mux.HandleFunc("/api/feedback/", s.handleFeedback)
	mux.HandleFunc("/api/internal/voice-call-result", s.handleVoiceCallResult)
	mux.HandleFunc("/api/internal/voice-context", s.handleVoiceContext)
	mux.HandleFunc("/api/tasks/intake", s.handleTaskIntakeCreate)
	mux.HandleFunc("/api/tasks/from-call-summary", s.handleTaskFromCallSummary)
	mux.HandleFunc("/api/tasks/from-call-action-item/self", s.handleMyTaskFromCallActionItem)
	mux.HandleFunc("/api/tasks/from-call-action-item/assign", s.handleAssignedTaskFromCallActionItem)
	mux.HandleFunc("/api/tasks/page", s.handleTasksPage)
	mux.HandleFunc("/api/tasks/stats", s.handleTaskStats)
	mux.HandleFunc("/api/tasks/comments", s.handleTaskCommentsBatch)
	mux.HandleFunc("/api/tasks", s.handleTasksRoot)
	mux.HandleFunc("/api/tasks/", s.handleTasksNested)
	mux.HandleFunc("/api/notifications/agent-read", s.handleAgentNotificationsRead)
	mux.HandleFunc("/api/agent/tasks", s.handleAgentTaskList)
	mux.HandleFunc("/api/agent/tasks/", s.handleAgentTaskDetail)
	mux.HandleFunc("/api/projects", s.webSessionOnly(s.handleProjects))
	mux.HandleFunc("/api/admin/daily-planner/run", s.handleDailyPlannerRun)
	mux.HandleFunc("/api/me/daily-plan", s.handleDailyPlan)
	mux.HandleFunc("/api/reminders", s.handleRemindersRoot)
	mux.HandleFunc("/api/reminders/", s.handleRemindersNested)

	mux.HandleFunc("/api/announcements", s.handleAnnouncementsRoot)
	mux.HandleFunc("/api/announcements/", s.handleAnnouncementsNested)
	mux.HandleFunc("/api/notifications", s.handleNotificationsRoot)
	mux.HandleFunc("/api/notifications/", s.handleNotificationsNested)

	mux.HandleFunc("/api/plan/items", s.handlePlanItemsRoot)
	mux.HandleFunc("/api/plan/workbench-goals", s.handleWorkbenchGoals)

	mux.HandleFunc("/api/plan/workbench-tasks", s.handleWorkbenchTasks)

	mux.HandleFunc("/api/plan/workbench-feedback", s.handleWorkbenchFeedback)

	mux.HandleFunc("/api/plan/workbench-candidates", s.handleWorkbenchCandidates)
	mux.HandleFunc("/api/plan/workbench-daily-id", s.handleWorkbenchDailyID)

	mux.HandleFunc("/api/plan/integrations/workbench/daily-work", s.handleWorkbenchDailyWork)
	mux.HandleFunc("/api/plan/items/", s.handlePlanItemsNested)
	mux.HandleFunc("/api/plan/week", s.handlePlanWeek)
	mux.HandleFunc("/api/plan/submit", s.handlePlanSubmit)
	mux.HandleFunc("/api/plan/review", s.handlePlanReview)
	mux.HandleFunc("/api/plan/insert", s.handlePlanInsert)
	mux.HandleFunc("/api/plan/reschedule", s.handlePlanReschedule)
	mux.HandleFunc("/api/plan/link-workbench", s.handlePlanLinkWorkbench)
	mux.HandleFunc("/api/plan/approve-week", s.handlePlanApproveWeek)
	mux.HandleFunc("/api/plan/retro", s.handlePlanRetro)
	mux.HandleFunc("/api/plan/suggest", s.handlePlanSuggest)
	mux.HandleFunc("/api/plan/settle-continue", s.handlePlanSettleContinue)
	mux.HandleFunc("/api/plan/workload", s.handlePlanWorkload)
	mux.HandleFunc("/api/plan/overrun", s.handlePlanOverrun)
	mux.HandleFunc("/api/plan/day-order", s.handlePlanDayOrder)
	mux.HandleFunc("/api/plan/parse-import", s.handlePlanParseImport)
	mux.HandleFunc("/api/plan/insert-batch", s.handlePlanInsertBatch)

	mux.HandleFunc("/api/plan/pool", s.handlePlanPool)
	mux.HandleFunc("/api/plan/pool/claim", s.handlePlanPoolClaim)
	mux.HandleFunc("/api/plan/pool/dispatch", s.handlePlanPoolDispatch)
	mux.HandleFunc("/api/notification-preferences", s.handleNotificationPreferences)
	mux.HandleFunc("/api/push/config", s.handlePushConfig)
	mux.HandleFunc("/api/push/subscribe", s.handlePushSubscribe)
	mux.HandleFunc("/api/push/unsubscribe", s.handlePushUnsubscribe)
	mux.HandleFunc("/api/push/register-apns", s.handlePushRegister)
	mux.HandleFunc("/api/push/register", s.handlePushRegister)
	mux.HandleFunc("/api/push/register-voip", s.handlePushRegisterVoIP)
	mux.HandleFunc("/api/push/dispatch", s.handlePushDispatch)
	mux.HandleFunc("/api/push/test", s.handlePushTest)
	mux.HandleFunc("/api/push/log", s.handlePushLog)
	mux.HandleFunc("/api/mattermost/task-decomposer/action", s.handleMattermostTaskDecomposerAction)
	mux.HandleFunc("/api/mattermost/task-status-action", s.handleMattermostTaskStatusAction)
	mux.HandleFunc("/api/mattermost/task-intake-action", s.handleMattermostTaskIntakeAction)
	mux.HandleFunc("/api/m-bundles/manifest", s.handleMobileBundleManifest)
	return mux
}

func (s *Service) handleTasksRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s.rejectLegacyDesktopTaskList(w, r) {
			return
		}
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}

		if cursor, incremental, err := parseTaskSyncParams(r.URL.Query()); incremental {
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			s.handleTasksIncremental(w, r, cursor)
			return
		}

		markLegacyTaskListDeprecated(w)
		tasks, snapSeq, err := s.legacyTaskSnapshotWithSeq()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		tasks, audienceMode, ok := s.legacyTaskListVisible(w, r, tasks)
		if !ok {
			return
		}
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		pool := strings.TrimSpace(r.URL.Query().Get("pool"))
		if pool != "" && !strings.EqualFold(pool, "available") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool must be available"})
			return
		}
		tasks = s.legacyTaskListFilter(r, tasks, status, pool)

		requestedLimit := intFromQuery(r, "limit", 500)
		limit, limitReduced := resolveLegacyTaskListLimit(requestedLimit)
		limitTruncated := limitReduced && len(tasks) > limit
		if len(tasks) > limit {
			tasks = tasks[:limit]
		}
		identity, _ := s.sessionIdentity(r)
		isAdmin := s.workerAdminLike(r)
		if tasks == nil {
			tasks = []map[string]any{}
		}
		taskIDs := make([]string, len(tasks))
		for i, task := range tasks {
			taskIDs[i] = stringFromAny(task["id"])
		}
		attention := s.attentionCountsForUser(identity.Username, tasks)
		notifyCounts := s.taskNotifyCounts(taskIDs)

		if limitReduced {
			markLegacyTaskListLimitHeaders(w, limitTruncated)
			logLegacyTaskLimitCapped(r.UserAgent(), identity.Username, requestedLimit, len(tasks), limitTruncated)
		}
		open := 0
		done := 0
		for _, task := range tasks {
			status := stringFromAny(task["status"])
			if workerTaskStatusDone(status) {
				done++
			} else if workerTaskStatusActive(status) {
				open++
			}

		}

		actionScope := s.newTaskAuthzScope(r, identity.Username)
		sanitized := make([]map[string]any, len(tasks))
		viewerActions := make([]any, len(tasks))
		for i, task := range tasks {
			sanitized[i] = actionScope.withViewerActions(applyTaskRatingVisibility(task, identity.Username, isAdmin))
			viewerActions[i] = sanitized[i]["viewer_actions"]
		}
		tasks = sanitized
		etagEnabled := boolEnv("JCLAW_WORKER_TASKS_ETAG", true)

		cacheKey, cacheVersion := "", ""
		if etagEnabled && snapSeq != 0 {
			cacheKey = legacyTaskListCacheKey(identity.Username, isAdmin, audienceMode, r.URL.RawQuery)
			cacheVersion = legacyTaskListVersion(snapSeq, taskIDs, viewerActions, notifyCounts, attention, limitReduced, limitTruncated)
			if entry, ok := s.legacyTaskListCache.get(cacheKey, cacheVersion, time.Now()); ok {
				etagjson.WriteEncoded(w, r, http.StatusOK, entry.body, entry.etag)
				return
			}
		}
		notifyCounts["_attention"] = attention.asMap()
		payload := map[string]any{
			"ok":               true,
			"total":            len(tasks),
			"count":            len(tasks),
			"open":             open,
			"done":             done,
			"tasks":            tasks,
			"notify_counts":    notifyCounts,
			"attention_counts": attention.asMap(),
			"attention_badge":  attention.Badge,
		}

		if limitReduced {
			payload["limit_max"] = maxLegacyTaskListLimit
			payload["limit_capped"] = limitTruncated
		}

		if etagEnabled {
			body, etag, err := etagjson.Encode(payload)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if cacheKey != "" {
				s.legacyTaskListCache.put(cacheKey, legacyTaskListCacheEntry{version: cacheVersion, body: body, etag: etag, at: time.Now()})
			}
			etagjson.WriteEncoded(w, r, http.StatusOK, body, etag)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	case http.MethodPost:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		identity, ok := s.sessionIdentity(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		created, deduped, err := s.createAuthorizedTask(r.Context(), identity, r, body, TaskCreateSource{
			Name: "jclaw-worker-go", Dedupe: true,
		}, nil)
		if err != nil {
			writeTaskCreateError(w, err)
			return
		}
		if !deduped {
			s.recordTaskAssigned(r.Context(), created)
		}

		if rec, ok := normalizeRepeatRuleFromBody(body); ok && rec != "" {
			s.upsertRecurringTemplate(RecurringTask{
				ID:            created.ID,
				Title:         created.Title,
				Description:   created.Description,
				Priority:      created.Priority,
				Assignees:     anyStrings(body["assignees"]),
				Creator:       created.Creator,
				Recurrence:    rec,
				DueAt:         created.DueAt,
				PlanKind:      stringFrom(body, "plan_kind"),
				EstimateHours: firstPositiveNumber(body["estimate_hours"], body["estimated_hours"]),
			}, workerLocalToday(time.Now()))
		}
		status := http.StatusCreated
		if deduped {
			status = http.StatusOK
		}
		writeJSON(w, status, map[string]any{"ok": true, "task": created, "deduped": deduped})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleTasksNested(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]

	if parts[0] == "recurring" {
		s.handleRecurringTasks(w, r, parts)
		return
	}

	if r.Method != http.MethodGet {
		var ok bool
		r, ok = s.webSessionRequest(w, r)
		if !ok {
			return
		}
	}

	if s.taskCrossCompanyForRequest(w, r, id) {
		return
	}
	if len(parts) == 2 && parts[1] == "comments" {
		s.handleTaskComments(w, r, id)
		return
	}
	if len(parts) == 2 && (parts[1] == "done" || parts[1] == "complete") {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		if parts[1] == "complete" {
			s.handleTaskComplete(w, r, id)
		} else {
			s.handleTaskDone(w, r, id)
		}
		return
	}
	if len(parts) == 2 && s.handleAgentTaskFlow(w, r, id, parts[1]) {
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "agent-delete":
			s.handleAgentTaskAction(w, r, id, "delete")
			return
		case "agent-edit":
			s.handleAgentTaskAction(w, r, id, "edit")
			return
		case "agent-comment":
			s.handleAgentTaskAction(w, r, id, "comment")
			return
		case "agent-comments":
			s.handleAgentTaskComments(w, r, id)
			return
		case "voice-reminders":
			s.handleTaskVoiceReminders(w, r, id)
			return
		case "phone-remind":
			s.handleTaskPhoneRemind(w, r, id)
			return
		case "receive":
			s.handleTaskReceive(w, r, id)
			return
		case "start":
			s.handleTaskStart(w, r, id)
			return
		case "progress":
			s.handleTaskProgress(w, r, id)
			return
		case "upload-attachment":
			s.handleTaskUploadAttachment(w, r, id)
			return
		case "accept":
			s.handleTaskAccept(w, r, id)
			return
		case "decline":
			s.handleTaskDecline(w, r, id)
			return
		case "patch":
			s.handleTaskPatch(w, r, id)
			return
		case "rate":
			s.handleTaskRate(w, r, id)
			return
		case "playbook":
			s.handleTaskPlaybook(w, r, id)
			return
		case "suggest-charter":
			s.handleTaskSuggestCharter(w, r, id)
			return
		}
	}
	if len(parts) == 3 && parts[1] == "attachments" {
		s.handleTaskAttachmentDownload(w, r, id, parts[2])
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		s.handleTaskDelete(w, r, id)
		return
	}
	if len(parts) != 1 {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		task, ok, err := s.tasks.Get(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
			return
		}
		identity, _ := s.sessionIdentity(r)
		if strings.TrimSpace(identity.Username) != "" {
			company, viewerHQ, err := s.taskCompanyScope(r.Context(), identity)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
				return
			}
			if !taskRecordCompanyVisible(taskRecordPeople(task), company, viewerHQ) {
				writeWorkerCrossCompany(w, "这是其他公司的任务")
				return
			}
		}
		isAdmin := s.workerAdminLike(r)
		viewer := normalizeUsername(identity.Username)
		if !isAdmin && viewer != normalizeUsername(task.Creator) && task.Metadata != nil {
			delete(task.Metadata, "supervisor_rating")
			delete(task.Metadata, "supervisor_rating_note")
			delete(task.Metadata, "supervisor_rated_at")
			delete(task.Metadata, "supervisor_rated_by")
		}

		withActions := taskRecordWithViewerActions{
			TaskRecord:    task,
			ViewerActions: s.newTaskAuthzScope(r, viewer).viewerActions(taskActorsFromLegacy(taskRecordAsLegacy(task)), task.Status),
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": withActions})
	case http.MethodPut, http.MethodPatch:
		s.handleTaskPatch(w, r, id)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleRemindersRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/reminders" {
		http.NotFound(w, r)
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		target := normalizeUsername(r.URL.Query().Get("target"))
		mine := boolFromQuery(r, "mine")
		if target == "all" && !s.workerAdminLike(r) {
			target = identity.Username
		}
		if mine {
			target = ""
		}

		company, err := s.companyVisible(r.Context(), workerViewer(identity))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
			return
		}
		if company != nil && target != "" && target != "all" {
			if _, ok := company[target]; !ok {
				writeWorkerCrossCompany(w, "不能查看其他公司的人的提醒")
				return
			}
		}
		var companyIDs []string
		if company != nil {
			if companyIDs, err = s.companyResolver().VisibleCompanyIDs(r.Context(), workerViewer(identity)); err != nil || companyIDs == nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary"})
				return
			}
		}
		limit := intFromQuery(r, "limit", 20)
		rows, err := s.remind.List(r.Context(), ReminderFilter{
			Requester:  identity.Username,
			Target:     target,
			Status:     r.URL.Query().Get("status"),
			Limit:      limit,
			Mine:       mine,
			Company:    company,
			CompanyIDs: companyIDs,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"reminders": rows, "total": len(rows)})
	case http.MethodPost:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		target := normalizeUsername(firstString(stringFrom(body, "target"), identity.Username))
		if target == "self" || target == "me" {
			target = identity.Username
		}
		if target != identity.Username && !s.workerAdminLike(r) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "只有老板/经理才能给别人创建提醒"})
			return
		}
		if allowed, err := s.companyAllows(r.Context(), workerViewer(identity), target); err != nil || !allowed {
			writeWorkerCrossCompany(w, "不能给其他公司的人创建提醒")
			return
		}
		created, err := s.remind.Create(r.Context(), ReminderRecord{
			Creator:     identity.Username,
			Target:      target,
			WhenISO:     firstString(stringFrom(body, "when_iso"), stringFrom(body, "scheduled_at")),
			Content:     firstString(stringFrom(body, "content"), stringFrom(body, "title"), stringFrom(body, "body")),
			Attachments: normalizeAttachments(body["attachments"]),
		})
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": created.ID, "target": created.Target, "when_iso": created.WhenISO, "content": created.Content})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleRemindersNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/reminders/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	if rest == "parse" {
		s.handleReminderParse(w, r)
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	if action == "done" {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		done, err := s.remind.MarkDone(r.Context(), id, identity.Username)
		if err != nil {
			if errors.Is(err, errReminderAccessDenied) {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": done, "id": id, "status": "done"})
		return
	}
	switch r.Method {
	case http.MethodDelete:
		cancelled, err := s.remind.Cancel(r.Context(), id, identity.Username)
		if err != nil {
			if errors.Is(err, errReminderAccessDenied) {
				writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if !cancelled {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": "cancelled"})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) handleNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		prefs, err := s.prefs.Get(r.Context(), identity.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preferences": prefs, "defaults": s.prefs.Defaults(), "locked": map[string]bool{"incoming_call": true}})
	case http.MethodPut:
		body, ok := readJSONMap(w, r)
		if !ok {
			return
		}
		prefs, err := s.prefs.Save(r.Context(), identity.Username, body)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preferences": prefs, "locked": map[string]bool{"incoming_call": true}})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
	}
}

func (s *Service) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func workerBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-worker",
		Name:        "JClaw Worker",
		Type:        manifest.TypeWorker,
		Version:     "0.1.0",
		Description: "Worker domain facade for tasks, reminders, push registration, notification preferences, daily plan views, and digest delivery.",
		Health:      "/healthz",
		Entry:       "/api/worker/compat",
		Menus: []manifest.MenuItem{
			{Key: "worker.tasks", Label: "任务", Path: "/api/tasks", Icon: "clipboard-list", Permission: "worker.tasks", Order: 10, UIPath: "/vue/admin?tab=tasks", UISection: "work"},
			{Key: "worker.reminders", Label: "提醒", Path: "/api/reminders", Icon: "alarm-clock", Permission: "worker.reminders", Order: 30, UIPath: "/vue/workbench", UISection: "work"},
			{Key: "worker.push", Label: "推送配置", Path: "/api/push/config", Icon: "bell-ring", Permission: "worker.push", Order: 70, UIPath: "/vue/admin?tab=push", UISection: "comms"},
			{Key: "worker.daily-plan", Label: "每日计划", Path: "/api/me/daily-plan", Icon: "calendar-days", Permission: "worker.tasks", Order: 40, UIPath: "/vue/workbench", UISection: "work"},
		},
		Permissions: []manifest.Permission{
			{Key: "worker.tasks", Label: "任务工作流"},
			{Key: "worker.reminders", Label: "提醒"},
			{Key: "worker.push", Label: "推送通知"},
			{Key: "worker.admin", Label: "Worker 管理"},
		},
		API: manifest.APIContract{OpenAPI: "/openapi.json", AgentActions: "/openapi.json"},
		Events: manifest.EventContract{
			Publishes: []string{
				"task.created",
				"task.updated",
				"task.done",
				"reminder.created",
				"push.token_registered",
				"notification.sent",
			},
			Subscribes: []string{
				"call.incoming",
				"chat.message.created",
				"user.updated",
			},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	m := manifest.LoadRuntime(workerBaseManifest(), "JCLAW_WORKER_MANIFEST_FILE")
	return workerAgentCatalog.DecorateManifest(m)
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-worker",
		"mode":    "go-worker-owned",
	}))
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-worker",
		"mode":    "go-worker-owned",
		"next": []string{
			"Move APNs/FCM sender adapters and retry queues into Go implementation.",
			"Move reminders into Postgres-backed worker schedules.",
			"Move tasks and comments out of tasks.jsonl into task tables.",
			"Persist daily planner task slots and notifications fully in Postgres tables.",
		},
	})
}

func (s *Service) handlePushRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	username := normalizeUsername(stringFrom(body, "username"))
	if ok && identity.Username != "" {
		username = identity.Username
	}
	platformID := normalizeUsername(firstString(stringFrom(body, "platform"), "ios"))
	token := strings.TrimSpace(firstString(stringFrom(body, "device_token"), stringFrom(body, "token")))
	provider := normalizeUsername(stringFrom(body, "provider"))
	if provider == "" {
		switch platformID {
		case "android":
			provider = "fcm"
		case "web":
			provider = "webpush"
		default:
			provider = "apns"
		}
	}
	environment := normalizeUsername(firstString(stringFrom(body, "aps_environment"), stringFrom(body, "environment"), "production"))
	record, err := s.push.Register(r.Context(), PushRegistration{
		Username:       username,
		DeviceToken:    token,
		Platform:       platformID,
		Provider:       provider,
		Environment:    environment,
		InstallationID: strings.TrimSpace(firstString(stringFrom(body, "installation_id"), stringFrom(body, "device_id"))),
		AppVersion:     strings.TrimSpace(stringFrom(body, "app_version")),
		DeviceName:     strings.TrimSpace(stringFrom(body, "device_name")),
		Locale:         strings.TrimSpace(stringFrom(body, "locale")),
		Timezone:       strings.TrimSpace(stringFrom(body, "timezone")),
		Metadata: map[string]any{
			"firebase_project_id": firstString(stringFrom(body, "firebase_project_id"), stringFrom(body, "firebase_project")),
			"device_id":           strings.TrimSpace(stringFrom(body, "device_id")),
			"source":              "jclaw-worker-go",
		},
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = s.appendPushHistory(pushRegisterHistory(record, "register"))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"created_at":      record.CreatedAt.Format(time.RFC3339),
		"registered_at":   record.RegisteredAt.Format(time.RFC3339),
		"provider":        record.Provider,
		"platform":        record.Platform,
		"aps_environment": nullableEnvironment(record),
	})
}

func (s *Service) handlePushRegisterVoIP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.sessionIdentity(r)
	username := normalizeUsername(stringFrom(body, "username"))
	if ok && identity.Username != "" {
		username = identity.Username
	}
	deviceToken := strings.TrimSpace(firstString(stringFrom(body, "device_token"), stringFrom(body, "token")))
	environment := normalizeUsername(firstString(stringFrom(body, "aps_environment"), stringFrom(body, "environment"), "production"))
	deviceID := strings.TrimSpace(firstString(stringFrom(body, "device_id"), stringFrom(body, "installation_id")))
	record, err := s.push.Register(r.Context(), PushRegistration{
		Username:       username,
		DeviceToken:    deviceToken,
		Platform:       "ios",
		Provider:       "apns-voip",
		Environment:    environment,
		InstallationID: firstString(deviceID, "voip:"+deviceToken),
		AppVersion:     strings.TrimSpace(stringFrom(body, "app_version")),
		DeviceName:     strings.TrimSpace(stringFrom(body, "device_name")),
		Locale:         strings.TrimSpace(stringFrom(body, "locale")),
		Timezone:       strings.TrimSpace(stringFrom(body, "timezone")),
		Metadata: map[string]any{
			"kind":         "apns-voip",
			"push_type":    "voip",
			"device_token": deviceToken,
			"device_id":    deviceID,
			"source":       "jclaw-worker-go",
		},
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = s.appendPushHistory(pushRegisterHistory(record, "register-voip"))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"created_at":      record.CreatedAt.Format(time.RFC3339),
		"registered_at":   record.RegisteredAt.Format(time.RFC3339),
		"provider":        record.Provider,
		"platform":        record.Platform,
		"aps_environment": nullableEnvironment(record),
	})
}

func (s *Service) handlePushConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": s.vapidPublicKey()})
}

func (s *Service) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	endpoint := strings.TrimSpace(stringFrom(body, "endpoint"))
	keys := mapFromBody(body["keys"])
	p256dh := strings.TrimSpace(stringFrom(keys, "p256dh"))
	auth := strings.TrimSpace(stringFrom(keys, "auth"))
	if endpoint == "" || p256dh == "" || auth == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid subscription（缺 endpoint / keys.p256dh / keys.auth）"})
		return
	}
	record, err := s.push.Register(r.Context(), PushRegistration{
		Username:       identity.Username,
		DeviceToken:    endpoint,
		Platform:       "web",
		Provider:       "webpush",
		Environment:    "production",
		InstallationID: endpoint,
		AppVersion:     strings.TrimSpace(stringFrom(body, "app_version")),
		DeviceName:     strings.TrimSpace(firstString(stringFrom(body, "device_name"), "web-push")),
		Locale:         strings.TrimSpace(stringFrom(body, "locale")),
		Timezone:       strings.TrimSpace(stringFrom(body, "timezone")),
		Metadata: map[string]any{
			"endpoint": endpoint,
			"keys": map[string]any{
				"p256dh": p256dh,
				"auth":   auth,
			},
			"metadata": body["metadata"],
			"source":   "jclaw-worker-go",
		},
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	_ = s.appendPushHistory(pushRegisterHistory(record, "subscribe"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "created_at": record.CreatedAt.Format(time.RFC3339)})
}

func (s *Service) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, ok := readJSONMap(w, r)
	if !ok {
		return
	}
	endpoint := strings.TrimSpace(firstString(stringFrom(body, "endpoint"), stringFrom(body, "token"), stringFrom(body, "device_token")))
	if endpoint == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "endpoint required"})
		return
	}
	provider := normalizeUsername(firstString(stringFrom(body, "provider"), "webpush"))
	removed, err := s.push.Unregister(r.Context(), PushUnregistration{
		Username: identity.Username,
		Token:    endpoint,
		Provider: provider,
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	_ = s.appendPushHistory(map[string]any{
		"scope":    "subscription",
		"event":    "unsubscribe",
		"status":   "ok",
		"username": identity.Username,
		"provider": provider,
		"removed":  removed,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

func (s *Service) handleMobileBundleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	cfg := map[string]any{}
	if s.mobileBundles != nil {
		var err error
		cfg, err = s.mobileBundles.Get(r.Context(), r.URL.Query().Get("channel"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	} else {
		file := strings.TrimSpace(s.config.MobileBundlesFile)
		if file == "" {
			file = filepath.Join("data", "m-bundles.json")
		}
		body, err := os.ReadFile(file)
		if err == nil {
			_ = json.Unmarshal(body, &cfg)
		}
	}
	latest := strings.TrimSpace(stringFromAny(cfg["latest_version"]))
	writeJSON(w, http.StatusOK, map[string]any{
		"ota_enabled":        latest != "",
		"latest_version":     nullableString(latest),
		"channel":            firstString(stringFromAny(cfg["channel"]), "production"),
		"bundle_url":         nullableString(stringFromAny(cfg["bundle_url"])),
		"min_native_version": firstString(stringFromAny(cfg["min_native_version"]), "0.1.0"),
		"sha256":             nullableString(stringFromAny(cfg["sha256"])),
		"server_time":        time.Now().UTC().Format(time.RFC3339),
		"note":               firstString(stringFromAny(cfg["note"]), "iOS app 用 webDir 内置 bundle；OTA 后续启用"),
	})
}

func (s *Service) vapidPublicKey() string {
	if strings.TrimSpace(s.config.VAPIDPublicKey) != "" {
		return strings.TrimSpace(s.config.VAPIDPublicKey)
	}
	keys, err := s.vapidKeys()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(keys.PublicKey)
}

func readJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return nil, false
	}
	return body, true
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func boolEnv(key string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if value == "" {
		return fallback
	}
	return value == "1" || value == "true" || value == "yes" || value == "on"
}

func floatEnv(key string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return value
}

func intEnv(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	var parsed int
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil {
		return fallback
	}
	return parsed
}

func durationEnvMS(key string, fallbackMS int64) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return time.Duration(fallbackMS) * time.Millisecond
	}
	var parsed int64
	if _, err := fmt.Sscanf(value, "%d", &parsed); err != nil || parsed <= 0 {
		return time.Duration(fallbackMS) * time.Millisecond
	}
	return time.Duration(parsed) * time.Millisecond
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func firstString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func stringFrom(body map[string]any, key string) string {
	if body == nil || body[key] == nil {
		return ""
	}
	switch value := body[key].(type) {
	case string:
		return value
	default:
		return ""
	}
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}

func mapFromBody(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{}
}

func nullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.TrimSpace(value)
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func nullableEnvironment(record PushDeviceRecord) any {
	if record.Provider != "apns" && record.Provider != "apns-voip" {
		return nil
	}
	if record.Environment == "" {
		return "production"
	}
	return record.Environment
}

func intFromQuery(r *http.Request, key string, fallback int) int {
	value := strings.TrimSpace(r.URL.Query().Get(key))
	if value == "" {
		return fallback
	}
	var out int
	if _, err := fmt.Sscanf(value, "%d", &out); err != nil || out <= 0 {
		return fallback
	}
	return out
}

func boolFromQuery(r *http.Request, key string) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key))) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

type taskCreateAuthorization struct {
	CanCreate     bool
	CanAssignSelf bool
	CanAssignTeam bool
	CanAssignAll  bool
	RoleFallback  bool
}

func (s *Service) taskCreateAuthorization(ctx context.Context, identity requestauth.Identity, r *http.Request) (taskCreateAuthorization, error) {
	if strings.TrimSpace(s.config.SessionSecret) == "" {

		allowed := s.workerIdentityHasCapability(ctx, identity, workerCapabilityAssignTasks)
		return taskCreateAuthorization{CanCreate: allowed, CanAssignAll: allowed, RoleFallback: true}, nil
	}
	if platformauthz.HasSessionRole(identity.Roles, "system_admin") || platformauthz.HasSessionRole(identity.Roles, "super_admin") {
		return taskCreateAuthorization{CanCreate: true, CanAssignSelf: true, CanAssignTeam: true, CanAssignAll: true}, nil
	}
	if s.db == nil {
		allowed := workerHasAnyRole(identity.Roles, "boss", "ceo", "manager", "admin", "system_admin", "super_admin")
		return taskCreateAuthorization{CanCreate: allowed, CanAssignSelf: allowed, CanAssignTeam: allowed, CanAssignAll: allowed, RoleFallback: true}, nil
	}
	summary, found, err := platformauthz.SummaryForPrincipal(ctx, s.db, identity.Username, identity.UID)
	if err != nil || !found {
		return taskCreateAuthorization{}, err
	}
	return taskCreateAuthorization{
		CanCreate:     workerHasAnyPermission(summary.Permissions, "worker.task.create", "tasks.create"),
		CanAssignSelf: workerHasAnyPermission(summary.Permissions, "worker.task.assign_self", "tasks.assign.self"),
		CanAssignTeam: workerHasAnyPermission(summary.Permissions, "worker.task.assign_team", "tasks.assign.direct_reports"),
		CanAssignAll:  workerHasAnyPermission(summary.Permissions, "worker.task.assign_all", "tasks.assign.all"),
	}, nil
}

func (s *Service) taskCreateTargetsAllowed(ctx context.Context, authz taskCreateAuthorization, actor string, targets []string) (bool, error) {
	targets = normalizeWorkerUsernames(targets)
	if len(targets) == 0 {
		return true, nil
	}

	for _, target := range targets {
		allowed, err := s.companyAllows(ctx, orgboundaryViewerFor(actor), target)
		if err != nil || !allowed {
			return false, err
		}
	}
	if s.db != nil {
		withinBoundary, err := s.taskTargetsWithinPrincipalBoundary(ctx, actor, targets)
		if err != nil || !withinBoundary {
			return withinBoundary, err
		}
	}
	if authz.CanAssignAll {
		return true, nil
	}
	actor = normalizeUsername(actor)
	allowed := map[string]struct{}{}
	if authz.CanAssignSelf && actor != "" {
		allowed[actor] = struct{}{}
	}
	if authz.CanAssignTeam {
		if authz.RoleFallback || s.db == nil {
			return true, nil
		}
		descendants, err := orgscope.DescendantUsernames(ctx, s.db, actor)
		if err != nil {
			return false, err
		}
		for _, username := range descendants {
			allowed[normalizeUsername(username)] = struct{}{}
		}
	}
	for _, target := range targets {
		if _, ok := allowed[normalizeUsername(target)]; !ok {
			return false, nil
		}
	}
	return true, nil
}

func taskAssigneesFromBody(body map[string]any) []string {
	assignees := anyStrings(body["assignees"])
	assignee := firstString(anyFirstString(body["assignees"]), stringFrom(body, "assignee"), stringFrom(body, "assignee_username"))
	if len(assignees) == 0 && assignee != "" {
		assignees = []string{assignee}
	}
	if len(assignees) == 0 {
		original := stripBotPrefix(firstString(
			stringFrom(body, "original_text"),
			stringFrom(body, "originalText"),
			stringFrom(body, "user_text"),
			stringFrom(body, "text"),
			stringFrom(body, "message"),
		))
		assignees = extractMentionAssignees(original)
	}
	return normalizeWorkerUsernames(assignees)
}

func workerHasAnyPermission(permissions []string, wants ...string) bool {
	set := map[string]struct{}{}
	for _, permission := range permissions {
		if key := strings.ToLower(strings.TrimSpace(permission)); key != "" {
			set[key] = struct{}{}
		}
	}
	for _, want := range wants {
		if _, ok := set[strings.ToLower(strings.TrimSpace(want))]; ok {
			return true
		}
	}
	return false
}

func workerHasAnyRole(roles string, wants ...string) bool {
	roles = strings.ToLower(strings.TrimSpace(roles))
	for _, want := range wants {
		want = strings.ToLower(strings.TrimSpace(want))
		if want != "" && strings.Contains(roles, want) {
			return true
		}
	}
	return false
}

func workerTaskStatusDone(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "completed", "complete", "closed":
		return true
	}
	return false
}

func workerTaskStatusTerminalInactive(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "cancelled", "canceled", "failed", "abandoned", "abandon", "skipped",
		"withdrawn", "withdraw", "rejected", "declined",
		"draft", "plan_pending", "returned":
		return true
	}
	return false
}

func workerTaskStatusActive(status string) bool {
	return !workerTaskStatusDone(status) && !workerTaskStatusTerminalInactive(status)
}
