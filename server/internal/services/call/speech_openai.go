package call

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultASRModel  = "whisper-1"
	defaultTTSVoice  = "alloy"
	defaultTTSFormat = "mp3"

	maxTranscriptionUploadBytes = 25 << 20
)

var errSpeechNotConfigured = errors.New("speech-to-text is not configured (set JCLAW_ASR_BASE_URL)")

func (s *Service) asrEnabled() bool {
	return strings.TrimSpace(s.config.ASRBaseURL) != ""
}

func (s *Service) ttsEnabled() bool {
	return s.asrEnabled() && strings.TrimSpace(s.config.TTSModel) != ""
}

func (s *Service) asrModel() string {
	return firstString(s.config.ASRModel, defaultASRModel)
}

func (s *Service) speechHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: s.httpTransport}
}

func (s *Service) speechEndpoint(path string) string {
	return strings.TrimRight(strings.TrimSpace(s.config.ASRBaseURL), "/") + path
}

func (s *Service) transcribeAudio(ctx context.Context, filename, contentType string, audio []byte) (string, error) {
	if !s.asrEnabled() {
		return "", errSpeechNotConfigured
	}
	if len(audio) == 0 {
		return "", errors.New("empty audio")
	}
	if len(audio) > maxTranscriptionUploadBytes {
		return "", fmt.Errorf("audio too large for transcription (%d bytes > %d)", len(audio), maxTranscriptionUploadBytes)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filepath.Base(firstString(filename, "audio.wav"))))
	header.Set("Content-Type", firstString(contentType, "application/octet-stream"))
	part, err := form.CreatePart(header)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(audio); err != nil {
		return "", err
	}
	if err := form.WriteField("model", s.asrModel()); err != nil {
		return "", err
	}
	if err := form.WriteField("response_format", "json"); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.speechEndpoint("/audio/transcriptions"), &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	if key := strings.TrimSpace(s.config.ASRAPIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := s.speechHTTPClient(5 * time.Minute).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("transcription HTTP %d: %s", res.StatusCode, truncateString(strings.TrimSpace(string(raw)), 300))
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {

		return strings.TrimSpace(string(raw)), nil
	}
	return strings.TrimSpace(parsed.Text), nil
}

func (s *Service) transcribeRecording(ctx context.Context, filePath string) (map[string]any, error) {
	if !s.asrEnabled() {
		return nil, errSpeechNotConfigured
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxTranscriptionUploadBytes {
		return nil, fmt.Errorf("recording too large for transcription (%d bytes)", info.Size())
	}
	audio, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	text, err := s.transcribeAudio(ctx, filepath.Base(filePath), audioContentTypeFromPath(filePath), audio)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": text, "provider": "openai_compatible", "model": s.asrModel()}, nil
}

func audioContentTypeFromPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4":
		return "audio/mp4"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".webm":
		return "audio/webm"
	case ".flac":
		return "audio/flac"
	default:
		return "application/octet-stream"
	}
}

func (s *Service) synthesizeSpeech(ctx context.Context, text string) ([]byte, string, error) {
	if !s.ttsEnabled() {
		return nil, "", errors.New("text-to-speech is not configured (set JCLAW_ASR_BASE_URL and JCLAW_TTS_MODEL)")
	}
	format := firstString(strings.ToLower(strings.TrimSpace(s.config.TTSFormat)), defaultTTSFormat)
	payload, err := json.Marshal(map[string]any{
		"model":           strings.TrimSpace(s.config.TTSModel),
		"input":           text,
		"voice":           firstString(s.config.TTSVoice, defaultTTSVoice),
		"response_format": format,
	})
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.speechEndpoint("/audio/speech"), bytes.NewReader(payload))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(s.config.ASRAPIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := s.speechHTTPClient(2 * time.Minute).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	audio, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, "", err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, "", fmt.Errorf("speech HTTP %d: %s", res.StatusCode, truncateString(strings.TrimSpace(string(audio)), 300))
	}
	if len(audio) == 0 {
		return nil, "", errors.New("tts returned empty audio")
	}
	return audio, format, nil
}

func (s *Service) synthesizeVoiceReminder(ctx context.Context, room string, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("empty tts text")
	}
	audio, ext, err := s.synthesizeSpeech(ctx, text)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.config.LiveKitRecordingsDir, "voice-reminders")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := slugToken(room) + "-" + time.Now().UTC().Format("20060102150405") + "." + ext
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, audio, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func pcm16ToWAV(pcm []byte, sampleRate int) []byte {
	var buf bytes.Buffer
	dataLen := uint32(len(pcm))
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36)+dataLen)
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, dataLen)
	buf.Write(pcm)
	return buf.Bytes()
}

type realtimeStream interface {
	sendAudio(payload []byte)
	requestFinish()
	finishGracefully(timeout time.Duration)
}

func realtimeFinishTimeout() time.Duration {
	return time.Duration(intFromEnv("JCLAW_CALL_REALTIME_FINISH_SEC", 8, 1)) * time.Second
}

func realtimeDrainTimeout() time.Duration {
	return time.Duration(intFromEnv("JCLAW_CALL_REALTIME_DRAIN_SEC", 15, 1)) * time.Second
}

const (
	realtimeSampleRate      = segmenterSampleRate
	realtimeMinChunkSamples = realtimeSampleRate / 2
	realtimeQueueDepth      = 16
)

type realtimeChunk struct {
	pcm     []byte
	startMs int64
	endMs   int64
}

type chunkedRealtimeStream struct {
	client        *pwaRealtimeClient
	streamID      string
	anchor        time.Time
	callStartedAt time.Time
	segmenter     *speechSegmenter

	mu            sync.Mutex
	buf           []byte
	bufStart      int64
	totalSamples  int64
	sequence      int64
	closed        bool
	jobs          chan realtimeChunk
	done          chan struct{}
	finishOnce    sync.Once
	failedChunks  int
	succeededOnce bool
}

func newChunkedRealtimeStream(client *pwaRealtimeClient) *chunkedRealtimeStream {
	var callStartedAt time.Time
	if client.payload.CallStartedAt > 0 {
		callStartedAt = time.UnixMilli(client.payload.CallStartedAt).UTC()
	}
	return &chunkedRealtimeStream{
		client:        client,
		streamID:      "stt-" + randomRealtimeTaskID(),
		anchor:        time.Now().UTC(),
		callStartedAt: callStartedAt,
		segmenter:     newSpeechSegmenter(true),
		jobs:          make(chan realtimeChunk, realtimeQueueDepth),
		done:          make(chan struct{}),
	}
}

func (s *chunkedRealtimeStream) start() {
	s.setState(pipelineStatusProcessing, "")
	go s.worker()
	_ = s.client.sendJSON(map[string]any{"type": "realtime_transcription_status", "status": "listening", "message": "realtime transcription listening"})
}

func (s *chunkedRealtimeStream) sendAudio(pcm []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || len(pcm) < 2 {
		return
	}
	before, after := s.segmenter.feed(pcm)
	if before {

		s.buf = s.buf[:0]
		s.bufStart = s.totalSamples
	}
	if len(s.buf) == 0 {
		s.bufStart = s.totalSamples
	}
	s.buf = append(s.buf, pcm...)
	s.totalSamples += int64(len(pcm) / 2)
	if after {
		s.flushLocked()
		return
	}
	if !s.segmenter.speechSeen && len(s.buf) >= segmenterServerLimit*2 {
		s.buf = s.buf[:0]
		s.bufStart = s.totalSamples
	}
}

func (s *chunkedRealtimeStream) flushLocked() {
	samples := len(s.buf) / 2
	if samples < realtimeMinChunkSamples {
		s.buf = s.buf[:0]
		s.bufStart = s.totalSamples
		return
	}
	chunk := realtimeChunk{
		pcm:     append([]byte(nil), s.buf...),
		startMs: s.bufStart * 1000 / realtimeSampleRate,
		endMs:   (s.bufStart + int64(samples)) * 1000 / realtimeSampleRate,
	}
	s.buf = s.buf[:0]
	s.bufStart = s.totalSamples
	select {
	case s.jobs <- chunk:
	default:
		log.Printf("[jclaw-call] realtime transcription queue full call_session=%s stream=%s; chunk dropped", s.client.payload.CallSessionID, s.streamID)
	}
}

func (s *chunkedRealtimeStream) worker() {
	defer func() {
		s.mu.Lock()
		failed, succeeded := s.failedChunks, s.succeededOnce
		s.mu.Unlock()
		switch {
		case failed > 0 && !succeeded:
			s.setState(pipelineStatusFailed, "transcription_failed")
		case failed > 0:
			s.setState(pipelineStatusDegraded, fmt.Sprintf("transcription_failed_chunks=%d", failed))
		default:
			s.setState(pipelineStatusReady, "")
		}
		close(s.done)
	}()
	for chunk := range s.jobs {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		text, err := s.client.service.transcribeAudio(ctx, "segment.wav", "audio/wav", pcm16ToWAV(chunk.pcm, realtimeSampleRate))
		cancel()
		if err != nil {
			s.mu.Lock()
			s.failedChunks++
			s.mu.Unlock()
			log.Printf("[jclaw-call] realtime transcription chunk failed call_session=%s stream=%s: %v", s.client.payload.CallSessionID, s.streamID, err)
			_ = s.client.sendJSON(map[string]any{"type": "realtime_transcription_status", "status": "error", "message": truncateString(err.Error(), 300)})
			continue
		}
		s.mu.Lock()
		s.succeededOnce = true
		s.mu.Unlock()
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		s.client.service.realtime.broadcastCaption(s.client, s.enrichSegment(realtimeCaptionSegment{
			Text:    text,
			StartMs: chunk.startMs,
			EndMs:   chunk.endMs,
			Final:   true,
		}))
	}
}

func (s *chunkedRealtimeStream) enrichSegment(segment realtimeCaptionSegment) realtimeCaptionSegment {
	segment.StreamID = s.streamID
	segment.CapturedAt = s.anchor.Add(time.Duration(max(int64(0), segment.StartMs)) * time.Millisecond)
	if !s.callStartedAt.IsZero() {
		segment.CallOffsetMs = max(int64(0), segment.CapturedAt.Sub(s.callStartedAt).Milliseconds())
	} else {
		segment.CallOffsetMs = max(int64(0), segment.StartMs)
	}
	s.mu.Lock()
	s.sequence++
	segment.Sequence = s.sequence
	s.mu.Unlock()
	return segment
}

func (s *chunkedRealtimeStream) requestFinish() {
	s.finishOnce.Do(func() {
		s.mu.Lock()
		if !s.closed {
			if s.segmenter.speechSeen {
				s.flushLocked()
			}
			s.closed = true
			close(s.jobs)
		}
		s.mu.Unlock()
	})
}

func (s *chunkedRealtimeStream) finishGracefully(timeout time.Duration) {
	if s == nil {
		return
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	s.requestFinish()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.done:
	case <-timer.C:
		s.setState(pipelineStatusDegraded, "transcription_finish_timeout")
	}
}

func (s *chunkedRealtimeStream) setState(status, detail string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.client.service.registerRealtimeTranscriptStream(ctx, s.client.payload.CallSessionID, s.streamID, s.client.payload.Username, s.anchor, status, detail); err != nil {
		log.Printf("[jclaw-call] update realtime stream session=%s stream=%s status=%s: %v", s.client.payload.CallSessionID, s.streamID, status, err)
	}
}
