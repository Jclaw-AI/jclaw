package people

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

var (
	peopleMMDialTimeout           = 3 * time.Second
	peopleMMResponseHeaderTimeout = 5 * time.Second
	peopleMMClientTimeout         = 8 * time.Second

	peopleMMRenameSyncBudget = 5 * time.Second
	peopleMMCreateBudget     = 8 * time.Second
	peopleMMPostCreateBudget = 3 * time.Second
	peopleLocalStoreBudget   = 3 * time.Second
)

var peopleMattermostHTTPClient = newPeopleMattermostHTTPClient()

func newPeopleMattermostHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: peopleMMDialTimeout, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = peopleMMDialTimeout
	transport.ResponseHeaderTimeout = peopleMMResponseHeaderTimeout
	transport.IdleConnTimeout = 90 * time.Second
	return &http.Client{Transport: transport, Timeout: peopleMMClientTimeout}
}

func isPeopleTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func mmSyncStatus(err error) map[string]any {
	switch {
	case err == nil:
		return map[string]any{"status": "ok"}
	case isPeopleTimeout(err):
		return map[string]any{"status": "timeout", "retryable": true, "message": "已保存。聊天里的显示名暂未同步（聊天服务响应超时），可稍后再保存一次。"}
	default:
		return map[string]any{"status": "failed", "retryable": true, "message": "已保存。聊天里的显示名同步失败，可稍后再保存一次。"}
	}
}
