package call

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTrackLiveKit struct {
	mu           sync.Mutex
	participants []any
	calls        []string
	trackStarts  []map[string]any
	stops        []string
	listEgress   []any
	server       *httptest.Server
}

func newFakeTrackLiveKit(t *testing.T) *fakeTrackLiveKit {
	t.Helper()
	f := &fakeTrackLiveKit{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.URL.Path)
		switch r.URL.Path {
		case "/twirp/livekit.RoomService/CreateRoom":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": body["name"]})
		case "/twirp/livekit.RoomService/ListParticipants":
			_ = json.NewEncoder(w).Encode(map[string]any{"participants": f.participants})
		case "/twirp/livekit.Egress/StartTrackEgress":
			f.trackStarts = append(f.trackStarts, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"egressId": "EG_" + stringFromAny(body["trackId"]), "status": "EGRESS_STARTING"})
		case "/twirp/livekit.Egress/StartRoomCompositeEgress":
			_ = json.NewEncoder(w).Encode(map[string]any{"egressId": "EG_composite"})
		case "/twirp/livekit.Egress/StopEgress":
			f.stops = append(f.stops, stringFromAny(body["egressId"]))
			_ = json.NewEncoder(w).Encode(map[string]any{"egressId": body["egressId"], "status": "EGRESS_ENDING"})
		case "/twirp/livekit.Egress/ListEgress":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": f.listEgress})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeTrackLiveKit) set(participants ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.participants = participants
}

func (f *fakeTrackLiveKit) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if call == path {
			n++
		}
	}
	return n
}

func (f *fakeTrackLiveKit) startedTracks() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, start := range f.trackStarts {
		out = append(out, stringFromAny(start["trackId"]))
	}
	return out
}

func micParticipant(identity, name string, trackSIDs ...string) map[string]any {
	tracks := []any{}
	for _, sid := range trackSIDs {
		tracks = append(tracks, map[string]any{"sid": sid, "source": "MICROPHONE", "mimeType": "audio/opus"})
	}
	return map[string]any{"identity": identity, "name": name, "tracks": tracks}
}

func newTrackRecordingService(t *testing.T, f *fakeTrackLiveKit, mode string) *Service {
	t.Helper()
	dir := t.TempDir()
	svc, err := New(Config{
		CallsBridgeToken:        "unit-token",
		LiveKitAPIURL:           f.server.URL,
		LiveKitAPIKey:           "lk-key",
		LiveKitAPISecret:        "lk-secret",
		LiveKitSignalURL:        "wss://livekit.example",
		CallsRecordingStateFile: filepath.Join(dir, "state.json"),
		LiveKitRecordingsDir:    filepath.Join(dir, "recordings"),
		LiveKitContainerRecDir:  "/recordings",
		RecordingMode:           mode,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func startTestTrackRecording(t *testing.T, svc *Service, room string) RecordingSession {
	t.Helper()
	session, err := svc.startPwaCallRecording(context.Background(), map[string]any{
		"roomName": room, "channelId": "ch-" + room, "callSessionId": "call-" + room,
	}, callBridgeAuth{Mode: "session", Username: "alice"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return session
}

func postSignedWebhook(t *testing.T, svc *Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/livekit/webhook", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	svc.Routes().ServeHTTP(res, signLiveKitWebhookRequest(t, svc, req))
	if res.Code != http.StatusOK {
		t.Fatalf("webhook status=%d body=%s", res.Code, res.Body.String())
	}
	return res
}

func TestTrackRecordingStartsOneEgressPerHumanMicTrack(t *testing.T) {
	f := newFakeTrackLiveKit(t)
	f.set(
		map[string]any{"identity": "alice-1a2b3c", "name": "alice", "tracks": []any{
			map[string]any{"sid": "TR_alice_mic", "source": "MICROPHONE"},
			map[string]any{"sid": "TR_alice_cam", "type": "VIDEO", "source": "CAMERA"},
			map[string]any{"sid": "TR_alice_ssa", "source": "SCREEN_SHARE_AUDIO"},
		}},
		micParticipant("bob-4d5e6f", "bob", "TR_bob_mic"),
		map[string]any{"identity": "jclaw-voice-agent-x", "kind": "AGENT", "tracks": []any{map[string]any{"sid": "TR_agent", "source": "MICROPHONE"}}},
		map[string]any{"identity": "EG_recorder", "kind": "EGRESS", "tracks": []any{map[string]any{"sid": "TR_eg"}}},
	)
	svc := newTrackRecordingService(t, f, recordingModeTrack)
	session := startTestTrackRecording(t, svc, "room-a")

	if got := strings.Join(f.startedTracks(), ","); got != "TR_alice_mic,TR_bob_mic" {
		t.Fatalf("track egresses started for %q, want only the two human microphones", got)
	}
	if f.count("/twirp/livekit.Egress/StartRoomCompositeEgress") != 0 {
		t.Fatal("track mode must not start RoomComposite egress")
	}
	if !session.isTrackRecording() || session.Status != "recording" || len(session.TrackEgresses) != 2 {
		t.Fatalf("unexpected session: %+v", session)
	}
	if session.RecordingEgressID != "EG_TR_alice_mic" {
		t.Fatalf("RecordingEgressID=%q, want first track egress so legacy 'egress active' checks still work", session.RecordingEgressID)
	}
	file := mapFromAny(f.trackStarts[0]["file"])
	if fp := stringFromAny(file["filepath"]); !strings.HasPrefix(fp, "/recordings/room-a-") || !strings.HasSuffix(fp, ".ogg") || file["aliOSS"] != nil {
		t.Fatalf("unexpected track egress file output: %v", file)
	}
	if session.TrackEgresses[1].Username != "bob" {
		t.Fatalf("username not recorded: %+v", session.TrackEgresses[1])
	}

	again := startTestTrackRecording(t, svc, "room-a")
	if len(f.startedTracks()) != 2 || len(again.TrackEgresses) != 2 {
		t.Fatalf("repeat start must be idempotent; started=%v", f.startedTracks())
	}
	client := again.client(svc.config)
	if client["recordingMode"] != recordingModeTrack || client["trackEgressCount"] != 2 || client["status"] != "recording" {
		t.Fatalf("client shape: %v", client)
	}
}

func TestTrackRecordingWaitsForQuorumLikeComposite(t *testing.T) {
	f := newFakeTrackLiveKit(t)
	f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"))
	svc := newTrackRecordingService(t, f, recordingModeTrack)
	session := startTestTrackRecording(t, svc, "room-q")
	if session.Status != pwaRecordingStatusWaitingForParticipants || len(f.startedTracks()) != 0 || session.isTrackRecording() {
		t.Fatalf("single participant must wait: %+v started=%v", session, f.startedTracks())
	}
}

func TestTrackRecordingLateJoinAndRepublishStartNewEgress(t *testing.T) {
	f := newFakeTrackLiveKit(t)
	f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"), micParticipant("bob-4d5e6f", "bob", "TR_bob"))
	svc := newTrackRecordingService(t, f, recordingModeTrack)
	startTestTrackRecording(t, svc, "room-late")

	late := `{"event":"track_published","room":{"name":"room-late"},"participant":{"identity":"carol-aaaaaa","name":"carol"},"track":{"sid":"TR_carol","source":"MICROPHONE"}}`
	res := postSignedWebhook(t, svc, late)
	if !strings.Contains(res.Body.String(), `"trackEgress":"TR_carol"`) {
		t.Fatalf("late joiner not recorded: %s", res.Body.String())
	}

	res = postSignedWebhook(t, svc, late)
	if !strings.Contains(res.Body.String(), "track-already-recorded") {
		t.Fatalf("duplicate webhook should be ignored: %s", res.Body.String())
	}

	postSignedWebhook(t, svc, `{"event":"track_published","room":{"name":"room-late"},"participant":{"identity":"bob-4d5e6f","name":"bob"},"track":{"sid":"TR_bob_2","source":"MICROPHONE"}}`)

	postSignedWebhook(t, svc, `{"event":"track_published","room":{"name":"room-late"},"participant":{"identity":"jclaw-voice-agent-1","kind":"AGENT"},"track":{"sid":"TR_agent","source":"MICROPHONE"}}`)
	postSignedWebhook(t, svc, `{"event":"track_published","room":{"name":"room-late"},"participant":{"identity":"alice-1a2b3c"},"track":{"sid":"TR_screen","type":"VIDEO","source":"SCREEN_SHARE"}}`)

	if got := strings.Join(f.startedTracks(), ","); got != "TR_alice,TR_bob,TR_carol,TR_bob_2" {
		t.Fatalf("started=%s", got)
	}
	session, _, _ := svc.findRecordingByRoom("room-late")
	if len(session.TrackEgresses) != 4 || session.RecordingEgressID != "EG_TR_alice" {
		t.Fatalf("session tracks=%+v", session.TrackEgresses)
	}
}

func TestTrackRecordingStopStopsAllEgressesOnlyWhenRoomEmpty(t *testing.T) {
	f := newFakeTrackLiveKit(t)
	f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"), micParticipant("bob-4d5e6f", "bob", "TR_bob"))
	svc := newTrackRecordingService(t, f, recordingModeTrack)
	startTestTrackRecording(t, svc, "room-stop")

	f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"))
	session, err := svc.stopPwaCallRecording(context.Background(), "room-stop")
	if err != nil || len(f.stops) != 0 || session.RecordingStopRequestedAt != "" {
		t.Fatalf("stop with a participant left must be ignored: err=%v stops=%v", err, f.stops)
	}
	f.set()
	session, err = svc.stopPwaCallRecording(context.Background(), "room-stop")
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if strings.Join(f.stops, ",") != "EG_TR_alice,EG_TR_bob" {
		t.Fatalf("stops=%v, want every track egress", f.stops)
	}
	if session.Status != pwaRecordingStatusStoppingNotEnough || session.RecordingStopRequestedAt == "" || session.RecordingMixClaimedAt != "" {
		t.Fatalf("session after stop: %+v", session)
	}
}

func TestTrackRecordingAllEgressEndedTriggersMixAndFinalize(t *testing.T) {
	ffmpeg := requireFFmpeg(t)
	f := newFakeTrackLiveKit(t)
	f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"), micParticipant("bob-4d5e6f", "bob", "TR_bob"))
	svc := newTrackRecordingService(t, f, recordingModeTrack)
	startTestTrackRecording(t, svc, "room-mix")

	recDir := svc.config.LiveKitRecordingsDir
	if err := os.MkdirAll(recDir, 0o755); err != nil {
		t.Fatal(err)
	}
	generateTone(t, ffmpeg, filepath.Join(recDir, "a.ogg"), 440, 1)
	generateTone(t, ffmpeg, filepath.Join(recDir, "b.ogg"), 880, 1)
	base := time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC)
	ended := func(egressID, file string, start time.Time) string {
		return `{"event":"egress_ended","egressInfo":{"egressId":"` + egressID + `","roomName":"room-mix","status":"EGRESS_COMPLETE",` +
			`"startedAt":"` + strconv.FormatInt(start.UnixNano(), 10) + `","endedAt":"` + strconv.FormatInt(start.Add(time.Second).UnixNano(), 10) + `",` +
			`"fileResults":[{"filename":"/recordings/` + file + `","startedAt":"` + strconv.FormatInt(start.UnixNano(), 10) + `"}]}}`
	}

	postSignedWebhook(t, svc, ended("EG_TR_alice", "a.ogg", base))
	session, _, _ := svc.findRecordingByRoom("room-mix")
	if session.RecordingMixClaimedAt != "" || session.Status != "recording" || session.TrackEgresses[0].Path != filepath.Join(recDir, "a.ogg") {
		t.Fatalf("one ended track must not finalize: %+v", session)
	}

	f.set()
	postSignedWebhook(t, svc, ended("EG_TR_bob", "b.ogg", base.Add(1500*time.Millisecond)))
	svc.waitBackgroundWork()

	session, _, _ = svc.findRecordingByRoom("room-mix")
	if session.RecordingMixClaimedAt == "" || session.Status != "completed" {
		t.Fatalf("all ended must claim and complete: %+v", session)
	}
	if !strings.Contains(filepath.Base(session.RecordingPath), "-mixed-") || !strings.HasSuffix(session.RecordingPath, ".mp4") {
		t.Fatalf("recordingPath=%q, want mixed single file", session.RecordingPath)
	}
	if got := probeDuration(t, session.RecordingPath); got < 2.35 || got > 2.7 {
		t.Fatalf("mixed duration=%.3fs, want ~2.5s (bob offset 1.5s + 1s)", got)
	}

	postSignedWebhook(t, svc, ended("EG_TR_bob", "b.ogg", base.Add(1500*time.Millisecond)))
	svc.waitBackgroundWork()
	again, _, _ := svc.findRecordingByRoom("room-mix")
	if again.RecordingMixClaimedAt != session.RecordingMixClaimedAt || again.RecordingPath != session.RecordingPath {
		t.Fatalf("duplicate egress_ended re-finalized: %+v", again)
	}
}

func TestTrackRecordingReconcileRecoversMissedEgressEnded(t *testing.T) {
	f := newFakeTrackLiveKit(t)
	f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"), micParticipant("bob-4d5e6f", "bob", "TR_bob"))
	svc := newTrackRecordingService(t, f, recordingModeTrack)
	startTestTrackRecording(t, svc, "room-rec")
	recDir := svc.config.LiveKitRecordingsDir
	_ = os.MkdirAll(recDir, 0o755)
	_ = os.WriteFile(filepath.Join(recDir, "only.ogg"), []byte("x"), 0o644)
	f.mu.Lock()
	f.listEgress = []any{
		map[string]any{"egressId": "EG_TR_alice", "status": "EGRESS_COMPLETE", "fileResults": []any{map[string]any{"filename": "/recordings/only.ogg"}}},
		map[string]any{"egressId": "EG_TR_bob", "status": "EGRESS_ABORTED", "error": "track ended before start"},
		map[string]any{"egressId": "EG_other_room", "status": "EGRESS_COMPLETE"},
	}
	f.mu.Unlock()
	f.set()
	session, _, _ := svc.findRecordingByRoom("room-rec")
	updated, changed := svc.reconcileRecordingSessionFromLiveKit(context.Background(), session)
	if !changed || updated.RecordingMixClaimedAt == "" {
		t.Fatalf("reconcile must update tracks and claim finalize: changed=%v %+v", changed, updated)
	}
	svc.waitBackgroundWork()
	final, _, _ := svc.findRecordingByRoom("room-rec")

	if final.Status != "completed" || final.RecordingPath != filepath.Join(recDir, "only.ogg") {
		t.Fatalf("final=%+v", final)
	}
}

func TestTrackRecordingNoFileKeepsEgressFailureForArchive(t *testing.T) {
	session := RecordingSession{TrackEgresses: []RecordingTrackEgress{{EgressID: "a", Status: "aborted", Error: "too short"}}}
	if got := trackEgressFailureSummary(session.TrackEgresses); got != "egress_aborted: too short" {
		t.Fatalf("summary=%q", got)
	}
	if status, _ := egressEndedStatus(trackEgressFailureSummary(session.TrackEgresses)); status != "aborted" {
		t.Fatalf("archive classifier must read the track summary, got %q", status)
	}
}

func TestTrackEgressUpsertDoesNotRegressTerminalStatus(t *testing.T) {
	session := RecordingSession{}
	session.upsertTrackEgress(RecordingTrackEgress{EgressID: "a", TrackSID: "T", Status: "starting"})
	session.upsertTrackEgress(RecordingTrackEgress{EgressID: "a", Status: "complete", Path: "/x.ogg"})
	session.upsertTrackEgress(RecordingTrackEgress{EgressID: "a", Status: "active"})
	if len(session.TrackEgresses) != 1 || session.TrackEgresses[0].Status != "complete" || session.TrackEgresses[0].Path != "/x.ogg" || session.TrackEgresses[0].TrackSID != "T" {
		t.Fatalf("upsert: %+v", session.TrackEgresses)
	}
	if session.RecordingEgressID != "a" {
		t.Fatalf("RecordingEgressID=%q", session.RecordingEgressID)
	}
}

func TestCompositeRecordingModeUnchanged(t *testing.T) {
	for _, mode := range []string{recordingModeComposite, ""} {
		f := newFakeTrackLiveKit(t)
		f.set(micParticipant("alice-1a2b3c", "alice", "TR_alice"), micParticipant("bob-4d5e6f", "bob", "TR_bob"))
		svc := newTrackRecordingService(t, f, mode)
		session := startTestTrackRecording(t, svc, "room-comp")
		if f.count("/twirp/livekit.Egress/StartTrackEgress") != 0 || f.count("/twirp/livekit.Egress/StartRoomCompositeEgress") != 1 {
			t.Fatalf("mode %q must use RoomComposite only; calls=%v", mode, f.calls)
		}
		if session.RecordingEgressID != "EG_composite" || session.isTrackRecording() || len(session.TrackEgresses) != 0 {
			t.Fatalf("mode %q session=%+v", mode, session)
		}

		postSignedWebhook(t, svc, `{"event":"track_published","room":{"name":"room-comp"},"participant":{"identity":"carol"},"track":{"sid":"TR_carol","source":"MICROPHONE"}}`)
		if f.count("/twirp/livekit.Egress/StartTrackEgress") != 0 {
			t.Fatalf("composite session must not start track egress")
		}
	}
	if callRecordingModeFromEnv("") != recordingModeTrack || callRecordingModeFromEnv("COMPOSITE") != recordingModeComposite || callRecordingModeFromEnv("bogus") != recordingModeTrack {
		t.Fatal("env parsing")
	}
}

func TestTrackMixArgsAlignByOffset(t *testing.T) {
	base := time.Date(2026, 10, 31, 1, 0, 0, 0, time.UTC)
	tracks := []RecordingTrackEgress{
		{StartedAt: base.Add(2 * time.Second).Format(time.RFC3339Nano)},
		{StartedAt: base.Format(time.RFC3339Nano)},
		{RequestedAt: base.Add(250 * time.Millisecond).Format(time.RFC3339Nano)},
	}
	offsets := trackMixOffsets(tracks)
	if offsets[0] != 2000 || offsets[1] != 0 || offsets[2] != 250 {
		t.Fatalf("offsets=%v", offsets)
	}
	args := strings.Join(trackMixArgs([]string{"a", "b", "c"}, offsets, "out.mp4"), " ")
	for _, want := range []string{"adelay=2000:all=1[a0]", "adelay=0:all=1[a1]", "adelay=250:all=1[a2]", "amix=inputs=3:duration=longest:dropout_transition=0:normalize=0", "-c:a aac"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args missing %q: %s", want, args)
		}
	}
}

func requireFFmpeg(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	return bin
}

func generateTone(t *testing.T, ffmpeg, out string, freq, seconds int) {
	t.Helper()
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i",
		"sine=frequency="+strconv.Itoa(freq)+":duration="+strconv.Itoa(seconds)+":sample_rate=48000", "-c:a", "libopus", out)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot generate opus tone: %v %s", err, output)
	}
}

func probeDuration(t *testing.T, file string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", file).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", file, err)
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatalf("parse duration %q: %v", out, err)
	}
	return value
}
