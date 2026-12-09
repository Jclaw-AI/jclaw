package call

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func loudPCM(seconds float64, silences ...float64) []byte {
	n := int(seconds * 16000)
	out := make([]byte, n*2)
	for i := 0; i < n; i++ {
		t := float64(i) / 16000
		v := int16(8000 * math.Sin(2*math.Pi*440*t))
		for _, s := range silences {
			if t >= s && t < s+0.3 {
				v = 0
			}
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

func newTranscriptionServer(t *testing.T, text string, hits *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		if r.FormValue("model") != "whisper-1" {
			t.Errorf("model = %q", r.FormValue("model"))
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("file field missing: %v", err)
		} else {
			body, _ := io.ReadAll(file)
			if len(body) < 44 {
				t.Errorf("audio too short: %d", len(body))
			}
		}
		if hits != nil {
			atomic.AddInt32(hits, 1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"text": text})
	}))
}

func TestTranscribeAudioUsesOpenAICompatibleMultipart(t *testing.T) {
	srv := newTranscriptionServer(t, " hello world ", nil)
	defer srv.Close()
	svc := &Service{config: Config{ASRBaseURL: srv.URL, ASRAPIKey: "test-key", ASRModel: "whisper-1"}}
	text, err := svc.transcribeAudio(context.Background(), "a.wav", "audio/wav", pcm16ToWAV(loudPCM(0.5), 16000))
	if err != nil || text != "hello world" {
		t.Fatalf("text=%q err=%v", text, err)
	}
}

func TestTranscribeRecordingDisabledWithoutBaseURL(t *testing.T) {
	svc := &Service{}
	if _, err := svc.transcribeRecording(context.Background(), "/nonexistent.wav"); err != errSpeechNotConfigured {
		t.Fatalf("err = %v, want errSpeechNotConfigured", err)
	}
	if svc.asrEnabled() || svc.ttsEnabled() {
		t.Fatal("speech must be disabled without JCLAW_ASR_BASE_URL")
	}
}

func TestTranscribeRecordingReadsLocalFile(t *testing.T) {
	srv := newTranscriptionServer(t, "recorded", nil)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "call.wav")
	if err := os.WriteFile(path, pcm16ToWAV(loudPCM(0.5), 16000), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{ASRBaseURL: srv.URL, ASRAPIKey: "test-key", ASRModel: "whisper-1"}}
	out, err := svc.transcribeRecording(context.Background(), path)
	if err != nil || out["text"] != "recorded" {
		t.Fatalf("out=%v err=%v", out, err)
	}
}

func TestSynthesizeSpeechPostsJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/speech" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "tts-1" || body["input"] != "hi" || body["voice"] != defaultTTSVoice || body["response_format"] != "mp3" {
			t.Errorf("payload = %#v", body)
		}
		_, _ = w.Write([]byte("ID3audio"))
	}))
	defer srv.Close()
	svc := &Service{config: Config{ASRBaseURL: srv.URL, TTSModel: "tts-1"}}
	audio, ext, err := svc.synthesizeSpeech(context.Background(), "hi")
	if err != nil || ext != "mp3" || string(audio) != "ID3audio" {
		t.Fatalf("audio=%q ext=%q err=%v", audio, ext, err)
	}
}

func newTestRealtimeClient(t *testing.T, svc *Service) *pwaRealtimeClient {
	t.Helper()
	clientConn, peer := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, peer) }()
	t.Cleanup(func() { _ = clientConn.Close(); _ = peer.Close() })
	return &pwaRealtimeClient{service: svc, conn: clientConn, payload: pwaRealtimeTokenPayload{RoomName: "room", CallSessionID: "call-1", Username: "alice"}}
}

func TestChunkedRealtimeStreamTranscribesOnFinish(t *testing.T) {
	var hits int32
	srv := newTranscriptionServer(t, "hello", &hits)
	defer srv.Close()
	svc := &Service{config: Config{ASRBaseURL: srv.URL, ASRAPIKey: "test-key", ASRModel: "whisper-1"}, realtime: newPwaRealtimeHub()}
	stream := newChunkedRealtimeStream(newTestRealtimeClient(t, svc))
	stream.start()
	pcm := loudPCM(2)
	for i := 0; i+3200 <= len(pcm); i += 3200 {
		stream.sendAudio(pcm[i : i+3200])
	}
	stream.finishGracefully(5 * time.Second)
	got := svc.realtime.transcript.snapshot("call-1")
	if atomic.LoadInt32(&hits) != 1 || len(got) != 1 || got[0].Text != "hello" || got[0].Username != "alice" {
		t.Fatalf("hits=%d segments=%#v", hits, got)
	}
	if got[0].Sequence != 1 || !strings.HasPrefix(got[0].StreamID, "stt-") {
		t.Fatalf("segment identity = %#v", got[0])
	}
}

func TestChunkedRealtimeStreamSkipsSilence(t *testing.T) {
	var hits int32
	srv := newTranscriptionServer(t, "x", &hits)
	defer srv.Close()
	svc := &Service{config: Config{ASRBaseURL: srv.URL, ASRAPIKey: "test-key"}, realtime: newPwaRealtimeHub()}
	stream := newChunkedRealtimeStream(newTestRealtimeClient(t, svc))
	stream.start()
	for range 20 {
		stream.sendAudio(make([]byte, 3200))
	}
	stream.finishGracefully(time.Second)
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("silence was sent for transcription %d times", hits)
	}
}

func TestChunkedRealtimeStreamFinishIsBoundedWhenProviderStalls(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	svc := &Service{config: Config{ASRBaseURL: srv.URL}, realtime: newPwaRealtimeHub()}
	stream := newChunkedRealtimeStream(newTestRealtimeClient(t, svc))
	stream.start()
	stream.sendAudio(loudPCM(1))
	started := time.Now()
	stream.finishGracefully(50 * time.Millisecond)
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("stalled provider blocked graceful finish: %v", elapsed)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
