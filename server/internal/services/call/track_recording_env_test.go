package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestConfigFromEnvDefaultRecordingUsesTrackEgressNotRoomComposite(t *testing.T) {
	t.Setenv("JCLAW_CALL_RECORDING_MODE", "")
	var mu sync.Mutex
	seen := []string{}
	livekit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/twirp/livekit.RoomService/CreateRoom":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "room-env"})
		case "/twirp/livekit.RoomService/ListParticipants":
			_ = json.NewEncoder(w).Encode(map[string]any{"participants": []any{
				map[string]any{"identity": "alice-1a2b3c", "name": "alice", "tracks": []any{map[string]any{"sid": "TR_alice", "source": "MICROPHONE"}}},
				map[string]any{"identity": "bob-4d5e6f", "name": "bob", "tracks": []any{map[string]any{"sid": "TR_bob", "source": "MICROPHONE"}}},
			}})
		case "/twirp/livekit.Egress/StartTrackEgress":
			_ = json.NewEncoder(w).Encode(map[string]any{"egressId": "EG_track", "status": "EGRESS_STARTING"})
		case "/twirp/livekit.Egress/StartRoomCompositeEgress":
			_ = json.NewEncoder(w).Encode(map[string]any{"egressId": "EG_composite"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer livekit.Close()

	cfg := ConfigFromEnv()
	dir := t.TempDir()
	cfg.DatabaseURL = ""
	cfg.LiveKitAPIURL = livekit.URL
	cfg.LiveKitAPIKey = "lk-key"
	cfg.LiveKitAPISecret = "lk-secret"
	cfg.CallsRecordingStateFile = filepath.Join(dir, "state.json")
	cfg.LiveKitRecordingsDir = dir
	cfg.LiveKitContainerRecDir = "/recordings"
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	if _, err := svc.startPwaCallRecording(context.Background(), map[string]any{
		"roomName": "room-env", "channelId": "ch-env", "callSessionId": "call-env",
	}, callBridgeAuth{Mode: "session", Username: "alice"}); err != nil {
		t.Fatalf("start: %v", err)
	}
	mu.Lock()
	joined := strings.Join(seen, ",")
	mu.Unlock()
	if strings.Contains(joined, "StartRoomCompositeEgress") {
		t.Fatalf("default mode must not start RoomComposite egress; seen=%s", joined)
	}
	if !strings.Contains(joined, "/twirp/livekit.Egress/StartTrackEgress") {
		t.Fatalf("default mode must start per-track egress; seen=%s", joined)
	}
}
