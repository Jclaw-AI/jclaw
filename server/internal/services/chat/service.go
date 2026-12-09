package chat

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/eventhub"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

const chatMessageMaxRunes = 4000

func chatMessageTooLong(message string) bool {
	return utf8.RuneCountInString(message) > chatMessageMaxRunes
}

type Config struct {
	Addr                string
	Environment         string
	SessionSecret       string
	ChatFile            string
	UploadDir           string
	SyncDir             string
	SyncTTL             time.Duration
	EmployeesFile       string
	SettingsFile        string
	MattermostAPIURL    string
	MattermostBotToken  string
	MattermostBotUserID string
	MattermostTeamID    string
	FileServiceURL      string
	FileServiceToken    string
	VaultKey            string
	VaultKeyFile        string
	AIBaseURL           string
	AIAPIKey            string
	AIModel             string
	WorkerURL           string
	EventsURL           string
	InternalEventToken  string
	ResourceURL         string
	CallURL             string
	CallsBridgeToken    string

	PushDispatchToken  string
	MattermostBotName  string
	ChatToken          string
	MessagePushEnabled bool
	CallSummaryEnabled bool
	UsersFile          string
	DatabaseDriver     string
	DatabaseURL        string
	MattermostEvents   bool

	PushWebhookAllowedHosts []string

	PresenceRedisAddr string
	PresenceRedisURL  string
	PresenceTTL       time.Duration

	ASRModels []string
}

type Service struct {
	config       Config
	store        ChatStore
	people       ContactDirectory
	contactsMemo contactsCache
	hub          *chatWSHub
	db           *sql.DB

	channelsFastOverride *etagjson.VersionCache
	mmVersionDBOverride  *sql.DB

	boundary         *orgboundary.Resolver
	restrictions     chatRestrictionStore
	mattermostEvents *mattermostEventState

	push               *chatPushRuntime
	pushStore          chatPushStore
	pushCredentialFunc func(ctx context.Context, username string) (token string, mmUserID string, err error)
	pushRolesFunc      func(ctx context.Context, username string) ([]string, error)

	pushNow             func() time.Time
	pushWebhookKick     chan struct{}
	pushWebhookResolver chatPushIPResolver
	pushWebhookTLS      *tls.Config
	presence            *presenceService

	botReplySeen sync.Map
}

const defaultFileServiceURL = "http://127.0.0.1:3462"

func ConfigFromEnv() Config {
	harnessDir := firstEnv("JCLAW_CHAT_HARNESS_DIR", "JCLAW_HARNESS_DIR")
	employeesFile := env("JCLAW_CHAT_EMPLOYEES_FILE", "")
	if employeesFile == "" && harnessDir != "" {
		employeesFile = filepath.Join(harnessDir, "data", "employees.json")
	}
	if employeesFile == "" {
		employeesFile = filepath.Join("data", "employees.json")
	}
	dbConfig := database.ConfigFromEnv()
	return Config{
		Addr: env("JCLAW_CHAT_ADDR", ":3464"),

		Environment:         firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development"),
		SessionSecret:       firstEnv("JCLAW_CHAT_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		ChatFile:            env("JCLAW_CHAT_FILE", filepath.Join("data", "chat.json")),
		UploadDir:           env("JCLAW_CHAT_UPLOAD_DIR", filepath.Join("data", "chat-uploads")),
		SyncDir:             env("JCLAW_CHAT_SYNC_DIR", filepath.Join("data", "sync-cache")),
		SyncTTL:             syncTTLFromEnv(),
		EmployeesFile:       employeesFile,
		SettingsFile:        firstEnv("JCLAW_CHAT_SETTINGS_FILE", "JCLAW_SETTINGS_FILE"),
		MattermostAPIURL:    firstEnv("JCLAW_CHAT_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "JCLAW_CHAT_MATTERMOST_URL", "JCLAW_MM_URL"),
		MattermostBotToken:  firstEnv("JCLAW_CHAT_MATTERMOST_BOT_TOKEN", "MATTERMOST_BOT_TOKEN", "JCLAW_BOT_TOKEN", "MM_TOKEN"),
		MattermostBotUserID: firstEnv("JCLAW_CHAT_MATTERMOST_BOT_USER_ID", "JCLAW_BOT_USER_ID", "MATTERMOST_BOT_USER_ID"),
		MattermostTeamID:    firstEnv("JCLAW_CHAT_MATTERMOST_TEAM_ID", "JCLAW_MM_TEAM_ID", "MM_TEAM_ID"),
		FileServiceURL:      firstNonEmpty(firstEnv("JCLAW_FILE_SERVICE_URL", "FILE_SERVICE_URL"), defaultFileServiceURL),
		FileServiceToken:    firstEnv("JCLAW_FILE_SERVICE_TOKEN", "FILE_SERVICE_TOKEN"),
		VaultKey:            firstEnv("JCLAW_VAULT_KEY", "JCLAW_CHAT_VAULT_KEY"),
		VaultKeyFile:        firstNonEmpty(firstEnv("JCLAW_CHAT_VAULT_KEY_FILE", "JCLAW_AUTH_VAULT_KEY_FILE"), chatDefaultVaultKeyFile(harnessDir)),
		AIBaseURL:           firstEnv("JCLAW_CHAT_AI_BASE_URL", "JCLAW_AI_BASE_URL", "VLLM_HOST"),
		AIAPIKey:            firstEnv("JCLAW_CHAT_AI_API_KEY", "LLM_ADAPTER_API_KEY"),
		AIModel:             firstEnv("JCLAW_CHAT_AI_MODEL", "LLM_DEFAULT_MODEL", "VLLM_MODEL"),
		WorkerURL:           firstEnv("JCLAW_CHAT_WORKER_URL", "JCLAW_WORKER_URL"),
		EventsURL:           firstEnv("JCLAW_CHAT_EVENTS_URL", "JCLAW_EVENTS_URL"),

		InternalEventToken:      firstEnv("JCLAW_INTERNAL_EVENT_TOKEN", "JCLAW_CALLS_BRIDGE_SHARED_TOKEN", "CALLS_BRIDGE_SHARED_TOKEN", "CHAT_TOKEN"),
		ResourceURL:             firstNonEmpty(firstEnv("JCLAW_CHAT_RESOURCE_URL", "JCLAW_RESOURCE_URL"), "http://127.0.0.1:3462"),
		CallURL:                 firstNonEmpty(firstEnv("JCLAW_CHAT_CALL_URL", "JCLAW_CALL_URL"), "http://127.0.0.1:3460"),
		CallsBridgeToken:        firstEnv("JCLAW_CHAT_CALLS_BRIDGE_SHARED_TOKEN", "JCLAW_CALLS_BRIDGE_SHARED_TOKEN", "CALLS_BRIDGE_SHARED_TOKEN", "CHAT_TOKEN"),
		PushDispatchToken:       firstEnv("JCLAW_CHAT_PUSH_DISPATCH_TOKEN", "JCLAW_PUSH_DISPATCH_TOKEN"),
		MattermostBotName:       firstNonEmpty(firstEnv("JCLAW_CHAT_MATTERMOST_BOT_USERNAME", "JCLAW_BOT_USERNAME", "MATTERMOST_BOT_USERNAME"), "jclaw"),
		ChatToken:               firstEnv("JCLAW_CHAT_TOKEN", "CHAT_TOKEN"),
		MessagePushEnabled:      firstEnv("JCLAW_CHAT_MESSAGE_PUSH_ENABLED", "") == "1" || strings.EqualFold(firstEnv("JCLAW_CHAT_MESSAGE_PUSH_ENABLED", ""), "true"),
		CallSummaryEnabled:      firstEnv("JCLAW_CALL_STRUCTURED_SUMMARY_ENABLED", "") == "1" || strings.EqualFold(firstEnv("JCLAW_CALL_STRUCTURED_SUMMARY_ENABLED", ""), "true"),
		UsersFile:               firstEnv("JCLAW_CHAT_USERS_FILE", "CHAT_USERS_FILE"),
		DatabaseDriver:          dbConfig.Driver,
		DatabaseURL:             dbConfig.URL,
		MattermostEvents:        envBool("JCLAW_CHAT_MATTERMOST_EVENTS_ENABLED", false),
		PushWebhookAllowedHosts: splitCSV(env("JCLAW_CHAT_PUSH_WEBHOOK_ALLOWED_HOSTS", "")),
		PresenceRedisAddr:       firstEnv("JCLAW_PRESENCE_REDIS_ADDR"),
		PresenceRedisURL:        firstEnv("JCLAW_PRESENCE_REDIS_URL"),
		PresenceTTL:             envDuration("JCLAW_PRESENCE_TTL", 75*time.Second),
		ASRModels:               splitCSV(env("JCLAW_CHAT_ASR_MODELS", "whisper-1")),
	}
}

func New(config Config) (*Service, error) {
	if config.EmployeesFile == "" {
		config.EmployeesFile = filepath.Join("data", "employees.json")
	}
	if config.UploadDir == "" {
		config.UploadDir = filepath.Join("data", "chat-uploads")
	}
	if config.SyncDir == "" {
		config.SyncDir = filepath.Join("data", "sync-cache")
	}
	if config.SyncTTL <= 0 {
		config.SyncTTL = 72 * time.Hour
	}
	if config.SettingsFile == "" {
		config.SettingsFile = filepath.Join("data", "settings.json")
	}
	if config.AIBaseURL == "" {
		config.AIBaseURL = "http://127.0.0.1:3457"
	}
	if config.AIModel == "" {
		config.AIModel = "gpt-5-mini"
	}
	if config.MattermostBotName == "" {
		config.MattermostBotName = "jclaw"
	}
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	var err error
	var db *sql.DB
	var store ChatStore
	var people ContactDirectory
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
		store = NewSQLChatStore(db)
		people = NewSQLContactDirectory(db)
	} else {
		store = NewFileChatStore(config.ChatFile)
		people = NewFileContactDirectory(config.EmployeesFile)
	}
	svc := &Service{config: config, store: store, people: people, hub: newChatWSHub(), db: db, boundary: orgboundary.New(db)}
	svc.push = newChatPushRuntime()
	svc.pushWebhookKick = make(chan struct{}, 1)
	if db != nil {
		svc.pushStore = &sqlChatPushStore{db: db}
	}
	svc.mattermostEvents = &mattermostEventState{posts: make(chan mattermostPost, 512)}
	if db != nil {
		svc.restrictions = &sqlChatRestrictionStore{db: db}
	}
	svc.hub.service = svc
	svc.presence = newPresenceService(svc, config)
	return svc, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	mux.HandleFunc("/ws", s.handleWebSocket)
	mux.HandleFunc("/api/broadcast", s.handleBroadcast)
	eventhub.New(func(r *http.Request) (string, bool) {
		identity, ok := s.sessionIdentity(r)
		return identity.Username, ok
	}, s.config.InternalEventToken).Register(mux)
	mux.HandleFunc("/api/presence", s.handlePresenceSnapshot)
	mux.HandleFunc("/api/presence/heartbeat", s.handlePresenceHeartbeat)
	mux.HandleFunc("/api/presence/state", s.handlePresenceState)

	mux.HandleFunc("/api/chat/push/settings", s.handleChatPushSettings)
	mux.HandleFunc("/api/chat/push/token", s.handleChatPushToken)
	mux.HandleFunc("/api/chat/push/ws", s.handleChatPushWebSocket)
	mux.HandleFunc("/api/chat/push/webhook", s.handleChatPushWebhook)
	mux.HandleFunc("/api/chat/push/webhook/secret", s.handleChatPushWebhookSecret)
	mux.HandleFunc("/api/chat/push/webhook/test", s.handleChatPushWebhookTest)
	mux.HandleFunc("/api/chat/push/webhook/deliveries", s.handleChatPushWebhookDeliveries)
	mux.HandleFunc("/api/chat/admin/restrictions", s.handleChatRestrictionsList)
	mux.HandleFunc("/api/chat/restrictions/me", s.handleChatRestrictionsMe)
	mux.HandleFunc("/api/chat/admin/restrictions/", s.handleChatRestrictionsUser)
	mux.HandleFunc("/api/chat/compat", s.handleCompat)
	mux.HandleFunc("/api/chat", s.handleAIChat)
	mux.HandleFunc("/api/chat/", s.handleChatNested)
	mux.HandleFunc("/api/channels", s.handleChannels)
	mux.HandleFunc("/api/channels/", s.handleChannelsNested)
	mux.HandleFunc("/api/team", s.handleTeam)
	mux.HandleFunc("/api/colleagues", s.handleColleagues)
	mux.HandleFunc("/api/sync/", s.handleSync)
	mux.HandleFunc("/api/ping", s.handlePing)

	return s.withCompanyViewerMiddleware(mux)
}

func (s *Service) Close() error {
	var closeErrors []error
	if s.presence != nil {
		s.presence.close()
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	return errors.Join(closeErrors...)
}

func chatBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-chat",
		Name:        "JClaw Chat",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "Chat domain facade for Mattermost channels, messages, uploads, unread summaries and chat actions.",
		Health:      "/healthz",
		Entry:       "/api/chat/compat",
		Menus: []manifest.MenuItem{
			{Key: "chat.home", Label: "聊天服务", Path: "/api/chat/compat", Icon: "message-circle", Permission: "chat.read", Order: 20, UIPath: "/vue/chat", UISection: "comms"},
			{Key: "chat.channels", Label: "频道", Path: "/api/channels", Icon: "hash", Permission: "chat.read", Order: 10, UIPaths: []string{"/vue/chat", "/vue/admin?tab=channels"}, UISection: "comms"},
			{Key: "chat.unread", Label: "未读统计", Path: "/api/chat/unread-summary", Icon: "bell", Permission: "chat.read", Order: 30, UIPath: "/vue/chat", UISection: "comms"},
			{Key: "chat.team", Label: "团队通讯录", Path: "/api/team", Icon: "users", Permission: "chat.read", Order: 40, UIPath: "/vue/chat", UISection: "comms"},
		},
		Permissions: []manifest.Permission{
			{Key: "chat.read", Label: "查看聊天"},
			{Key: "chat.write", Label: "发送消息"},
			{Key: "chat.message.send", Label: "发送消息", Description: "以当前用户身份发送聊天消息"},
			{Key: "chat.upload", Label: "上传聊天附件"},
			{Key: "chat.admin", Label: "聊天管理"},
		},
		API: manifest.APIContract{OpenAPI: "/openapi.json"},
		Events: manifest.EventContract{
			Publishes: []string{
				"chat.message.created",
				"chat.message.read",
				"chat.attachment.uploaded",
				"chat.channel.created",
			},
			Subscribes: []string{
				"push.token_registered",
				"call.ended",
				"task.created",
			},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	return manifest.LoadRuntime(chatBaseManifest(), "JCLAW_CHAT_MANIFEST_FILE")
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-chat",
		"mode":    "go-chat-owned",
	}))
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-chat",
		"mode":    "go-chat-owned",
		"next": []string{
			"Move chat upload metadata and file preview contract into Go.",
			"Move Mattermost adapter sync into Go for production channel mirroring.",
			"Keep AI chat HTTP and stream completions routed through jclaw-ai.",
		},
	})
}

func (s *Service) handleChatNested(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/chat/"), "/")

	if s.chatActionBlockedForTaskOnly(r, path) {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyChatError})
		return
	}
	switch path {
	case "stream":
		s.handleAIChatStream(w, r)
	case "dm":
		s.handleDirect(w, r)
	case "dm-with":
		s.handleDirectWith(w, r)
	case "group":
		s.handleGroup(w, r)
	case "group/members":
		s.handleGroupMembers(w, r)
	case "group/settings":
		s.handleGroupSettings(w, r)
	case "group/disband":
		s.handleGroupDisband(w, r)
	case "messages":
		s.handleMessages(w, r)
	case "messages/around":
		s.handleMessagesAround(w, r)
	case "search":
		s.handleChatSearch(w, r)
	case "send":
		s.handleSend(w, r)
	case "upload":
		s.handleUpload(w, r)
	case "files/presign-upload":
		s.handleDirectUploadPresign(w, r)
	case "files/multipart/initiate":
		s.handleMultipartUploadInitiate(w, r)
	case "translate":
		s.handleTranslate(w, r)
	case "transcribe":
		s.handleTranscribe(w, r)
	case "task-action":
		s.handleTaskAction(w, r)
	case "unread-summary":
		s.handleUnreadSummary(w, r)
	case "mark-read":
		s.handleMarkRead(w, r)
	case "delete-post":
		s.handleDeletePost(w, r)
	case "forward":
		s.handleForward(w, r)
	case "members":
		s.handleMembers(w, r)
	default:
		if strings.HasPrefix(path, "files/") {
			filePath := strings.Trim(strings.TrimPrefix(path, "files/"), "/")
			switch {
			case strings.HasSuffix(filePath, "/multipart/part"):
				s.handleMultipartUploadPart(w, r, strings.TrimSuffix(filePath, "/multipart/part"))
			case strings.HasSuffix(filePath, "/multipart/complete"):
				s.handleMultipartUploadComplete(w, r, strings.TrimSuffix(filePath, "/multipart/complete"))
			case strings.HasSuffix(filePath, "/multipart/abort"):
				s.handleMultipartUploadAbort(w, r, strings.TrimSuffix(filePath, "/multipart/abort"))
			case strings.HasSuffix(filePath, "/commit"):
				s.handleDirectUploadCommit(w, r, strings.TrimSuffix(filePath, "/commit"))
			case strings.HasSuffix(filePath, "/authorize"):
				s.handleFileAuthorize(w, r, strings.TrimSuffix(filePath, "/authorize"))
			case strings.HasSuffix(filePath, "/thumbnail"):
				s.handleMattermostFileVariant(w, r, strings.TrimSuffix(filePath, "/thumbnail"), "thumbnail")
			case strings.HasSuffix(filePath, "/preview"):
				s.handleMattermostFileVariant(w, r, strings.TrimSuffix(filePath, "/preview"), "preview")
			default:
				s.handleFile(w, r, filePath)
			}
			return
		}
		http.NotFound(w, r)
	}
}

func (s *Service) handleDirect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	peer := firstString(r.URL.Query().Get("peer"), r.URL.Query().Get("username"), "jclaw-assistant")
	if s.mattermostEnabled() {
		client, identity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		peerUID := ""
		if normalizeUsername(peer) == "jclaw-assistant" {
			peerUID = strings.TrimSpace(s.config.MattermostBotUserID)
			if peerUID == "" {
				writeJSON(w, http.StatusOK, map[string]any{"error": "JCLAW_BOT_USER_ID not configured"})
				return
			}
		} else {
			contact, found, err := s.contactVisibleTo(r.Context(), identity.Username, peer)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if !found || !contact.Active || strings.TrimSpace(contact.MattermostUserID) == "" {
				writeJSON(w, http.StatusOK, map[string]any{"error": "没有可用的 Mattermost 用户：" + peer})
				return
			}
			if companyGateFailed(w, s.ensureSameCompany(r.Context(), identity, contact.Username), "不能与其他公司的人发起私聊") {
				return
			}
			peerUID = contact.MattermostUserID
		}
		if strings.TrimSpace(identity.UID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "no mm uid in session"})
			return
		}
		channel, err := client.directChannel(r.Context(), identity.UID, peerUID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"channel_id": channel.ID, "bot_uid": peerUID, "channel": channel})
		return
	}
	channel, err := s.store.EnsureDirect(r.Context(), identity.Username, peer)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel_id": channel.ID, "bot_uid": "jclaw-assistant", "channel": channel})
}

func (s *Service) handleMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return
	}
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	before := strings.TrimSpace(r.URL.Query().Get("before"))
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, mmIdentity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
			return
		}
		posts, err := client.messages(r.Context(), channelID, since, before)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		s.enrichCallSummaryMessages(r.Context(), posts, r)
		viewer := identity
		viewer.UID = firstString(mmIdentity.UID, identity.UID)
		readOnly := false
		if restricted, rErr := s.companyRestricted(r.Context(), viewer); rErr == nil && restricted {
			if channel, cErr := client.channel(r.Context(), channelID); cErr == nil {
				readOnly = s.channelCrossCompanyReadOnly(r.Context(), viewer, channelRecordFromMattermost(channel), func(id string) ([]string, error) {
					profiles, err := client.channelMembers(r.Context(), id)
					return mattermostProfileUsernames(profiles), err
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"posts": posts, "now": time.Now().UnixMilli(), "cross_company_read_only": readOnly})
		return
	}
	if err := s.ensureLocalChannelWritable(r.Context(), identity.Username, channelID); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return
	}
	messages, err := s.store.Messages(r.Context(), channelID, since, 30)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	posts := messageRecordPostMaps(messages)
	s.enrichCallSummaryMessages(r.Context(), posts, r)
	readOnly := false
	if restricted, rErr := s.companyRestricted(r.Context(), identity); rErr == nil && restricted {
		if channel, found, cErr := s.localChannelRecord(r.Context(), identity.Username, channelID); cErr == nil && found {
			readOnly = s.channelCrossCompanyReadOnly(r.Context(), identity, channel, func(id string) ([]string, error) {
				return s.store.ChannelMembers(r.Context(), id)
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"posts": posts, "now": time.Now().UnixMilli(), "cross_company_read_only": readOnly})
}

func messageRecordPostMaps(messages []MessageRecord) []map[string]any {
	posts := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		post := map[string]any{
			"id":         message.ID,
			"channel_id": message.ChannelID,
			"user_id":    message.UserID,
			"message":    message.Message,
			"create_at":  message.CreateAt,
		}
		if strings.TrimSpace(message.Username) != "" {
			post["username"] = message.Username
		}
		if strings.TrimSpace(message.Type) != "" {
			post["type"] = message.Type
		}
		if strings.TrimSpace(message.RootID) != "" {
			post["root_id"] = message.RootID
		}
		if len(message.Props) > 0 {
			post["props"] = message.Props
			if clientMessageID := strings.TrimSpace(anyString(message.Props["jclaw_client_msg_id"])); clientMessageID != "" {
				post["client_msg_id"] = clientMessageID
			}
		}
		if len(message.FileIDs) > 0 {
			post["file_ids"] = message.FileIDs
		}
		posts = append(posts, post)
	}
	return posts
}

func (s *Service) recentLocalMessageByClientMessageID(
	ctx context.Context,
	channelID string,
	username string,
	clientMessageID string,
) (MessageRecord, bool, error) {
	channelID = strings.TrimSpace(channelID)
	clientMessageID = strings.TrimSpace(clientMessageID)
	if s.store == nil || channelID == "" || clientMessageID == "" {
		return MessageRecord{}, false, nil
	}
	messages, err := s.store.Messages(ctx, channelID, 0, 200)
	if err != nil {
		return MessageRecord{}, false, err
	}
	username = normalizeUsername(username)
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if username != "" && normalizeUsername(message.Username) != username {
			continue
		}
		if strings.TrimSpace(anyString(message.Props["jclaw_client_msg_id"])) == clientMessageID {
			return message, true, nil
		}
	}
	return MessageRecord{}, false, nil
}

func (s *Service) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	messageText := strings.TrimSpace(stringFrom(body, "message"))
	fileIDs := stringSliceFrom(body, "file_ids")
	clientMessageID := strings.TrimSpace(stringFrom(body, "client_msg_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id 必填"})
		return
	}
	if messageText == "" && len(fileIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "message 或 file_ids 至少提供一个"})
		return
	}
	if chatMessageTooLong(messageText) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "消息太长（>4000 字符）"})
		return
	}
	if len(clientMessageID) > 128 || strings.IndexFunc(clientMessageID, func(r rune) bool { return r <= 0x20 || r == 0x7f }) >= 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "client_msg_id 格式无效"})
		return
	}
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		channel, err := client.channel(r.Context(), channelID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		if err := s.ensureMattermostChannelAccessible(r.Context(), client, channel, identity.Username, mmIdentity.UID); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		sender := identity
		sender.UID = firstString(mmIdentity.UID, identity.UID)
		if companyGateFailed(w, s.ensureDirectPeerSameCompany(r.Context(), sender, channelRecordFromMattermost(channel)), "不能给其他公司的人发私聊") {
			return
		}

		if companyGateFailed(w, s.ensureGroupMessageSameCompany(r.Context(), sender, channel.Type, func() ([]string, error) {
			profiles, err := client.channelMembers(r.Context(), channel.ID)
			return mattermostProfileUsernames(profiles), err
		}), "这个小群里有其他公司的成员,已变为只读,不能再发消息") {
			return
		}

		if rst := s.restrictionFor(r.Context(), identity.Username); rst.NoGroupPost {
			if groupPostBlocked(rst, channel.Type) {
				writeJSON(w, http.StatusOK, map[string]any{"error": "管理员已限制你在群聊发言（一对一私聊不受限）"})
				return
			}
		}
		legacyFileIDs := []string{}
		jclawFileIDs := []string{}
		for _, fileID := range fileIDs {
			if isFileServiceAttachmentID(fileID) {
				jclawFileIDs = append(jclawFileIDs, fileID)
			} else {
				legacyFileIDs = append(legacyFileIDs, fileID)
			}
		}
		props := map[string]any{}
		if clientMessageID != "" {
			props["jclaw_client_msg_id"] = clientMessageID
		}
		if len(jclawFileIDs) > 0 {
			metadataList := []map[string]any{}
			for _, fileID := range jclawFileIDs {
				metadata, err := s.getFileServiceMetadata(r.Context(), fileID, identity.Username, "project", channelID)
				if err != nil {
					writeJSON(w, http.StatusOK, map[string]any{"error": "聊天附件不可用：" + err.Error()})
					return
				}
				file, _ := metadata["file"].(map[string]any)
				if file == nil {
					writeJSON(w, http.StatusOK, map[string]any{"error": "聊天附件不存在：" + fileID})
					return
				}
				if !strings.EqualFold(anyString(file["scope_type"]), "project") ||
					!strings.EqualFold(anyString(file["scope_value"]), channelID) ||
					!strings.EqualFold(anyString(file["source_module"]), "chat-attachment") {
					writeJSON(w, http.StatusOK, map[string]any{"error": "聊天附件不属于当前频道，不能直接发送"})
					return
				}
				file["channel_id"] = channelID
				metadataList = append(metadataList, file)
			}
			props["jclaw_files"] = metadataList
			props["jclaw_attachment_order"] = fileIDs
		}

		s.attachReplyTo(r.Context(), client, channelID, stringFrom(body, "reply_to"), props)
		postMessage := messageText
		if postMessage == "" && len(jclawFileIDs) > 0 {
			postMessage = "\u200b"
		}
		if clientMessageID != "" {
			existing, found, err := client.recentPostByClientMessageID(
				r.Context(),
				channelID,
				clientMessageID,
				identity.UID,
			)
			if err != nil {
				writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
				return
			}
			if found {
				go s.fanoutMattermostChatMessage(client, channelID, identity.Username, messageText, len(fileIDs) > 0, existing.ID, existing.CreateAt, clientMessageID)
				writeJSON(w, http.StatusOK, map[string]any{
					"ok":      true,
					"deduped": true,
					"post": map[string]any{
						"id":            existing.ID,
						"create_at":     existing.CreateAt,
						"root_id":       existing.RootID,
						"client_msg_id": clientMessageID,
					},
				})
				return
			}
		}
		post, err := client.sendWithPendingPostID(r.Context(), channelID, postMessage, stringFrom(body, "root_id"), legacyFileIDs, props, clientMessageID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}

		if len(props) > 0 {
			if post.Props == nil {
				post.Props = map[string]any{}
			}
			for key, value := range props {
				post.Props[key] = value
			}
		}
		assistantQueued := s.queueBotReply(client, identity, channelID, messageText, post)
		go s.fanoutMattermostChatMessage(client, channelID, identity.Username, messageText, len(fileIDs) > 0, post.ID, post.CreateAt, clientMessageID)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"post":             map[string]any{"id": post.ID, "create_at": post.CreateAt, "root_id": post.RootID, "client_msg_id": clientMessageID},
			"assistant_queued": assistantQueued,
		})
		return
	}
	if err := s.ensureLocalChannelWritable(r.Context(), identity.Username, channelID); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	if channel, found, err := s.localChannelRecord(r.Context(), identity.Username, channelID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	} else if found && companyGateFailed(w, s.ensureDirectPeerSameCompany(r.Context(), identity, channel), "不能给其他公司的人发私聊") {
		return
	} else if found && companyGateFailed(w, s.ensureGroupMessageSameCompany(r.Context(), identity, channel.Type, func() ([]string, error) {
		return s.store.ChannelMembers(r.Context(), channel.ID)
	}), "这个小群里有其他公司的成员,已变为只读,不能再发消息") {
		return
	}
	messageProps := map[string]any{"file_ids": fileIDs}
	if clientMessageID != "" {
		messageProps["jclaw_client_msg_id"] = clientMessageID
	}
	if clientMessageID != "" {
		if existing, found, err := s.recentLocalMessageByClientMessageID(
			r.Context(),
			channelID,
			identity.Username,
			clientMessageID,
		); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		} else if found {
			go s.fanoutChatMessageToLocalMembers(channelID, identity.Username, messageText, len(fileIDs) > 0, existing.ID, existing.CreateAt, clientMessageID)
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":      true,
				"deduped": true,
				"post": map[string]any{
					"id":            existing.ID,
					"create_at":     existing.CreateAt,
					"root_id":       existing.RootID,
					"client_msg_id": clientMessageID,
				},
			})
			return
		}
	}
	message, err := s.store.Send(r.Context(), MessageRecord{
		ChannelID: channelID,
		Username:  identity.Username,
		Message:   messageText,
		RootID:    stringFrom(body, "root_id"),
		FileIDs:   fileIDs,
		Props:     messageProps,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	go s.fanoutChatMessageToLocalMembers(channelID, identity.Username, messageText, len(fileIDs) > 0, message.ID, message.CreateAt, clientMessageID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "post": map[string]any{"id": message.ID, "create_at": message.CreateAt, "root_id": message.RootID, "client_msg_id": clientMessageID}})
}

func (s *Service) handleChannels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "channels": []any{}, "need_relogin": true})
		return
	}
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			errPayload["channels"] = []any{}
			writeJSON(w, http.StatusOK, errPayload)
			return
		}

		timing := newStageTimer()
		fastKey := channelsFastKey(identity)
		version := s.channelsVersion(r.Context(), client)
		timing.mark("version")
		if s.channelsFast().TryNotModified(w, r, fastKey, version) {
			return
		}
		r = r.WithContext(etagjson.WithDegradeTracking(r.Context()))
		summary, err := client.channelsSummary(r.Context(), s.config.MattermostBotUserID)
		timing.mark("summary")
		if err != nil {
			payload := mattermostErrorPayload(err)
			payload["channels"] = []any{}
			writeJSON(w, http.StatusOK, payload)
			return
		}

		names, nErr := s.store.ChannelDisplayNames(r.Context())
		if nErr != nil {
			etagjson.MarkDegraded(r.Context())
		}
		if nErr == nil && len(names) > 0 {
			for i := range summary.Channels {
				if dn, ok := names[summary.Channels[i].ID]; ok && strings.TrimSpace(dn) != "" {
					summary.Channels[i].DisplayName = dn
				}
			}
		}
		summary, err = s.resolveChannelPeers(r.Context(), summary, identity.Username, mmIdentity.UID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "channels": []any{}})
			return
		}
		timing.mark("peers")
		memo := newChannelAccessMemo()
		summary = s.filterMattermostChannelSummary(r.Context(), client, summary, identity.Username, mmIdentity.UID, memo)
		timing.mark("filter")
		if summary, err = s.filterPublicChannelsForCompany(r.Context(), identity.Username, summary); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary", "channels": []any{}})
			return
		}
		viewer := identity
		viewer.UID = firstString(mmIdentity.UID, identity.UID)
		summary = s.annotateCrossCompanyReadOnly(r.Context(), viewer, summary, func(channelID string) ([]string, error) {
			profiles, err := memo.channelMembers(r.Context(), client, channelID)
			return mattermostProfileUsernames(profiles), err
		})
		timing.mark("boundary")
		if !s.fillChannelLastPostPreviews(r.Context(), &summary) {
			etagjson.MarkDegraded(r.Context())
		}
		timing.mark("preview")
		if etagjson.Degraded(r.Context()) {
			version = ""
		}
		timing.write(w)
		s.channelsFast().WriteRemembered(w, r, http.StatusOK, summary, fastKey, version, time.Time{})
		return
	}
	summary, err := s.store.ListChannels(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "channels": []any{}})
		return
	}
	summary, err = s.resolveChannelPeers(r.Context(), summary, identity.Username, "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "channels": []any{}})
		return
	}
	summary = s.annotateCrossCompanyReadOnly(r.Context(), identity, summary, func(channelID string) ([]string, error) {
		return s.store.ChannelMembers(r.Context(), channelID)
	})
	writeJSONWithETag(w, r, http.StatusOK, summary)
}

func (s *Service) handleChannelsNested(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/channels/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	switch {
	case rest == "bindings" && r.Method == http.MethodPut:
		s.chatAdminOnly(s.handleChannelBindings)(w, r)
	case rest == "bindings" && r.Method == http.MethodGet:
		s.chatAdminOnly(s.handleChannelBindings)(w, r)
	case rest == "create" && r.Method == http.MethodPost:
		s.chatAdminOnly(s.handleChannelCreate)(w, r)
	case strings.HasSuffix(rest, "/rename") && r.Method == http.MethodPost:
		channelID := strings.TrimSuffix(rest, "/rename")
		identity, ok := s.signedSessionIdentity(w, r)
		if !ok {
			return
		}
		if !s.chatAdminSessionAllowed(r.Context(), identity) {
			settings, err := s.store.GroupSettings(r.Context(), channelID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if settings.OwnerUsername != normalizeUsername(identity.Username) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "chat.channel.manage required"})
				return
			}
		}
		s.handleChannelRename(w, r, channelID)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func (s *Service) handleTeam(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "members": []any{}})
		return
	}
	contacts, err := s.contactsVisibleTo(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "members": []any{}})
		return
	}
	if contacts, err = s.filterContactsForCompany(r.Context(), identity, contacts); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary", "members": []any{}})
		return
	}
	members := make([]map[string]any, 0, len(contacts))
	companyOf := s.contactCompanyFields(r.Context())
	for _, contact := range contacts {
		if !contact.Active {
			continue
		}
		companyID, companyName := companyOf(contact.Username)
		members = append(members, map[string]any{
			"username":     contact.Username,
			"display_name": firstString(contact.DisplayName, contact.Username),
			"role":         firstString(contact.Role, "member"),
			"role_key":     contact.RoleKey,
			"role_label":   contact.RoleLabel,
			"position":     contact.Position,
			"department":   contact.Department,
			"company_id":   companyID,
			"company_name": companyName,
			"mm_uid":       contact.MattermostUserID,
			"is_self":      contact.Username == identity.Username,
			"active":       true,
			"status":       "active",
		})
	}
	sortContactsByUsername(members)
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "count": len(members)})
}

func (s *Service) handleMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "members": []any{}})
		return
	}
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required", "members": []any{}})
		return
	}
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			errPayload["members"] = []any{}
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, mmIdentity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error(), "members": []any{}})
			return
		}
		users, err := client.channelMembers(r.Context(), channelID)
		if err != nil {
			payload := mattermostErrorPayload(err)
			payload["members"] = []any{}
			writeJSON(w, http.StatusOK, payload)
			return
		}
		self := normalizeUsername(identity.Username)
		isMember := false
		for _, user := range users {
			if normalizeUsername(user.Username) == self {
				isMember = true
				break
			}
		}
		if !isMember {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "not a channel member", "members": []any{}})
			return
		}

		settings, err := s.store.GroupSettings(r.Context(), channelID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "members": []any{}})
			return
		}
		profiles := map[string]ContactRecord{}
		if contacts, err := s.contactsVisibleTo(r.Context(), identity.Username); err == nil {
			for _, contact := range contacts {
				profiles[normalizeUsername(contact.Username)] = contact
			}
		}
		_, strictScope := s.people.(ScopedContactDirectory)
		members := make([]map[string]any, 0, len(users))
		scopeViolation := false
		for _, user := range users {
			username := normalizeUsername(user.Username)
			if username == "" {
				continue
			}
			if strictScope && username != self && !user.IsBot && strings.TrimSpace(user.ID) != strings.TrimSpace(s.config.MattermostBotUserID) && profiles[username].Username == "" {
				shared, shareErr := s.contactSharesScope(r.Context(), identity.Username, username)
				if shareErr != nil || !shared {
					scopeViolation = true
					continue
				}
			}
			contact, found := profiles[username]
			displayName := firstString(user.DisplayName, user.Username)
			email := strings.TrimSpace(user.Email)
			role := "member"
			roleKey, roleLabel := "member", platformauthz.RoleLabel("member", nil)
			position := ""
			department := ""
			active := true
			if found {
				displayName = firstString(contact.DisplayName, displayName, username)
				email = firstString(contact.Email, email)
				role = firstString(contact.Role, "member")
				roleKey, roleLabel = contact.RoleKey, contact.RoleLabel
				position = contact.Position
				department = contact.Department
				active = contact.Active
			}
			members = append(members, map[string]any{
				"username":     username,
				"display_name": displayName,
				"email":        email,
				"role":         role,
				"role_key":     roleKey,
				"role_label":   roleLabel,
				"position":     position,
				"department":   department,
				"mm_uid":       strings.TrimSpace(user.ID),
				"has_mm":       true,
				"is_self":      username == self,
				"is_owner":     username == settings.OwnerUsername,
				"active":       active,
				"status":       employeeContactStatus(active),
			})
		}
		if scopeViolation {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error(), "members": []any{}})
			return
		}
		sortContactsByDisplayName(members)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                        true,
			"members":                   members,
			"count":                     len(members),
			"owner_username":            settings.OwnerUsername,
			"announcement":              settings.Announcement,
			"is_owner":                  self == settings.OwnerUsername,
			"announcement_version":      settings.AnnouncementVersion,
			"announcement_updated_at":   settings.AnnouncementUpdatedAt,
			"announcement_is_read":      containsUsername(settings.AnnouncementReadBy, self),
			"announcement_read_count":   len(uniqueUsernames(settings.AnnouncementReadBy)),
			"announcement_member_count": len(members),
		})
		return
	}
	usernames, err := s.store.ChannelMembers(r.Context(), channelID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "members": []any{}})
		return
	}
	if !containsUsername(usernames, identity.Username) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not a channel member", "members": []any{}})
		return
	}

	settings, err := s.store.GroupSettings(r.Context(), channelID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "members": []any{}})
		return
	}
	type memberProfile struct {
		display, role, roleKey, roleLabel, position, dept, mmuid string
		active                                                   bool
	}
	profiles := map[string]memberProfile{}
	if contacts, e := s.contactsVisibleTo(r.Context(), identity.Username); e == nil {
		for _, contact := range contacts {
			profiles[normalizeUsername(contact.Username)] = memberProfile{
				display:   firstString(contact.DisplayName, contact.Username),
				role:      firstString(contact.Role, "member"),
				roleKey:   contact.RoleKey,
				roleLabel: contact.RoleLabel,
				position:  contact.Position,
				dept:      contact.Department,
				mmuid:     contact.MattermostUserID,
				active:    contact.Active,
			}
		}
	}
	self := normalizeUsername(identity.Username)
	_, strictScope := s.people.(ScopedContactDirectory)
	members := make([]map[string]any, 0, len(usernames))
	scopeViolation := false
	for _, uname := range usernames {
		key := normalizeUsername(uname)
		p, has := profiles[key]
		if strictScope && key != self && !has {
			shared, shareErr := s.contactSharesScope(r.Context(), identity.Username, key)
			if shareErr != nil || !shared {
				scopeViolation = true
				continue
			}
		}
		member := map[string]any{
			"username":     uname,
			"display_name": uname,
			"role":         "member",
			"role_key":     "member",
			"role_label":   platformauthz.RoleLabel("member", nil),
			"is_self":      key == self,
			"is_owner":     key == settings.OwnerUsername,
			"active":       true,
			"status":       "active",
		}
		if has {
			member["display_name"] = p.display
			member["role"] = p.role
			member["role_key"] = p.roleKey
			member["role_label"] = p.roleLabel
			member["position"] = p.position
			member["department"] = p.dept
			member["mm_uid"] = p.mmuid
			member["active"] = p.active
			member["status"] = employeeContactStatus(p.active)
		}
		members = append(members, member)
	}
	if scopeViolation {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": errChannelScopeUnavailable.Error(), "members": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"members": members, "count": len(members),
		"owner_username": settings.OwnerUsername, "announcement": settings.Announcement,
		"is_owner":                  self == settings.OwnerUsername,
		"announcement_version":      settings.AnnouncementVersion,
		"announcement_updated_at":   settings.AnnouncementUpdatedAt,
		"announcement_is_read":      containsUsername(settings.AnnouncementReadBy, self),
		"announcement_read_count":   len(uniqueUsernames(settings.AnnouncementReadBy)),
		"announcement_member_count": len(members),
	})
}

func (s *Service) handleGroupSettings(w http.ResponseWriter, r *http.Request) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	announcement := strings.TrimSpace(stringFrom(body, "announcement"))
	newOwner := normalizeUsername(stringFrom(body, "owner_username"))
	markRead := boolFromAny(body["mark_read"])
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	if len([]rune(announcement)) > 1000 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "群公告不能超过 1000 字"})
		return
	}
	if markRead {
		if !s.groupMemberExists(w, r, channelID, identity.Username) {
			return
		}
		settings, err := s.store.MarkGroupAnnouncementRead(r.Context(), channelID, identity.Username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, groupSettingsResponse(settings, identity.Username, 0))
		return
	}

	settingsPolicy := groupOwnerMemberFallback
	if newOwner != "" {
		settingsPolicy = groupOwnerStrict
	}
	if !s.requireGroupOwner(w, r, channelID, identity.Username, settingsPolicy) {
		return
	}
	if newOwner != "" {
		if !s.groupMemberExists(w, r, channelID, newOwner) {
			return
		}
		settings, err := s.store.UpdateGroupOwner(r.Context(), channelID, newOwner)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "owner_username": settings.OwnerUsername, "announcement": settings.Announcement})
		return
	}
	settings, err := s.store.UpdateGroupAnnouncement(r.Context(), channelID, announcement)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, groupSettingsResponse(settings, identity.Username, 0))
}

func groupSettingsResponse(settings GroupSettings, username string, memberCount int) map[string]any {
	readBy := uniqueUsernames(settings.AnnouncementReadBy)
	return map[string]any{
		"ok": true, "owner_username": settings.OwnerUsername, "announcement": settings.Announcement,
		"announcement_version":    settings.AnnouncementVersion,
		"announcement_updated_at": settings.AnnouncementUpdatedAt,
		"announcement_is_read":    containsUsername(readBy, username),
		"announcement_read_count": len(readBy), "announcement_member_count": memberCount,
	}
}

func (s *Service) groupMemberExists(w http.ResponseWriter, r *http.Request, channelID string, username string) bool {
	if s.mattermostEnabled() {
		client, identity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return false
		}
		if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, identity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
			return false
		}
		users, err := client.channelMembers(r.Context(), channelID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return false
		}
		for _, user := range users {
			if normalizeUsername(user.Username) == normalizeUsername(username) {
				return true
			}
		}
	} else {
		members, err := s.store.ChannelMembers(r.Context(), channelID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return false
		}
		if containsUsername(members, username) {
			return true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"error": "新群主必须是群成员"})
	return false
}

type groupOwnerPolicy int

const (
	groupOwnerMemberFallback groupOwnerPolicy = iota

	groupOwnerStrict
)

func (s *Service) requireGroupOwner(w http.ResponseWriter, r *http.Request, channelID string, username string, policy groupOwnerPolicy) bool {
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return false
		}
		if strings.TrimSpace(mmIdentity.UID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "no mm uid in session"})
			return false
		}
		if err := client.verifyMembership(r.Context(), channelID, mmIdentity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, mattermostErrorPayload(err))
			return false
		}
		if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, username, mmIdentity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
			return false
		}
	} else if !s.requireLocalChannelMember(w, r, username, channelID) {
		return false
	}
	settings, err := s.store.GroupSettings(r.Context(), channelID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return false
	}
	if settings.OwnerUsername == "" {
		if policy == groupOwnerMemberFallback {

			return true
		}
		identity, ok := s.sessionIdentity(r)
		if ok && chatHasRole(identity.Roles, "system_admin") {
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": "该群没有群主,无法执行此操作。请联系管理员先指定群主。"})
		return false
	}
	if settings.OwnerUsername != normalizeUsername(username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "只有群主可以执行此操作"})
		return false
	}
	return true
}

func colleaguesIncludeSelf(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Service) handleColleagues(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "members": []any{}})
		return
	}

	includeInactive := colleaguesIncludeSelf(r.URL.Query().Get("include_inactive"))
	loadContacts := s.contactsVisibleTo
	if includeInactive {
		loadContacts = s.contactsVisibleToIncludingInactive
	}
	contacts, err := loadContacts(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "members": []any{}})
		return
	}
	if contacts, err = s.filterContactsForCompany(r.Context(), identity, contacts); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary", "members": []any{}})
		return
	}

	includeSelf := colleaguesIncludeSelf(r.URL.Query().Get("include_self"))

	members := make([]map[string]any, 0, len(contacts))
	companyOf := s.contactCompanyFields(r.Context())
	for _, contact := range contacts {
		if !colleagueListed(contact, identity.Username, includeSelf, includeInactive) {
			continue
		}
		companyID, companyName := companyOf(contact.Username)
		members = append(members, map[string]any{
			"username":     contact.Username,
			"display_name": firstString(contact.DisplayName, contact.Username),
			"role":         firstString(contact.Role, "member"),
			"role_key":     contact.RoleKey,
			"role_label":   contact.RoleLabel,
			"position":     contact.Position,
			"department":   contact.Department,
			"company_id":   companyID,
			"company_name": companyName,
			"email":        contact.Email,
			"mm_uid":       contact.MattermostUserID,
			"has_mm":       contact.MattermostUserID != "",
			"active":       contact.Active,
			"status":       employeeContactStatus(contact.Active),
		})
	}
	sortContactsByDisplayName(members)
	writeJSONWithETag(w, r, http.StatusOK, map[string]any{"members": members, "count": len(members)})
}

func colleagueListed(contact ContactRecord, viewer string, includeSelf, includeInactive bool) bool {
	if !contact.Active && !includeInactive {
		return false
	}
	if contact.Username == viewer && !includeSelf {
		return false
	}
	return true
}

func employeeContactStatus(active bool) string {
	if active {
		return "active"
	}
	return "disabled"
}

func (s *Service) handleDirectWith(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	target := normalizeUsername(stringFrom(body, "username"))
	if target == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "username required"})
		return
	}
	if target == identity.Username {
		writeJSON(w, http.StatusOK, map[string]any{"error": "不能跟自己 DM"})
		return
	}
	contact, found, err := s.contactVisibleTo(r.Context(), identity.Username, target)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "没有这个员工"})
		return
	}
	if companyGateFailed(w, s.ensureSameCompany(r.Context(), identity, contact.Username), "不能与其他公司的人发起私聊") {
		return
	}
	if !contact.Active {
		writeJSON(w, http.StatusOK, map[string]any{"error": "该员工已离职"})
		return
	}
	if s.mattermostEnabled() {
		client, identity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if strings.TrimSpace(identity.UID) == "" || strings.TrimSpace(contact.MattermostUserID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "Mattermost 用户 ID 缺失"})
			return
		}
		channel, err := client.directChannel(r.Context(), identity.UID, contact.MattermostUserID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"channel_id":   channel.ID,
			"target_uid":   contact.MattermostUserID,
			"display_name": firstString(contact.DisplayName, contact.Username),
			"channel":      channel,
		})
		return
	}
	channel, err := s.store.EnsureDirect(r.Context(), identity.Username, target)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"channel_id":   channel.ID,
		"target_uid":   contact.MattermostUserID,
		"display_name": firstString(contact.DisplayName, contact.Username),
		"channel":      channel,
	})
}

func (s *Service) handleGroup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	if s.restrictionFor(r.Context(), identity.Username).NoCreateGroup {
		writeJSON(w, http.StatusOK, map[string]any{"error": "管理员已限制你创建群聊"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	requested := uniqueUsernames(stringSliceFrom(body, "usernames"))
	if containsUsername(requested, identity.Username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "新建群聊时不用再选自己"})
		return
	}
	if len(requested) < 2 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "群聊至少需要选择 2 位同事，总人数 3 人"})
		return
	}
	contacts := make([]ContactRecord, 0, len(requested))
	memberUIDs := []string{}
	for _, username := range requested {
		contact, found, err := s.contactVisibleTo(r.Context(), identity.Username, username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			writeJSON(w, http.StatusOK, map[string]any{"error": "没有这个员工：@" + username})
			return
		}
		if companyGateFailed(w, s.ensureSameCompany(r.Context(), identity, contact.Username), "不能把其他公司的人拉进群聊：@"+username) {
			return
		}
		if !contact.Active {
			writeJSON(w, http.StatusOK, map[string]any{"error": "@" + username + " 已离职，不能拉进群聊"})
			return
		}
		if s.mattermostEnabled() && strings.TrimSpace(contact.MattermostUserID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "@" + username + " 缺少 Mattermost 用户 ID"})
			return
		}
		contacts = append(contacts, contact)
		memberUIDs = append(memberUIDs, contact.MattermostUserID)
	}
	if s.mattermostEnabled() {
		client, identity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if strings.TrimSpace(identity.UID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "no mm uid in session"})
			return
		}
		names := make([]string, 0, len(contacts))
		for _, contact := range contacts {
			names = append(names, firstString(contact.DisplayName, contact.Username))
		}
		totalMembers := len(requested) + 1

		teamID := s.mattermostTeamFor(r.Context(), identity.Username)
		if teamID == "" && totalMembers <= 8 {
			channel, err := client.groupChannel(r.Context(), append([]string{identity.UID}, memberUIDs...))
			if err != nil {
				writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
				return
			}
			_, _ = s.store.EnsureGroupOwner(r.Context(), channel.ID, identity.Username)
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":               true,
				"channel_id":       channel.ID,
				"kind":             "group",
				"display_name":     firstString(channel.DisplayName, strings.Join(names, "、")),
				"member_usernames": append([]string{identity.Username}, requested...),
				"total_members":    totalMembers,
				"channel":          channel,
			})
			return
		}
		if teamID == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "人数超过 8 人需要建频道，但服务器未配置 JCLAW_MM_TEAM_ID，暂时建不了大群"})
			return
		}
		displayName := groupLargeDisplayName(names, totalMembers)
		channelName := "g-" + strconv.FormatInt(time.Now().UnixMilli(), 36) + "-" + randomChatHex(3)
		channel, err := client.privateChannel(r.Context(), teamID, channelName, displayName)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		_, _ = s.store.EnsureGroupOwner(r.Context(), channel.ID, identity.Username)
		failed := []string{}
		for idx, memberUID := range memberUIDs {
			if err := client.addChannelMember(r.Context(), channel.ID, memberUID); err != nil {
				failed = append(failed, requested[idx])
			}
		}
		added := []string{}
		failedSet := map[string]struct{}{}
		for _, username := range failed {
			failedSet[username] = struct{}{}
		}
		for _, username := range requested {
			if _, ok := failedSet[username]; !ok {
				added = append(added, username)
			}
		}
		response := map[string]any{
			"ok":               true,
			"channel_id":       channel.ID,
			"kind":             "channel",
			"display_name":     firstString(channel.DisplayName, displayName),
			"member_usernames": append([]string{identity.Username}, added...),
			"total_members":    len(added) + 1,
			"failed_usernames": failed,
			"channel":          channel,
		}
		if len(failed) > 0 {
			response["warning"] = groupFailedWarning(failed)
		}
		writeJSON(w, http.StatusOK, response)
		return
	}
	channel, err := s.store.EnsureGroup(r.Context(), identity.Username, requested)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	_, _ = s.store.EnsureGroupOwner(r.Context(), channel.ID, identity.Username)
	names := make([]string, 0, len(contacts))
	for _, contact := range contacts {
		names = append(names, firstString(contact.DisplayName, contact.Username))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"channel_id":       channel.ID,
		"display_name":     firstString(channel.DisplayName, strings.Join(names, "、")),
		"member_usernames": append([]string{identity.Username}, requested...),
		"total_members":    len(requested) + 1,
		"channel":          channel,
	})
}

func (s *Service) handleGroupMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	action := strings.ToLower(strings.TrimSpace(firstString(stringFrom(body, "action"), stringFrom(body, "op"))))
	usernames := uniqueUsernames(stringSliceFrom(body, "usernames"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	if action != "add" && action != "remove" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "action must be add or remove"})
		return
	}
	if len(usernames) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"error": "usernames required"})
		return
	}
	if action == "add" && containsUsername(usernames, identity.Username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "不用把自己再加进群"})
		return
	}
	if !s.requireGroupOwner(w, r, channelID, identity.Username, groupOwnerMemberFallback) {
		return
	}
	if s.mattermostEnabled() {
		s.handleMattermostGroupMembers(w, r, channelID, action, usernames)
		return
	}
	if !s.requireLocalChannelMember(w, r, identity.Username, channelID) {
		return
	}
	contacts, ok := s.resolveGroupMemberContacts(w, r, usernames, action == "add", false)
	if !ok {
		return
	}
	targets := contactUsernames(contacts)
	var changed []string
	var err error
	if action == "add" {
		changed, err = s.store.AddMembers(r.Context(), channelID, targets)
	} else {
		changed, err = s.store.RemoveMembers(r.Context(), channelID, targets)
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	members, _ := s.store.ChannelMembers(r.Context(), channelID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"channel_id":        channelID,
		"action":            action,
		"changed_usernames": changed,
		"member_usernames":  members,
		"count":             len(members),
	})
}

func (s *Service) handleMattermostGroupMembers(w http.ResponseWriter, r *http.Request, channelID string, action string, usernames []string) {
	client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
	if !ok {
		writeJSON(w, http.StatusOK, errPayload)
		return
	}
	if strings.TrimSpace(mmIdentity.UID) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no mm uid in session"})
		return
	}
	if err := client.verifyMembership(r.Context(), channelID, mmIdentity.UID); err != nil {
		payload := mattermostErrorPayload(err)
		payload["error"] = firstString(stringFrom(payload, "error"), "你不是该群成员")
		writeJSON(w, http.StatusOK, payload)
		return
	}
	channel, err := client.channel(r.Context(), channelID)
	if err != nil {
		writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
		return
	}
	if strings.EqualFold(channel.Type, "D") {
		writeJSON(w, http.StatusOK, map[string]any{"error": "直接消息不能管理成员"})
		return
	}
	contacts, ok := s.resolveGroupMemberContacts(w, r, usernames, action == "add", true)
	if !ok {
		return
	}
	if action == "remove" {
		users, err := client.channelMembers(r.Context(), channelID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		removeUIDs := map[string]struct{}{}
		for _, contact := range contacts {
			removeUIDs[strings.TrimSpace(contact.MattermostUserID)] = struct{}{}
		}
		remaining := 0
		for _, user := range users {
			if _, drop := removeUIDs[strings.TrimSpace(user.ID)]; !drop {
				remaining++
			}
		}
		if remaining == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"error": "群聊至少保留 1 位成员，解散请使用解散群"})
			return
		}
	}
	legacyUpgraded, err := s.upgradeLegacyMattermostGroup(r.Context(), client, channel, mmIdentity.Username)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "历史群升级失败：" + mattermostErrorMessage(err)})
		return
	}
	changed := []string{}
	failed := []string{}
	var lastErr error
	for _, contact := range contacts {
		var err error
		if action == "add" {
			err = client.addChannelMember(r.Context(), channelID, strings.TrimSpace(contact.MattermostUserID))
		} else {
			err = client.removeChannelMember(r.Context(), channelID, strings.TrimSpace(contact.MattermostUserID))
		}
		if err != nil {
			lastErr = err
			failed = append(failed, contact.Username)
			continue
		}
		changed = append(changed, contact.Username)
	}
	if len(changed) == 0 && lastErr != nil {
		message := mattermostErrorMessage(lastErr)
		writeJSON(w, http.StatusOK, map[string]any{"error": message, "failed_usernames": failed, "legacy_upgraded": legacyUpgraded})
		return
	}
	response := map[string]any{
		"ok":                true,
		"channel_id":        channelID,
		"action":            action,
		"changed_usernames": changed,
		"failed_usernames":  failed,
		"legacy_upgraded":   legacyUpgraded,
	}
	if len(failed) > 0 {
		response["warning"] = groupFailedWarning(failed)
	} else if legacyUpgraded {
		response["warning"] = "历史群已升级为可管理群"
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Service) handleGroupDisband(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	if !s.requireGroupOwner(w, r, channelID, identity.Username, groupOwnerStrict) {
		return
	}
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		if strings.TrimSpace(mmIdentity.UID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "no mm uid in session"})
			return
		}
		if err := client.verifyMembership(r.Context(), channelID, mmIdentity.UID); err != nil {
			payload := mattermostErrorPayload(err)
			payload["error"] = firstString(stringFrom(payload, "error"), "你不是该群成员")
			writeJSON(w, http.StatusOK, payload)
			return
		}
		channel, err := client.channel(r.Context(), channelID)
		if err != nil {
			writeJSON(w, http.StatusOK, mattermostErrorPayload(err))
			return
		}
		if strings.EqualFold(channel.Type, "D") {
			writeJSON(w, http.StatusOK, map[string]any{"error": "直接消息不能解散"})
			return
		}
		if strings.EqualFold(channel.Type, "G") {
			if _, err := s.upgradeLegacyMattermostGroup(r.Context(), client, channel, mmIdentity.Username); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{"error": "历史群升级失败：" + mattermostErrorMessage(err)})
				return
			}
			if err := client.archiveChannel(r.Context(), channelID); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{"error": mattermostErrorMessage(err), "legacy_upgraded": true})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channel_id": channelID, "disbanded": true, "legacy_upgraded": true})
			return
		}
		if err := client.archiveChannel(r.Context(), channelID); err != nil {
			message := mattermostErrorMessage(err)
			writeJSON(w, http.StatusOK, map[string]any{"error": message})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channel_id": channelID, "disbanded": true})
		return
	}
	if !s.requireLocalChannelMember(w, r, identity.Username, channelID) {
		return
	}
	if err := s.store.DisbandChannel(r.Context(), channelID); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "channel_id": channelID, "disbanded": true})
}

func (s *Service) upgradeLegacyMattermostGroup(ctx context.Context, client mattermostUserClient, channel mattermostChannel, actor string) (bool, error) {
	if !strings.EqualFold(channel.Type, "G") {
		return false, nil
	}

	teamID := s.mattermostTeamFor(ctx, actor)
	if teamID == "" {
		return false, errors.New("服务器未配置 Mattermost 团队")
	}
	displayName := strings.TrimSpace(channel.DisplayName)
	if displayName == "" {
		users, err := client.channelMembers(ctx, channel.ID)
		if err == nil {
			names := make([]string, 0, len(users))
			for _, user := range users {
				names = append(names, firstString(user.DisplayName, user.Username))
			}
			displayName = groupLargeDisplayName(names, len(names))
		}
	}
	displayName = firstString(displayName, "群聊")
	channelName := "jclaw-group-" + strings.ToLower(strings.TrimSpace(channel.ID))
	if len(channelName) > 64 {
		channelName = channelName[:64]
	}
	if _, err := client.convertGroupToPrivateChannel(ctx, channel.ID, teamID, channelName, displayName); err != nil {

		current, lookupErr := client.channel(ctx, channel.ID)
		if lookupErr != nil || !strings.EqualFold(current.Type, "P") {
			return false, err
		}
	}
	return true, nil
}

func groupLargeDisplayName(names []string, totalMembers int) string {
	displayName := ""
	if len(names) > 0 {
		limit := len(names)
		if limit > 3 {
			limit = 3
		}
		displayName = strings.Join(names[:limit], "、")
		if len(names) > 3 {
			displayName += " 等 " + strconv.Itoa(totalMembers) + " 人"
		}
	}
	if displayName == "" {
		displayName = strconv.Itoa(totalMembers) + " 人群聊"
	}
	if len([]rune(displayName)) <= 60 {
		return displayName
	}
	return string([]rune(displayName)[:60])
}

func groupFailedWarning(failed []string) string {
	names := make([]string, 0, len(failed))
	for _, username := range failed {
		username = normalizeUsername(username)
		if username != "" {
			names = append(names, "@"+username)
		}
	}
	return "有 " + strconv.Itoa(len(names)) + " 位没加成功：" + strings.Join(names, "、")
}

func (s *Service) handleUnreadSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "total_unread": 0, "total_mentions": 0, "need_relogin": true})
		return
	}
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			errPayload["total_unread"] = 0
			errPayload["total_mentions"] = 0
			writeJSON(w, http.StatusOK, errPayload)
			return
		}
		summary, err := client.channelsSummary(r.Context(), s.config.MattermostBotUserID)
		if err != nil {
			payload := mattermostErrorPayload(err)
			payload["total_unread"] = 0
			payload["total_mentions"] = 0
			writeJSON(w, http.StatusOK, payload)
			return
		}
		summary, err = s.resolveChannelPeers(r.Context(), summary, identity.Username, mmIdentity.UID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "total_unread": 0, "total_mentions": 0})
			return
		}
		summary = s.filterMattermostChannelSummary(r.Context(), client, summary, identity.Username, mmIdentity.UID, newChannelAccessMemo())

		if summary, err = s.filterPublicChannelsForCompany(r.Context(), identity.Username, summary); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not verify company boundary", "total_unread": 0, "total_mentions": 0})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": summary.Count, "total_unread": summary.TotalUnread, "total_mentions": summary.TotalMentions})
		return
	}
	summary, err := s.store.ListChannels(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "total_unread": 0, "total_mentions": 0})
		return
	}
	summary, err = s.resolveChannelPeers(r.Context(), summary, identity.Username, "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "total_unread": 0, "total_mentions": 0})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": summary.Count, "total_unread": summary.TotalUnread, "total_mentions": summary.TotalMentions})
}

func (s *Service) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "no session"})
		return
	}
	body, valid := readJSONMap(w, r)
	if !valid {
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	if s.mattermostEnabled() {
		client, mmIdentity, errPayload, ok := s.mattermostClientForRequest(r)
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": errPayload["error"]})
			return
		}
		if err := s.ensureMattermostChannelIDAccessible(r.Context(), client, channelID, identity.Username, mmIdentity.UID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if err := client.markRead(r.Context(), channelID); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := s.ensureLocalChannelWritable(r.Context(), identity.Username, channelID); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := s.store.MarkRead(r.Context(), identity.Username, channelID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func readJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return nil, false
	}
	return body, true
}

func stringFrom(body map[string]any, key string) string {
	if body == nil || body[key] == nil {
		return ""
	}
	if value, ok := body[key].(string); ok {
		return value
	}
	return ""
}

func stringSliceFrom(body map[string]any, key string) []string {
	value := body[key]
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func containsUsername(values []string, username string) bool {
	username = normalizeUsername(username)
	for _, value := range values {
		if normalizeUsername(value) == username {
			return true
		}
	}
	return false
}

func (s *Service) requireLocalChannelMember(w http.ResponseWriter, r *http.Request, username string, channelID string) bool {
	members, err := s.store.ChannelMembers(r.Context(), channelID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return false
	}
	if !containsUsername(members, username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "你不是该群成员"})
		return false
	}
	return true
}

func (s *Service) resolveGroupMemberContacts(w http.ResponseWriter, r *http.Request, usernames []string, requireActive bool, requireMattermost bool) ([]ContactRecord, bool) {
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "no session"})
		return nil, false
	}
	contacts := make([]ContactRecord, 0, len(usernames))
	for _, username := range uniqueUsernames(usernames) {
		contact, found, err := s.contactVisibleTo(r.Context(), identity.Username, username)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return nil, false
		}
		if !found {
			writeJSON(w, http.StatusOK, map[string]any{"error": "没有这个员工：@" + username})
			return nil, false
		}
		if requireActive && companyGateFailed(w, s.ensureSameCompany(r.Context(), identity, contact.Username), "不能把其他公司的人拉进群聊：@"+username) {
			return nil, false
		}
		if requireActive && !contact.Active {
			writeJSON(w, http.StatusOK, map[string]any{"error": "@" + username + " 已离职，不能拉进群聊"})
			return nil, false
		}
		if requireMattermost && strings.TrimSpace(contact.MattermostUserID) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "@" + username + " 缺少 Mattermost 用户 ID"})
			return nil, false
		}
		contacts = append(contacts, contact)
	}
	return contacts, true
}

func contactUsernames(contacts []ContactRecord) []string {
	out := make([]string, 0, len(contacts))
	for _, contact := range contacts {
		if username := normalizeUsername(contact.Username); username != "" {
			out = append(out, username)
		}
	}
	return out
}

func sortContactsByUsername(values []map[string]any) {
	sort.Slice(values, func(i, j int) bool {
		return stringFrom(values[i], "username") < stringFrom(values[j], "username")
	})
}

func sortContactsByDisplayName(values []map[string]any) {
	sort.Slice(values, func(i, j int) bool {
		left := firstString(stringFrom(values[i], "display_name"), stringFrom(values[i], "username"))
		right := firstString(stringFrom(values[j], "display_name"), stringFrom(values[j], "username"))
		if left == right {
			return stringFrom(values[i], "username") < stringFrom(values[j], "username")
		}
		return left < right
	})
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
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

func envBool(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "yes") || strings.EqualFold(value, "on")
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	if d, err := time.ParseDuration(value); err == nil && d > 0 {
		return d
	}
	if n, err := strconv.Atoi(value); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return fallback
}

func splitCSV(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
	}
	return out
}
