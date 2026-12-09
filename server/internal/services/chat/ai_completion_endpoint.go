package chat

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func aiCompletionURL(base string) (string, error) {
	endpoint, err := url.Parse(strings.TrimSpace(base))
	if err != nil || endpoint.Host == "" || endpoint.User != nil ||
		(endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return "", fmt.Errorf("invalid AI completion base URL")
	}
	path := strings.TrimRight(endpoint.EscapedPath(), "/")
	switch {
	case strings.HasSuffix(path, "/chat/completions"):
	case strings.HasSuffix(path, "/v1"):
		path += "/chat/completions"
	default:
		path += "/v1/chat/completions"
	}
	decodedPath, err := url.PathUnescape(path)
	if err != nil {
		return "", fmt.Errorf("invalid AI completion URL path")
	}
	endpoint.Path = decodedPath
	endpoint.RawPath = path
	endpoint.Fragment = ""
	return endpoint.String(), nil
}

func aiCompletionProviderPayload(target string, payload map[string]any) map[string]any {
	endpoint, err := url.Parse(target)
	if err != nil || !strings.HasPrefix(strings.ToLower(chatAnyString(payload["model"])), "qwen") {
		return payload
	}
	switch strings.ToLower(endpoint.Hostname()) {
	case "dashscope.aliyuncs.com", "dashscope-intl.aliyuncs.com", "dashscope-us.aliyuncs.com":
	default:
		return payload
	}
	forced := false
	switch choice := payload["tool_choice"].(type) {
	case string:
		forced = choice == "required"
	case map[string]any:
		forced = choice["type"] == "function"
	}
	if !forced {
		return payload
	}
	request := make(map[string]any, len(payload)+1)
	for key, value := range payload {
		request[key] = value
	}
	request["enable_thinking"] = false
	return request
}

func aiCompletionFailureCategory(status int, err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return "invalid_request"
	case status == http.StatusUnauthorized:
		return "authentication_failed"
	case status == http.StatusForbidden:
		return "access_denied"
	case status == http.StatusNotFound:
		return "endpoint_or_model_not_found"
	case status == http.StatusTooManyRequests:
		return "rate_limited"
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		return "timeout"
	case status >= http.StatusInternalServerError:
		return "upstream_unavailable"
	case status > 0:
		return "upstream_rejected"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "transport_error"
}

func aiCompletionStatusError(status int) error {
	return fmt.Errorf("AI HTTP %d: %s", status, aiCompletionFailureCategory(status, nil))
}

type aiCompletionTransportError struct{ cause error }

func (err *aiCompletionTransportError) Error() string {
	return "AI request failed: " + aiCompletionFailureCategory(0, err.cause)
}

func (err *aiCompletionTransportError) Unwrap() error { return err.cause }

func logAICompletionFailure(ctx context.Context, target string, payload map[string]any, status int, err error) {
	endpoint, parseErr := url.Parse(target)
	if parseErr != nil {
		return
	}

	log.Printf("ai_completion_failure host=%q path=%q model=%q status=%d category=%s canceled=%t",
		endpoint.Hostname(), endpoint.EscapedPath(), chatAnyString(payload["model"]), status,
		aiCompletionFailureCategory(status, err), ctx.Err() != nil)
}
