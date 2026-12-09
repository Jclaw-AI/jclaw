package chat

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

const chatMaxAudioBytes = 8 << 20

func (s *Service) transcribeAudio(ctx context.Context, data []byte, mime string) (string, error) {
	if len(data) == 0 {
		return "", errors.New("empty audio")
	}
	if mime == "" || mime == "application/octet-stream" {
		mime = "audio/webm"
	}
	content := []map[string]any{
		{"type": "input_audio", "input_audio": map[string]any{"data": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}},
	}
	var lastErr error = errors.New("no ASR model configured")
	for _, model := range s.config.ASRModels {
		payload := map[string]any{
			"model":       model,
			"messages":    []map[string]any{{"role": "user", "content": content}},
			"stream":      false,
			"asr_options": map[string]any{"enable_itn": true},
		}
		raw, err := s.postAICompletion(ctx, payload)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", model, err)
			continue
		}
		if text := strings.TrimSpace(extractAIReply(raw)); text != "" {
			return text, nil
		}
		lastErr = fmt.Errorf("%s: empty transcript", model)
	}
	return "", lastErr
}

func (s *Service) downloadResourceFileAsUser(ctx context.Context, identity requestauth.Identity, fileID string, limit int64) ([]byte, string, error) {
	base := strings.TrimRight(strings.TrimSpace(s.config.ResourceURL), "/")
	if base == "" || strings.TrimSpace(fileID) == "" {
		return nil, "", errors.New("resource file unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/resources/files/"+url.PathEscape(fileID), nil)
	if err != nil {
		return nil, "", err
	}
	s.signAsUser(req, identity)
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("resource file HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", errors.New("file too large")
	}
	return data, strings.TrimSpace(strings.Split(res.Header.Get("Content-Type"), ";")[0]), nil
}

func (s *Service) signAsUser(req *http.Request, identity requestauth.Identity) {
	if secret := strings.TrimSpace(s.config.SessionSecret); secret != "" {
		if token := requestauth.SignIdentityToken(secret, identity, 2*time.Minute); token != "" {
			req.Header.Set("X-JClaw-Session", token)
		}
	}
	if username := strings.TrimSpace(identity.Username); username != "" {
		req.Header.Set("X-JClaw-Username", strings.ToLower(username))
	}
}
