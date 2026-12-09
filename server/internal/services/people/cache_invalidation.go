package people

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func (s *Service) invalidateChatPeopleCache(ctx context.Context, username string) (bool, string) {
	base := strings.TrimRight(strings.TrimSpace(s.config.ChatURL), "/")
	token := strings.TrimSpace(s.config.InternalEventToken)
	if base == "" || token == "" {
		return false, ""
	}
	body, _ := json.Marshal(map[string]any{"username": normalizeUsername(username), "domains": []string{"people"}})
	requestCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, base+"/api/internal/assistant-cache/invalidate", bytes.NewReader(body))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Internal-Token", token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, "chat 通讯录缓存失效失败:" + err.Error()
	}
	defer res.Body.Close()
	responseBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false, fmt.Sprintf("chat 通讯录缓存失效失败:HTTP %d %s", res.StatusCode, strings.TrimSpace(string(responseBody)))
	}
	return true, ""
}
