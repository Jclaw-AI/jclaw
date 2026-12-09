package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type desktopRateLimitMattermost struct {
	MattermostClient
	calls int
}

func (m *desktopRateLimitMattermost) Login(ctx context.Context, loginID string, password string) (MattermostLogin, error) {
	m.calls++
	return MattermostLogin{}, errors.New("invalid credentials")
}

type desktopRateLimitClock struct{ at time.Time }

func (c *desktopRateLimitClock) now() time.Time { return c.at }

func newDesktopRateLimitService(clock *desktopRateLimitClock) (*Service, *desktopRateLimitMattermost) {
	mm := &desktopRateLimitMattermost{}
	throttle := newDesktopLoginThrottle()
	throttle.now = clock.now
	return &Service{
		config:     Config{TrustedProxyCIDRs: "127.0.0.1/32,::1/128", TrustedProxyHeader: "X-Forwarded-For"},
		mattermost: mm,
		desktop:    throttle,
	}, mm
}

func postDesktop(handler http.HandlerFunc, path string, remoteAddr string, xff string, loginID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"login_id":%q,"password":"wrong"}`, loginID)))
	req.RemoteAddr = remoteAddr
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	res := httptest.NewRecorder()
	handler(res, req)
	return res
}

func TestDesktopLoginBucketKeyStripsTrustedProxiesFromRight(t *testing.T) {
	clock := &desktopRateLimitClock{at: time.Date(2026, 11, 1, 10, 0, 0, 0, time.FixedZone("JST", 9*3600))}
	svc, _ := newDesktopRateLimitService(clock)

	res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "127.0.0.1:41000", "1.1.1.1, 203.0.113.9, 127.0.0.1", "alice")
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", res.Code, res.Body.String())
	}
	if _, ok := svc.desktop.buckets["203.0.113.9"]; !ok {
		t.Fatalf("IP 桶 key 应为 203.0.113.9，实际 buckets=%v", svc.desktop.buckets)
	}
	if _, ok := svc.desktop.buckets["1.1.1.1"]; ok {
		t.Fatalf("伪造的第一跳 1.1.1.1 不应成为桶 key，buckets=%v", svc.desktop.buckets)
	}
}

func TestDesktopLoginForgedFirstHopRotationIsStillLimited(t *testing.T) {
	clock := &desktopRateLimitClock{at: time.Date(2026, 11, 1, 10, 0, 0, 0, time.FixedZone("JST", 9*3600))}
	svc, mm := newDesktopRateLimitService(clock)

	for i := 1; i <= 10; i++ {
		xff := fmt.Sprintf("198.51.100.%d, 203.0.113.9", i)
		res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "127.0.0.1:41000", xff, fmt.Sprintf("victim%d", i))
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401: %s", i, res.Code, res.Body.String())
		}
	}
	res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "127.0.0.1:41000", "198.51.100.11, 203.0.113.9", "victim11")
	if res.Code != http.StatusTooManyRequests {
		t.Fatalf("第 11 次（换伪造第一跳）status = %d, want 429: %s", res.Code, res.Body.String())
	}
	if mm.calls != 10 {
		t.Fatalf("被拒的请求不应再打到 Mattermost，calls=%d want 10", mm.calls)
	}
}

func TestDesktopLoginSameUsernameAcrossIPsIsLimited(t *testing.T) {
	clock := &desktopRateLimitClock{at: time.Date(2026, 11, 1, 10, 0, 0, 0, time.FixedZone("JST", 9*3600))}
	svc, mm := newDesktopRateLimitService(clock)

	for i := 1; i <= 10; i++ {
		loginID := "Alice"
		if i%2 == 0 {
			loginID = " ALICE "
		}
		res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", fmt.Sprintf("203.0.113.%d:41000", i), "", loginID)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401: %s", i, res.Code, res.Body.String())
		}
	}
	res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "203.0.113.200:41000", "", "alice")
	if res.Code != http.StatusTooManyRequests {
		t.Fatalf("同一用户名第 11 次（新 IP）status = %d, want 429: %s", res.Code, res.Body.String())
	}
	if strings.Contains(strings.ToLower(res.Body.String()), "alice") {
		t.Fatalf("429 文案不应带用户名: %s", res.Body.String())
	}
	if mm.calls != 10 {
		t.Fatalf("被拒的请求不应再打到 Mattermost，calls=%d want 10", mm.calls)
	}

	if res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "203.0.113.201:41000", "", "bob"); res.Code != http.StatusUnauthorized {
		t.Fatalf("其他用户名 status = %d, want 401: %s", res.Code, res.Body.String())
	}
}

func TestDesktopLoginUsernameBucketRecoversAfter15Minutes(t *testing.T) {
	clock := &desktopRateLimitClock{at: time.Date(2026, 11, 1, 10, 0, 0, 0, time.FixedZone("JST", 9*3600))}
	svc, _ := newDesktopRateLimitService(clock)

	for i := 1; i <= 10; i++ {
		postDesktop(svc.handleDesktopLogin, "/api/desktop/login", fmt.Sprintf("203.0.113.%d:41000", i), "", "carol")
	}
	clock.at = clock.at.Add(15*time.Minute - time.Second)
	if res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "203.0.113.50:41000", "", "carol"); res.Code != http.StatusTooManyRequests {
		t.Fatalf("14:59 后仍应被拒，status = %d: %s", res.Code, res.Body.String())
	}
	clock.at = clock.at.Add(2 * time.Second)
	if res := postDesktop(svc.handleDesktopLogin, "/api/desktop/login", "203.0.113.51:41000", "", "carol"); res.Code != http.StatusUnauthorized {
		t.Fatalf("15 分钟后应恢复（进入密码校验返回 401），status = %d: %s", res.Code, res.Body.String())
	}
}
