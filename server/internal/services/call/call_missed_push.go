package call

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (s *Service) dispatchCallMissedPush(invite CallInvite, recipients []string) {
	workerURL := strings.TrimRight(strings.TrimSpace(s.config.WorkerURL), "/")
	token := strings.TrimSpace(s.config.PushDispatchToken)
	if workerURL == "" || token == "" || len(recipients) == 0 {
		return
	}
	callerName := firstString(strings.TrimSpace(invite.CallerDisplay), normalizeUsername(invite.Caller), "JClaw")
	payload := map[string]any{
		"recipients":   recipients,
		"title":        "未接来电",
		"body":         callerName,
		"kind":         "call-missed",
		"tag":          "call-missed-" + invite.CallSessionID,
		"collapseId":   "call-missed-" + invite.CallSessionID,
		"threadId":     "call-" + invite.CallSessionID,
		"sound":        "default",
		"highPriority": true,
		"url":          "/workbench-next/?tab=chat",
		"data": map[string]any{
			"kind":            "call_missed",
			"call_session_id": invite.CallSessionID,
			"room":            invite.Room,
			"channel_id":      invite.ChannelID,
			"caller":          normalizeUsername(invite.Caller),
			"caller_name":     callerName,
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), incomingCallPushDispatchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, workerURL+"/api/push/dispatch", bytes.NewReader(bodyBytes))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-JClaw-Service-Token", token)
	res, err := (&http.Client{Timeout: incomingCallPushDispatchTimeout}).Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
}
