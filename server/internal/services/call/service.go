package call

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
)

type Config struct {
	Environment                  string
	Addr                         string
	SessionSecret                string
	CallsBridgeToken             string
	LiveKitAPIURL                string
	LiveKitAPIKey                string
	LiveKitAPISecret             string
	LiveKitSignalURL             string
	LiveKitTokenTTL              time.Duration
	LiveKitRecordingsDir         string
	LiveKitContainerRecDir       string
	LiveKitEgressTemplateBaseURL string
	CallsRecordingStateFile      string
	RecordingMinParticipants     int
	RecordingMaxMinutes          int
	RecordingMode                string

	ASRBaseURL          string
	ASRAPIKey           string
	ASRModel            string
	TTSModel            string
	TTSVoice            string
	TTSFormat           string
	FileServiceURL      string
	FileServiceToken    string
	FileServiceActor    string
	WorkerURL           string
	EventsURL           string
	InternalEventToken  string
	PushDispatchToken   string
	MattermostAPIURL    string
	MattermostBotToken  string
	MattermostBotUserID string

	PublicBaseURL              string
	VoiceReminderCaller        string
	VoiceReminderCallerDisplay string
	VaultKey                   string
	VaultKeyFile               string
	DatabaseDriver             string
	DatabaseURL                string
}

type Service struct {
	config   Config
	store    CallStore
	realtime *pwaRealtimeHub
	db       *sql.DB

	boundary *orgboundary.Resolver

	sweepStop     chan struct{}
	sweepStopOnce sync.Once

	httpTransport http.RoundTripper

	backgroundWork sync.WaitGroup

	presenceMu sync.Mutex
	presence   map[string]callPresence

	idleSweepMu     sync.Mutex
	idleEmptySince  map[string]time.Time
	idleLastSweepAt time.Time

	callNotificationMu [64]sync.Mutex
	callRecordMu       [64]sync.Mutex
	recordingStartMu   [64]sync.Mutex

	historyCache  *ttlCache
	incomingCache *ttlCache

	historyFast *etagjson.VersionCache

	callRecordUpdater func(context.Context, CallInvite, string)
}

const defaultFileServiceURL = "http://127.0.0.1:3462"

func ConfigFromEnv() Config {
	dbConfig := database.ConfigFromEnv()
	harnessDir := firstEnv("JCLAW_CALL_HARNESS_DIR", "JCLAW_HARNESS_DIR")
	return Config{
		Environment:                  firstNonEmpty(firstEnv("JCLAW_ENV", "APP_ENV", "ENVIRONMENT"), "development"),
		Addr:                         env("JCLAW_CALL_ADDR", ":3460"),
		SessionSecret:                firstEnv("JCLAW_CALL_SESSION_SECRET", "JCLAW_AUTH_SESSION_SECRET", "DASHBOARD_SESSION_SECRET"),
		CallsBridgeToken:             firstEnv("JCLAW_CALLS_BRIDGE_SHARED_TOKEN", "CALLS_BRIDGE_SHARED_TOKEN", "CHAT_TOKEN"),
		LiveKitAPIURL:                env("LIVEKIT_API_URL", "http://127.0.0.1:7880"),
		LiveKitAPIKey:                env("LIVEKIT_API_KEY", ""),
		LiveKitAPISecret:             env("LIVEKIT_API_SECRET", ""),
		LiveKitSignalURL:             env("LIVEKIT_SIGNAL_URL", ""),
		LiveKitTokenTTL:              liveKitTTLFromEnv(),
		LiveKitRecordingsDir:         env("LIVEKIT_RECORDINGS_DIR", "/var/lib/livekit-recordings"),
		LiveKitContainerRecDir:       env("LIVEKIT_RECORDINGS_CONTAINER_DIR", "/recordings"),
		LiveKitEgressTemplateBaseURL: firstEnv("LIVEKIT_EGRESS_TEMPLATE_BASE_URL", "LIVEKIT_TEMPLATE_BASE_URL"),
		CallsRecordingStateFile:      env("JCLAW_CALL_RECORDING_STATE_FILE", filepath.Join("data", "call-recordings.json")),
		RecordingMinParticipants:     intFromEnv("PWA_MIN_RECORDING_PARTICIPANTS", 2, 1),

		RecordingMaxMinutes: intFromEnv("JCLAW_CALL_RECORDING_MAX_MINUTES", 120, 1),

		RecordingMode:              callRecordingModeFromEnv(env("JCLAW_CALL_RECORDING_MODE", recordingModeTrack)),
		ASRBaseURL:                 strings.TrimRight(env("JCLAW_ASR_BASE_URL", ""), "/"),
		ASRAPIKey:                  env("JCLAW_ASR_API_KEY", ""),
		ASRModel:                   env("JCLAW_ASR_MODEL", defaultASRModel),
		TTSModel:                   env("JCLAW_TTS_MODEL", ""),
		TTSVoice:                   env("JCLAW_TTS_VOICE", defaultTTSVoice),
		TTSFormat:                  strings.ToLower(env("JCLAW_TTS_FORMAT", defaultTTSFormat)),
		FileServiceURL:             firstNonEmpty(firstEnv("JCLAW_FILE_SERVICE_URL", "FILE_SERVICE_URL"), defaultFileServiceURL),
		FileServiceToken:           firstEnv("JCLAW_FILE_SERVICE_TOKEN", "FILE_SERVICE_TOKEN"),
		FileServiceActor:           env("JCLAW_FILE_SERVICE_ACTOR", "gateway"),
		WorkerURL:                  firstEnv("JCLAW_WORKER_URL", "WORKER_URL"),
		EventsURL:                  firstNonEmpty(firstEnv("JCLAW_EVENTS_URL", "JCLAW_EVENTS_URL"), "http://127.0.0.1:3464"),
		InternalEventToken:         firstEnv("JCLAW_INTERNAL_EVENT_TOKEN", "JCLAW_CALLS_BRIDGE_SHARED_TOKEN", "CALLS_BRIDGE_SHARED_TOKEN", "CHAT_TOKEN"),
		PushDispatchToken:          firstEnv("JCLAW_PUSH_DISPATCH_TOKEN", "JCLAW_CALL_PUSH_DISPATCH_TOKEN", "CHAT_TOKEN"),
		MattermostAPIURL:           firstEnv("JCLAW_CALL_MATTERMOST_API_URL", "JCLAW_MM_API_URL", "JCLAW_CHAT_MATTERMOST_API_URL", "JCLAW_AUTH_MATTERMOST_API_URL"),
		MattermostBotToken:         firstEnv("JCLAW_CALL_MATTERMOST_BOT_TOKEN", "MATTERMOST_BOT_TOKEN", "JCLAW_BOT_TOKEN", "MM_TOKEN"),
		MattermostBotUserID:        firstEnv("JCLAW_CALL_MATTERMOST_BOT_USER_ID", "JCLAW_BOT_USER_ID", "MATTERMOST_BOT_USER_ID"),
		PublicBaseURL:              strings.TrimRight(firstEnv("JCLAW_CALL_PUBLIC_BASE_URL", "JCLAW_PUBLIC_URL"), "/"),
		VoiceReminderCaller:        firstNonEmpty(firstEnv("JCLAW_CALL_VOICE_REMINDER_CALLER", "JCLAW_BOT_USERNAME", "JCLAW_CALL_MATTERMOST_BOT_USERNAME"), "jclaw"),
		VoiceReminderCallerDisplay: env("JCLAW_CALL_VOICE_REMINDER_CALLER_DISPLAY", "JClaw 任务提醒"),
		VaultKey:                   firstEnv("JCLAW_VAULT_KEY", "JCLAW_CALL_VAULT_KEY"),
		VaultKeyFile:               firstNonEmpty(firstEnv("JCLAW_CALL_VAULT_KEY_FILE", "JCLAW_AUTH_VAULT_KEY_FILE"), callDefaultVaultKeyFile(harnessDir)),
		DatabaseDriver:             dbConfig.Driver,
		DatabaseURL:                dbConfig.URL,
	}
}

func New(config Config) (*Service, error) {
	if config.LiveKitAPIURL == "" {
		config.LiveKitAPIURL = "http://127.0.0.1:7880"
	}
	if config.LiveKitRecordingsDir == "" {
		config.LiveKitRecordingsDir = "/var/lib/livekit-recordings"
	}
	if config.LiveKitContainerRecDir == "" {
		config.LiveKitContainerRecDir = "/recordings"
	}
	if config.CallsRecordingStateFile == "" {
		config.CallsRecordingStateFile = filepath.Join("data", "call-recordings.json")
	}
	if config.RecordingMinParticipants < 1 {
		config.RecordingMinParticipants = 2
	}
	if config.FileServiceURL == "" {
		config.FileServiceURL = defaultFileServiceURL
	}
	if config.FileServiceActor == "" {
		config.FileServiceActor = "gateway"
	}
	if config.EventsURL == "" {
		config.EventsURL = "http://127.0.0.1:3464"
	}
	if err := config.ValidateRuntimeConfig(); err != nil {
		return nil, err
	}
	var err error
	var db *sql.DB
	var store CallStore = NewMemoryCallStore()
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
		store = NewSQLCallStore(db)
	}
	if config.LiveKitTokenTTL <= 0 {
		config.LiveKitTokenTTL = 6 * time.Hour
	}
	svc := &Service{config: config, store: store, realtime: newPwaRealtimeHub(), db: db, sweepStop: make(chan struct{}),
		historyCache: newTTLCache(cacheTTLSeconds("JCLAW_CALL_HISTORY_CACHE_TTL_SECONDS", 3), 512),
		historyFast:  newCallHistoryFastCache(),

		incomingCache: newTTLCache(cacheTTLSeconds("JCLAW_CALL_INCOMING_CACHE_TTL_SECONDS", 2), 512)}

	if err := svc.migrateRecordingStateFileToDB(); err != nil {
		_ = db.Close()
		return nil, err
	}
	svc.startRingTimeoutSweeper()
	svc.startRecordingWatchdog()
	return svc, nil
}

func (s *Service) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/.well-known/jclaw-app.json", s.handleManifest)
	mux.HandleFunc("/api/call/compat", s.handleCompat)
	mux.HandleFunc("/api/pwa-call/token", s.handlePwaCallToken)
	mux.HandleFunc("/api/pwa-call/status", s.handlePwaCallStatus)
	mux.HandleFunc("/api/pwa-call/presence", s.handlePwaCallPresence)
	mux.HandleFunc("/api/pwa-call/join-request", s.handlePwaCallJoinRequest)
	mux.HandleFunc("/api/pwa-call/join-request/decide", s.handlePwaCallJoinDecision)
	mux.HandleFunc("/api/pwa-call/screen-share/status", s.handlePwaCallScreenShareStatus)
	mux.HandleFunc("/api/pwa-call/end", s.handlePwaCallEnd)
	mux.HandleFunc("/api/internal/voice-reminder/dial", s.handleVoiceReminderDial)
	mux.HandleFunc("/api/pwa-call/recording/start", s.handleRecordingStart)
	mux.HandleFunc("/api/pwa-call/recording/stop", s.handleRecordingStop)
	mux.HandleFunc("/api/pwa-call/recording/status", s.handleRecordingStatus)
	mux.HandleFunc("/api/pwa-call/realtime-transcription/token", s.handleRealtimeTranscriptionToken)
	mux.HandleFunc("/api/pwa-call/diagnostics", s.handleDiagnostics)
	mux.HandleFunc("/api/livekit/status", s.handleLiveKitStatus)
	mux.HandleFunc("/api/livekit/transcribe", s.handleLiveKitTranscribe)
	mux.HandleFunc("/api/livekit/webhook", s.handleLiveKitWebhook)
	mux.HandleFunc("/api/livekit/calls-bridge-webhook", s.handleCallsBridgeWebhook)
	mux.HandleFunc("/api/livekit/recording-file/", s.handleRecordingFile)
	mux.HandleFunc("/api/livekit/pwa-realtime-transcription/status", s.handlePwaRealtimeStatus)
	mux.HandleFunc("/api/livekit/pwa-realtime-transcription/token", s.handlePwaRealtimeToken)
	mux.HandleFunc("/api/livekit/pwa-realtime-transcription/ws", s.handlePwaRealtimeWebSocket)
	mux.HandleFunc("/api/calls-recording-bridge/status", s.handleCallsRecordingBridgeStatus)
	mux.HandleFunc("/api/livekit/pwa-call-recording/register", s.handlePwaCallRecordingRegister)
	mux.HandleFunc("/api/livekit/pwa-call-recording/start", s.handlePwaCallRecordingStart)
	mux.HandleFunc("/api/livekit/pwa-call-recording/stop", s.handlePwaCallRecordingStop)
	mux.HandleFunc("/api/livekit/pwa-call-recording/status", s.handlePwaCallRecordingStatus)
	mux.HandleFunc("/api/calls-recording-bridge/start", s.handleCallsBridgeStart)
	mux.HandleFunc("/api/calls-recording-bridge/stop", s.handleCallsBridgeStop)
	mux.HandleFunc("/api/calls/history", s.handleCallHistory)
	mux.HandleFunc("/api/calls/", s.handleCallHistoryNested)
	mux.HandleFunc("/plugins/com.mattermost.calls/calls/", s.handleMattermostCallsPlugin)
	mux.HandleFunc("/api/incoming-call/me", s.handleIncomingMe)
	mux.HandleFunc("/api/incoming-call/answer", s.handleIncomingAnswer)
	mux.HandleFunc("/api/incoming-call/dismiss", s.handleIncomingDismiss)
	mux.HandleFunc("/api/incoming-call/timeout", s.handleIncomingTimeout)
	return mux
}

func (s *Service) Close() error {

	if s.sweepStop != nil {
		s.sweepStopOnce.Do(func() { close(s.sweepStop) })
	}
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func callBaseManifest() manifest.Manifest {
	return manifest.Manifest{
		ID:          "jclaw-call",
		Name:        "JClaw Call",
		Type:        manifest.TypeAPIService,
		Version:     "0.1.0",
		Description: "Call domain facade for PWA/RN calls, incoming call control, LiveKit and recording compatibility.",
		Health:      "/healthz",
		Entry:       "/api/call/compat",
		Menus: []manifest.MenuItem{
			{Key: "call.home", Label: "通话服务", Path: "/api/call/compat", Icon: "phone", Permission: "call.use", Order: 50, UIPath: "/vue/chat", UISection: "comms"},
			{Key: "call.history", Label: "通话记录", Path: "/api/calls/history", Icon: "history", Permission: "call.use", Order: 60, UIPath: "/vue/chat", UISection: "comms"},
			{Key: "call.livekit.status", Label: "LiveKit 状态", Path: "/api/livekit/status", Icon: "radio", Permission: "call.admin", Order: 30},
			{Key: "call.recording.bridge", Label: "录制桥状态", Path: "/api/calls-recording-bridge/status", Icon: "mic", Permission: "call.recording", Order: 40},
		},
		Permissions: []manifest.Permission{
			{Key: "call.use", Label: "使用通话"},
			{Key: "call.history.read", Label: "读取本人参与的通话记录"},
			{Key: "call.recording", Label: "通话录音"},
			{Key: "call.admin", Label: "通话管理"},
		},
		API: manifest.APIContract{
			OpenAPI: "/openapi.json",
		},
		Events: manifest.EventContract{
			Publishes:  []string{"call.incoming", "call.answered", "call.dismissed", "call.ended"},
			Subscribes: []string{"push.token.updated", "mattermost.user.updated"},
		},
	}
}

func (s *Service) Manifest() manifest.Manifest {
	return manifest.LoadRuntime(callBaseManifest(), "JCLAW_CALL_MANIFEST_FILE")
}

func (s *Service) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, buildinfo.Annotate(map[string]any{
		"ok":      true,
		"service": "jclaw-call",
		"mode":    "go-call-owned",
	}))
}

func (s *Service) handleManifest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Manifest())
}

func (s *Service) handleCompat(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "jclaw-call",
		"mode":    "go-call-owned",
		"next": []string{
			"Move LiveKit token and recording bridge out of legacy gateway.",
			"Wire call.incoming events to worker APNs/FCM sender adapters.",
		},
	})
}

func (s *Service) handlePwaCallToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	timing, w := newCallTiming("token", w)
	defer timing.log()
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	timing.mark("auth")
	if !ok {
		return
	}
	username := identity.Username
	timing.username = username

	restricted := s.taskOnlyRestricted(r.Context(), username)
	timing.mark("task_only")
	if restricted {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyCallError})
		return
	}
	channelID := strings.TrimSpace(stringFrom(body, "channel_id"))
	if channelID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "channel_id required"})
		return
	}
	if !validRoomName("jclaw-" + channelID) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid channel_id"})
		return
	}
	callSessionID := strings.TrimSpace(firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")))
	participants := uniqueUsernames(append(stringSliceFrom(body, "participants"), stringSliceFrom(body, "peer_usernames")...))
	isInitiator := boolFrom(body, "is_initiator")
	timing.callSessionID = callSessionID
	timing.role = map[bool]string{true: "initiator", false: "callee"}[isInitiator]
	requestedRoom := strings.TrimSpace(firstString(stringFrom(body, "room"), stringFrom(body, "roomName")))
	room := ""
	callInvitePostID := ""
	var initiatedInvite *CallInvite
	var simultaneousInvite *CallInvite
	busyCallees := []string{}
	if isInitiator {
		if callSessionID == "" || !isUUIDLike(callSessionID) {
			callSessionID = newUUID()
		}
		timing.callSessionID = callSessionID
		room = pwaCallRoomName(channelID, callSessionID)
		if requestedRoom != "" && requestedRoom != room {
			writeJSON(w, http.StatusOK, map[string]any{"error": "room is server-assigned"})
			return
		}
		var err error
		participants, err = s.resolveInitiatorParticipants(r.Context(), r, identity, channelID, username, participants)
		timing.mark("participants")
		if err != nil {
			if errors.Is(err, errCallCrossCompany) {
				writeJSON(w, http.StatusForbidden, orgboundary.ForbiddenBody(err.Error()))
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		callerDisplay := firstString(stringFrom(body, "caller_display"), username)

		callees := withoutUsername(participants, username)
		missedBase := CallInvite{CallSessionID: callSessionID, Room: room, ChannelID: channelID, Caller: username, CallerDisplay: callerDisplay}
		presenceBusy := s.presenceBusyCallees(callees, time.Now().UTC())
		for _, callee := range callees {
			if presenceBusy[callee] != "" {
				busyCallees = append(busyCallees, callee)
			}
		}
		if len(busyCallees) > 0 && len(busyCallees) == len(callees) {
			s.recordBusyMissed(r.Context(), missedBase, busyCallees)
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "busy": true, "busy_reason": presenceBusy[busyCallees[0]], "busy_participants": busyCallees})
			return
		}
		invite, err := s.store.Create(r.Context(), CallInvite{
			CallSessionID:   callSessionID,
			Room:            room,
			ChannelID:       channelID,
			Caller:          username,
			CallerDisplay:   callerDisplay,
			Participants:    excludeUsernames(participants, busyCallees),
			SkipBusyCallees: len(callees) > 1,
		})
		timing.mark("create")
		if err != nil {
			if errors.Is(err, ErrCallBusy) {
				resolved, joined, resolveErr := s.resolveSimultaneousDirectCall(
					r.Context(), username, channelID, participants,
				)
				if resolveErr != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": resolveErr.Error()})
					return
				}
				if !joined {
					writeJSON(w, http.StatusOK, map[string]any{"ok": false, "busy": true, "busy_reason": "in_call"})
					return
				}
				invite = resolved
				simultaneousInvite = &invite
			} else {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		if simultaneousInvite == nil {
			busyCallees = uniqueUsernames(append(busyCallees, invite.BusyParticipants...))
			s.recordBusyMissed(r.Context(), missedBase, busyCallees)
		}
		callSessionID = invite.CallSessionID
		room = invite.Room
		channelID = invite.ChannelID
		participants = invite.Participants
		if simultaneousInvite == nil {
			initiatedInvite = &invite
			callInvitePostID = s.ensureCallRecord(r.Context(), invite)
			timing.mark("call_record")
		}
		timing.callSessionID = callSessionID
		s.invalidateIncoming(participants...)
	} else {
		if callSessionID == "" {
			writeJSON(w, http.StatusOK, map[string]any{"error": "call_session_id required"})
			return
		}
		history, found, err := s.store.GetHistory(r.Context(), callSessionID)
		timing.mark("history")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		participantState, participantFound, participantErr := s.store.ParticipantStatus(r.Context(), callSessionID, username)
		timing.mark("participant_status")
		if participantErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": participantErr.Error()})
			return
		}
		if participantState == "requested" {
			writeJSON(w, http.StatusAccepted, map[string]any{"ok": false, "approval_required": true, "participant_state": participantState})
			return
		}
		if !found || (!participantFound && !callHistoryIncludesUser(history, username)) || callStatusTerminal(history.Status) {
			writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", "expired": true})
			return
		}

		scopeErr := s.validateCallDomainScope(r.Context(), r, identity, history, username)
		timing.mark("scope")
		if scopeErr != nil {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "call expired or already ended", "expired": true})
			return
		}
		if history.ChannelID != channelID || (requestedRoom != "" && requestedRoom != history.RoomName) {
			writeJSON(w, http.StatusOK, map[string]any{"error": "call session mismatch"})
			return
		}
		invite, joined, err := s.store.Mark(r.Context(), callSessionID, username, "joined")
		s.invalidateIncoming(username)
		timing.mark("mark")
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
			return
		}
		if !joined {
			writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", "expired": true})
			return
		}
		room = invite.Room
		channelID = invite.ChannelID
		participants = invite.Participants
	}
	if !validRoomName(room) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "invalid call room"})
		return
	}
	livekitIdentity := randomIdentity(username)
	token, err := signLiveKitAccessToken(
		s.config.LiveKitAPIKey,
		s.config.LiveKitAPISecret,
		livekitIdentity,
		room,
		username,
		s.config.LiveKitTokenTTL,
		"microphone",
		"screen_share",
		"screen_share_audio",
	)
	timing.mark("sign")
	if err != nil {

		if initiatedInvite != nil {
			_, _, _ = s.store.End(r.Context(), callSessionID, username)
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error(), "retryable": true})
		return
	}
	if initiatedInvite != nil {
		go s.dispatchIncomingCallNotification(*initiatedInvite)
	}
	if simultaneousInvite != nil {
		s.publishCallAnswered(r.Context(), *simultaneousInvite, username)
		timing.mark("notify")
	}
	if callInvitePostID == "" {
		callInvitePostID = s.callRecordPostID(r.Context(), callSessionID)
		timing.mark("post_id")
	}

	if callSessionID != "" {
		if _, err := s.ensurePwaRecordingRegistered(r.Context(), map[string]any{
			"roomName":          room,
			"channelId":         channelID,
			"callSessionId":     callSessionID,
			"rootPostId":        callInvitePostID,
			"requesterUserId":   identity.UID,
			"requesterUsername": username,
			"invitedUsernames":  withoutUsername(participants, username),
		}, callBridgeAuth{Mode: "session", UserID: identity.UID, Username: username}); err != nil {
			log.Printf("[jclaw-call] pwa-call recording register room=%s: %v", room, err)
		}
		timing.mark("recording_register")
	}
	timing.ok = true
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                             true,
		"token":                          token,
		"signal_url":                     s.config.LiveKitSignalURL,
		"identity":                       livekitIdentity,
		"room":                           room,
		"call_session_id":                callSessionID,
		"call_invite_post_id":            callInvitePostID,
		"ttl_sec":                        int(s.config.LiveKitTokenTTL.Seconds()),
		"username":                       username,
		"call_participants":              participants,
		"recording_summary_enabled":      callSessionID != "",
		"realtime_transcription_enabled": callSessionID != "",
		"simultaneous_call_resolved":     simultaneousInvite != nil,
		"busy_participants":              busyCallees,
	})
}

func (s *Service) handlePwaCallStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	if !ok {
		return
	}
	username := identity.Username
	callSessionID := strings.TrimSpace(firstString(r.URL.Query().Get("call_session_id"), r.URL.Query().Get("callSessionId")))
	if username == "" || callSessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "call_session_id required"})
		return
	}
	history, found, err := s.store.GetHistory(r.Context(), callSessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "call not found"})
		return
	}
	if err := s.validateCallDomainScope(r.Context(), r, identity, history, username); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "call not found"})
		return
	}
	participantState, participantFound, stateErr := s.store.ParticipantStatus(r.Context(), callSessionID, username)
	if stateErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": stateErr.Error()})
		return
	}
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	channelViewer := channelID != "" && strings.EqualFold(channelID, history.ChannelID)
	if channelViewer && !participantFound {
		member, memberErr := s.isMattermostChannelMember(r.Context(), r, identity, channelID, username)
		if memberErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "unable to verify channel membership"})
			return
		}
		channelViewer = member
	}
	if !callHistoryIncludesUser(history, username) && !channelViewer {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "call not found"})
		return
	}
	active := !callStatusTerminal(history.Status)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"call_session_id":   history.ID,
		"room":              history.RoomName,
		"channel_id":        history.ChannelID,
		"status":            history.Status,
		"terminal":          callStatusTerminal(history.Status),
		"started_at":        history.StartedAt,
		"ended_at":          history.EndedAt,
		"participant_state": participantState,
		"is_participant":    participantFound,
		"is_initiator":      normalizeUsername(history.InitiatorUsername) == username,
		"can_rejoin":        active && participantFound && (participantState == "joined" || participantState == "left" || participantState == "ringing" || participantState == "invited"),
		"can_request_join":  active && (!participantFound || participantState == "declined" || participantState == "missed"),
	})
}

func (s *Service) handlePwaCallJoinRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	if !ok {
		return
	}
	username := identity.Username
	callSessionID := strings.TrimSpace(firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")))
	channelID := strings.TrimSpace(firstString(stringFrom(body, "channel_id"), stringFrom(body, "channelId")))
	if username == "" || callSessionID == "" || channelID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "call_session_id and channel_id required"})
		return
	}
	history, found, err := s.store.GetHistory(r.Context(), callSessionID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found || callStatusTerminal(history.Status) || !strings.EqualFold(channelID, history.ChannelID) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "call expired or already ended", "expired": true})
		return
	}
	if err := s.validateCallScope(r.Context(), history.InitiatorUsername, username); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not a channel member"})
		return
	}
	if _, err := s.validateCallChannelScope(r.Context(), r, identity, history.ChannelID, username); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not a channel member"})
		return
	}
	participantState, participantFound, stateErr := s.store.ParticipantStatus(r.Context(), callSessionID, username)
	if stateErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": stateErr.Error()})
		return
	}
	if participantFound && (participantState == "joined" || participantState == "left" || participantState == "ringing" || participantState == "invited") {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "approved", "can_rejoin": true})
		return
	}
	member, err := s.isMattermostChannelMember(r.Context(), r, identity, channelID, username)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "unable to verify channel membership"})
		return
	}
	if !member {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "not a channel member"})
		return
	}
	invite, requested, err := s.store.RequestJoin(r.Context(), callSessionID, username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !requested {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "join request is not available"})
		return
	}
	s.dispatchPwaCallEvent(r.Context(), []string{invite.Caller}, map[string]any{
		"kind": "call-join-requested", "room": invite.Room, "channel_id": invite.ChannelID,
		"call_session_id": invite.CallSessionID, "actor": username, "actor_display": username,
		"at": time.Now().UTC().Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "pending", "call_session_id": invite.CallSessionID})
}

func (s *Service) handlePwaCallJoinDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	if !ok {
		return
	}
	actor := identity.Username
	requester := normalizeUsername(firstString(stringFrom(body, "requester"), stringFrom(body, "username")))
	callSessionID := strings.TrimSpace(firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")))
	approved := boolFrom(body, "approved")
	if actor == "" || requester == "" || callSessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "call_session_id and requester required"})
		return
	}
	history, found, historyErr := s.store.GetHistory(r.Context(), callSessionID)
	if historyErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": historyErr.Error()})
		return
	}
	if !found || normalizeUsername(history.InitiatorUsername) != actor {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "join request cannot be decided"})
		return
	}
	if err := s.validateCallScope(r.Context(), history.InitiatorUsername, requester); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "join request cannot be decided"})
		return
	}
	if _, err := s.validateCallChannelScope(r.Context(), r, identity, history.ChannelID, actor); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "join request cannot be decided"})
		return
	}
	invite, decided, err := s.store.DecideJoin(r.Context(), callSessionID, actor, requester, approved)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !decided {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "join request cannot be decided"})
		return
	}
	kind := "call-join-declined"
	if approved {
		kind = "call-join-approved"
	}
	s.dispatchPwaCallEvent(r.Context(), []string{requester}, map[string]any{
		"kind": kind, "room": invite.Room, "channel_id": invite.ChannelID,
		"call_session_id": invite.CallSessionID, "actor": actor, "actor_display": actor,
		"requester": requester, "approved": approved, "at": time.Now().UTC().Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": map[bool]string{true: "approved", false: "declined"}[approved]})
}

func (s *Service) handleIncomingMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	identity, ok := s.sessionIdentity(r)
	if !ok || identity.Username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session", "calls": []any{}})
		return
	}

	cacheKey := "incoming|" + normalizeUsername(identity.Username)
	if s.incomingCache != nil {
		if payload, hit := s.incomingCache.get(cacheKey); hit {
			writeJSON(w, http.StatusOK, payload)
			return
		}
	}
	calls, err := s.store.PendingFor(r.Context(), identity.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "calls": []any{}})
		return
	}
	items := callListResponse(calls)
	payload := map[string]any{"ok": true, "count": len(items), "calls": items}
	if s.incomingCache != nil {
		s.incomingCache.set(cacheKey, payload)
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Service) handleIncomingAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	timing, w := newCallTiming("answer", w)
	defer timing.log()
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	timing.mark("auth")
	if !ok {
		return
	}
	username := identity.Username
	callSessionID := strings.TrimSpace(firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")))
	timing.username, timing.callSessionID = username, callSessionID

	restricted := s.taskOnlyRestricted(r.Context(), username)
	timing.mark("task_only")
	if restricted {
		writeJSON(w, http.StatusOK, map[string]any{"error": taskOnlyCallError})
		return
	}
	if callSessionID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call_session_id required", "expired": true})
		return
	}
	history, historyFound, historyErr := s.store.GetHistory(r.Context(), callSessionID)
	timing.mark("history")
	if historyErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": historyErr.Error()})
		return
	}
	if !historyFound || !callHistoryIncludesUser(history, username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", "expired": true})
		return
	}

	scopeErr := s.validateCallDomainScope(r.Context(), r, identity, history, username)
	timing.mark("scope")
	if scopeErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", "expired": true})
		return
	}
	invite, found, err := s.store.Mark(r.Context(), callSessionID, username, "joined")
	s.invalidateIncoming(username)
	timing.mark("mark")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", "expired": true})
		return
	}
	fanout := s.publishCallAnswered(r.Context(), invite, username)
	timing.mark("notify")
	timing.ok = true
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"room":              invite.Room,
		"channel_id":        invite.ChannelID,
		"call_session_id":   invite.CallSessionID,
		"call_participants": invite.Participants,
		"notified":          fanout.Users,
		"delivered":         fanout.Delivered,
	})
}

func (s *Service) shouldStartPwaRecordingAfterAnswer(room string) bool {
	_, voiceReminder, err := s.findRecordingByRoomAndMode(room, "voice-reminder")
	return err != nil || !voiceReminder
}

func (s *Service) handleIncomingDismiss(w http.ResponseWriter, r *http.Request) {
	s.handleIncomingMark(w, r, "declined", "stale")
}

func (s *Service) handleIncomingTimeout(w http.ResponseWriter, r *http.Request) {
	s.handleIncomingMark(w, r, "missed", "stale")
}

func (s *Service) handleIncomingMark(w http.ResponseWriter, r *http.Request, status string, staleKey string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	if !ok {
		return
	}
	username := identity.Username
	callSessionID := strings.TrimSpace(firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")))
	if username == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "no session"})
		return
	}

	if callSessionID == "" {
		if room := strings.TrimSpace(stringFrom(body, "room")); room != "" {
			if calls, perr := s.store.PendingFor(r.Context(), username); perr == nil {
				for _, c := range calls {
					if strings.EqualFold(strings.TrimSpace(c.Room), room) {
						callSessionID = c.CallSessionID
						break
					}
				}
			}
		}
	}
	if callSessionID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call_session_id required", staleKey: true})
		return
	}
	history, historyFound, historyErr := s.store.GetHistory(r.Context(), callSessionID)
	if historyErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": historyErr.Error()})
		return
	}

	if !historyFound || !callHistoryIncludesUser(history, username) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", staleKey: true})
		return
	}
	invite, found, err := s.store.Mark(r.Context(), callSessionID, username, status)
	s.invalidateIncoming(username)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "call expired or already ended", staleKey: true})
		return
	}
	kind := map[string]string{"declined": "call-declined", "missed": "call-ended"}[status]
	reason := map[string]string{"declined": "declined", "missed": "no-answer"}[status]
	actor := username
	actorDisplay := username
	if status == "missed" {
		actor = "system"
		actorDisplay = "系统"
	}
	fanout := callEventDispatchResult{Users: []string{}, PerUser: map[string]int{}}
	callTerminal := invite.Status == "declined" || invite.Status == "missed"
	if kind != "" && callTerminal {
		recipients := callNonActorParticipants(invite, username, status == "missed")
		if callTerminal {
			recipients = s.callChannelRecipients(r.Context(), invite)
		}
		fanout = s.dispatchPwaCallEvent(r.Context(), recipients, map[string]any{
			"kind":            kind,
			"room":            invite.Room,
			"channel_id":      invite.ChannelID,
			"call_session_id": invite.CallSessionID,
			"actor":           actor,
			"actor_display":   actorDisplay,
			"reason":          reason,
			"at":              time.Now().UTC().Format(time.RFC3339),
		})
	}

	if status == "missed" || status == "declined" {
		s.recordCallMissedFeed(r.Context(), invite)
		outcome := "no_response"
		if status == "declined" {
			outcome = "declined"
		}
		go s.reportVoiceReminderInviteResult(context.Background(), invite, outcome)
	}
	if invite.Status == "declined" || invite.Status == "missed" {
		s.updateCallRecord(r.Context(), invite, reason)
		go s.dispatchCallCancelPush(invite, reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"room":              invite.Room,
		"channel_id":        invite.ChannelID,
		"call_session_id":   invite.CallSessionID,
		"call_status":       invite.Status,
		"call_participants": invite.Participants,
		"notified":          fanout.Users,
		"delivered":         fanout.Delivered,
	})
}

func (s *Service) handlePwaCallEnd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	body, ok := readBodyMap(w, r)
	if !ok {
		return
	}
	identity, ok := s.requirePwaSession(w, r)
	if !ok {
		return
	}
	username := identity.Username
	callSessionID := strings.TrimSpace(firstString(stringFrom(body, "call_session_id"), stringFrom(body, "callSessionId")))
	if callSessionID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stale": true, "notified": []string{}, "delivered": 0})
		return
	}
	history, historyFound, historyErr := s.store.GetHistory(r.Context(), callSessionID)
	if historyErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": historyErr.Error()})
		return
	}
	if !historyFound || !callHistoryIncludesUser(history, username) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "call not found"})
		return
	}
	if err := s.validateCallDomainScope(r.Context(), r, identity, history, username); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "call not found"})
		return
	}
	invite, found, err := s.store.End(r.Context(), callSessionID, username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	fanout := callEventDispatchResult{Users: []string{}, PerUser: map[string]int{}}
	callTerminal := found && callStatusTerminal(invite.Status)
	if callTerminal {
		reason := strings.TrimSpace(firstString(stringFrom(body, "reason"), "hangup"))
		s.updateCallRecord(r.Context(), invite, reason)
		fanout = s.dispatchPwaCallEvent(r.Context(), s.callChannelRecipients(r.Context(), invite), map[string]any{
			"kind":            "call-ended",
			"room":            invite.Room,
			"channel_id":      invite.ChannelID,
			"call_session_id": invite.CallSessionID,
			"actor":           username,
			"actor_display":   username,
			"reason":          reason,
			"at":              time.Now().UTC().Format(time.RFC3339),
		})
		go s.dispatchCallCancelPush(invite, reason)
	}

	if callTerminal && invite.AnsweredAt.IsZero() {
		s.recordCallMissedFeed(r.Context(), invite)
		go s.reportVoiceReminderInviteResult(context.Background(), invite, "no_response")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stale": !found, "notified": fanout.Users, "delivered": fanout.Delivered})
}

func readBodyMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return nil, false
	}
	return body, true
}

func callListResponse(calls []CallInvite) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		out = append(out, map[string]any{
			"room":           call.Room,
			"channel_id":     call.ChannelID,
			"caller":         call.Caller,
			"caller_display": call.CallerDisplay,

			"from":            call.Caller,
			"from_display":    call.CallerDisplay,
			"call_session_id": call.CallSessionID,
			"started_at":      call.StartedAt.Format(time.RFC3339),
			"expires_at":      call.ExpiresAt.Format(time.RFC3339),
		})
	}
	return out
}

func pwaCallRoomName(channelID string, callSessionID string) string {
	return "jclaw-" + strings.TrimSpace(channelID) + "-" + strings.ReplaceAll(strings.TrimSpace(callSessionID), "-", "")
}

func callHistoryIncludesUser(history CallHistorySession, username string) bool {
	username = normalizeUsername(username)
	if username == "" {
		return false
	}
	if normalizeUsername(history.InitiatorUsername) == username {
		return true
	}
	for _, participant := range append(append([]string{}, history.InvitedUsernames...), history.JoinedUsernames...) {
		if normalizeUsername(participant) == username {
			return true
		}
	}
	return false
}

func callStatusTerminal(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "missed", "declined", "ended", "failed", "completed", "ready", "cancelled", "interrupted":
		return true
	default:
		return false
	}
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

func boolFrom(body map[string]any, key string) bool {
	value, _ := body[key].(bool)
	return value
}

func normalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func firstString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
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

func liveKitTTLFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv("LIVEKIT_TOKEN_TTL"))
	if raw == "" {
		return 6 * time.Hour
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return 6 * time.Hour
	}
	return time.Duration(seconds) * time.Second
}

func validRoomName(room string) bool {
	if len(room) < 3 || len(room) > 128 {
		return false
	}
	for _, ch := range room {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func intFromEnv(key string, fallback, min int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return clampMin(fallback, min)
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return clampMin(fallback, min)
	}
	return clampMin(parsed, min)
}

func clampMin(value, min int) int {
	if value < min {
		return min
	}
	return value
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
