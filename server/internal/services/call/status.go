package call

import (
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
)

func (s *Service) handleLiveKitStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	activeRooms, _ := s.recordingStatusSnapshot("")
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":            strings.TrimSpace(s.config.LiveKitAPIKey) != "" && strings.TrimSpace(s.config.LiveKitAPISecret) != "",
		"signalUrl":             s.config.LiveKitSignalURL,
		"apiUrl":                s.config.LiveKitAPIURL,
		"publicCallUrl":         env("LIVEKIT_PUBLIC_CALL_URL", ""),
		"asrProvider":           s.liveKitASRStatusProvider(),
		"asrConfigured":         s.asrEnabled(),
		"recordingsDir":         s.config.LiveKitRecordingsDir,
		"egressTemplateBaseUrl": normalizeLiveKitEgressTemplateBaseURL(s.config.LiveKitEgressTemplateBaseURL),
		"activeTrackedRooms":    activeRooms,
	})
}

func (s *Service) handlePwaRealtimeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, s.pwaRealtimeStatusPayload())
}

func (s *Service) pwaRealtimeStatusPayload() map[string]any {
	return map[string]any{
		"enabled":         boolEnv("PWA_REALTIME_TRANSCRIPTION_ENABLED", true),
		"provider":        s.liveKitASRStatusProvider(),
		"configured":      s.asrEnabled(),
		"model":           s.asrModel(),
		"sampleRate":      realtimeSampleRate,
		"minParticipants": intEnv("PWA_REALTIME_TRANSCRIPTION_MIN_PARTICIPANTS", 2),
		"activeRooms":     0,
	}
}

func (s *Service) liveKitASRStatusProvider() string {
	if s.asrEnabled() {
		return "openai_compatible"
	}
	return "none"
}

func (s *Service) handleCallsRecordingBridgeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	activeSessions, latestSessions := s.recordingStatusSnapshot("calls-recording-bridge")
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":           strings.TrimSpace(s.config.LiveKitAPIKey) != "" && strings.TrimSpace(s.config.LiveKitAPISecret) != "",
		"canPostBack":          firstEnv("MATTERMOST_BOT_TOKEN", "JCLAW_BOT_TOKEN", "MM_TOKEN") != "",
		"botCommandConfigured": env("CALLS_BRIDGE_BOT_COMMAND", "") != "",
		"bridgeBotLogDir":      env("CALLS_BRIDGE_BOT_LOG_DIR", ""),
		"apiUrl":               s.config.LiveKitAPIURL,
		"signalUrl":            s.config.LiveKitSignalURL,
		"recordingsDir":        s.config.LiveKitRecordingsDir,
		"ingressType":          env("CALLS_BRIDGE_INGRESS_TYPE", ""),
		"activeSessions":       activeSessions,
		"latestSessions":       latestSessions,
	})
}

func (s *Service) recordingStatusSnapshot(mode string) (int, []map[string]any) {
	var (
		state recordingStateFile
		err   error
	)
	if mode != "" {
		state, err = s.loadRecordingStateWhere(recordingWhereMode, mode)
	} else {
		state, err = s.loadRecordingState()
	}
	if err != nil {
		return 0, []map[string]any{}
	}
	sessions := []RecordingSession{}
	active := 0
	for _, session := range state.Sessions {
		if mode != "" && session.Mode != mode {
			continue
		}
		sessions = append(sessions, session)
		if session.Status != "completed" && session.Status != "archived" && session.Status != "error" {
			active++
		}
	}
	sort.Slice(sessions, func(i, j int) bool {
		return firstNonEmpty(sessions[i].UpdatedAt, sessions[i].CreatedAt) > firstNonEmpty(sessions[j].UpdatedAt, sessions[j].CreatedAt)
	})
	latest := []map[string]any{}
	for i, session := range sessions {
		if i >= 5 {
			break
		}
		latest = append(latest, session.client(s.config))
	}
	return active, latest
}

func boolEnv(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return strings.EqualFold(value, "true") || value == "1" || strings.EqualFold(value, "yes")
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
