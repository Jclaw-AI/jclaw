package call

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveKitAccessTokenLimitsPublishSources(t *testing.T) {
	tests := []struct {
		name    string
		sources []string
		want    []string
	}{
		{name: "defaults to microphone", want: []string{"microphone"}},
		{
			name:    "human call permits screen share",
			sources: []string{"microphone", "screen_share", "screen_share_audio", "screen_share", "camera", "invalid"},
			want:    []string{"microphone", "screen_share", "screen_share_audio"},
		},
		{name: "assistant remains microphone only", sources: []string{"microphone"}, want: []string{"microphone"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			token, err := signLiveKitAccessToken("key", "secret", "alice-abcdef", "room-1", "alice", time.Hour, test.sources...)
			if err != nil {
				t.Fatal(err)
			}
			payload := decodeJWTPayload(t, token)
			video := mapFromAny(payload["video"])
			got := stringSliceFromAny(video["canPublishSources"])
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("canPublishSources = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestPwaCallScreenShareStatus(t *testing.T) {
	var liveKitCalls atomic.Int32
	livekit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		liveKitCalls.Add(1)
		if r.URL.Path != "/twirp/livekit.RoomService/ListParticipants" {
			t.Fatalf("LiveKit path = %s", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"participants": []any{
			map[string]any{
				"identity": "alice-a1b2c3",
				"name":     "alice",
				"tracks": []any{
					map[string]any{"source": 3},
					map[string]any{"source": "SCREEN_SHARE_AUDIO"},
				},
			},
			map[string]any{
				"identity": "bob-c3d4e5",
				"name":     "bob",
				"tracks":   []any{map[string]any{"source": "MICROPHONE"}},
			},
		}})
	}))
	degradedLiveKit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(livekit.Close)
	t.Cleanup(degradedLiveKit.Close)

	store := NewMemoryCallStore()
	invite, err := store.Create(context.Background(), CallInvite{
		CallSessionID: "call-screen-status",
		Room:          "room-screen-status",
		ChannelID:     "channel-screen-status",
		Caller:        "alice",
		Participants:  []string{"alice", "bob"},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{
		LiveKitAPIURL:    livekit.URL,
		LiveKitAPIKey:    "key",
		LiveKitAPISecret: "secret",
	}, store: store}

	t.Run("participant sees active sharer", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/pwa-call/screen-share/status?call_session_id="+invite.CallSessionID, nil)
		req.Header.Set("X-JClaw-Username", "bob")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
		}
		var body struct {
			Sharing  bool                     `json:"sharing"`
			Degraded bool                     `json:"degraded"`
			Sharers  []screenShareParticipant `json:"sharers"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.Sharing || body.Degraded || len(body.Sharers) != 1 || body.Sharers[0].Username != "alice" || !body.Sharers[0].WithAudio {
			t.Fatalf("response = %+v", body)
		}
	})

	t.Run("non participant gets not found", func(t *testing.T) {
		before := liveKitCalls.Load()
		req := httptest.NewRequest(http.MethodGet, "/api/pwa-call/screen-share/status?call_session_id="+invite.CallSessionID, nil)
		req.Header.Set("X-JClaw-Username", "mallory")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
		}
		if liveKitCalls.Load() != before {
			t.Fatal("non-participant request must not query LiveKit")
		}
	})

	t.Run("LiveKit failure degrades to no active share", func(t *testing.T) {
		degraded := &Service{config: Config{
			LiveKitAPIURL:    degradedLiveKit.URL,
			LiveKitAPIKey:    "key",
			LiveKitAPISecret: "secret",
		}, store: store}
		req := httptest.NewRequest(http.MethodGet, "/api/pwa-call/screen-share/status?call_session_id="+invite.CallSessionID, nil)
		req.Header.Set("X-JClaw-Username", "alice")
		res := httptest.NewRecorder()
		degraded.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"degraded":true`) || !strings.Contains(res.Body.String(), `"sharing":false`) {
			t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
		}
	})
}

func TestScreenShareWebhookFansOutWithoutMutatingRecording(t *testing.T) {
	events := make(chan map[string]any, 4)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		events <- body
		writeJSON(w, http.StatusOK, map[string]any{
			"recipients": body["recipients"],
			"delivered":  1,
			"per_user":   map[string]int{"bob": 1},
		})
	}))
	t.Cleanup(activity.Close)

	store := NewMemoryCallStore()
	invite, err := store.Create(context.Background(), CallInvite{
		CallSessionID: "call-screen-webhook",
		Room:          "room-screen-webhook",
		ChannelID:     "channel-screen-webhook",
		Caller:        "alice",
		Participants:  []string{"alice", "bob"},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{
		EventsURL:               activity.URL,
		InternalEventToken:      "internal-token",
		CallsRecordingStateFile: filepath.Join(t.TempDir(), "recordings.json"),
	}, store: store}
	before, err := svc.upsertRecordingSession(RecordingSession{
		SessionID:         "pwa-room-screen-webhook",
		Mode:              "pwa-call",
		Status:            "recording",
		RoomName:          invite.Room,
		ChannelID:         invite.ChannelID,
		CallSessionID:     invite.CallSessionID,
		RequesterUsername: "alice",
		InvitedUsernames:  []string{"alice", "bob"},
		CreatedAt:         "2026-08-04T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}

	assertWebhook := func(eventName string, source any, wantAction string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{
			"event": eventName,
			"room":  map[string]any{"name": invite.Room},
			"participant": map[string]any{
				"identity": "alice-a1b2c3",
				"name":     "alice",
			},
			"track": map[string]any{"source": source},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(string(body)))
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, signLiveKitWebhookRequest(t, svc, req))
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
		}
		if wantAction == "" {
			select {
			case event := <-events:
				t.Fatalf("unexpected event: %#v", event)
			default:
			}
			return
		}
		select {
		case event := <-events:
			payload := mapFromAny(event["payload"])
			if payload["kind"] != "call-screen-share" || payload["action"] != wantAction || payload["actor"] != "alice" || payload["actor_display"] != "alice" || payload["call_session_id"] != invite.CallSessionID || payload["channel_id"] != invite.ChannelID || strings.TrimSpace(stringFromAny(payload["at"])) == "" {
				t.Fatalf("payload = %#v", payload)
			}
			if got := stringSliceFromAny(event["recipients"]); !reflect.DeepEqual(got, []string{"bob"}) {
				t.Fatalf("recipients = %#v, want [bob]", got)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for screen-share event")
		}
	}

	assertWebhook("track_published", 4, "")
	assertWebhook("track_published", 3, "started")
	assertWebhook("track_unpublished", "SCREEN_SHARE", "stopped")

	after, found, err := svc.findRecordingByID(before.SessionID)
	if err != nil || !found {
		t.Fatalf("recording found=%v err=%v", found, err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("screen-share webhook mutated recording session\nbefore=%+v\nafter=%+v", before, after)
	}
}

func decodeJWTPayload(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid JWT: %q", token)
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}
