package chat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/orgboundary"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func contactNames(contacts []ContactRecord) string {
	names := []string{}
	for _, contact := range contacts {
		names = append(names, normalizeUsername(contact.Username))
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func TestCompanyBoundaryAssistantContacts(t *testing.T) {
	svc, _ := newCompanyBoundaryChatService(t)
	ctx := context.Background()

	alice, err := svc.assistantContacts(withCompanyViewer(ctx, requestauth.Identity{Username: "alice"}))
	if err != nil || contactNames(alice) != "alice,bob,boss" {
		t.Fatalf("alice 的助手名录应只有本部: %s %v", contactNames(alice), err)
	}
	sam, _ := svc.assistantContacts(withCompanyViewer(ctx, requestauth.Identity{Username: "sam"}))

	if contactNames(sam) != "boss,sam" {
		t.Fatalf("子公司社长的助手名录应只有本公司 + 持 view_all 的人: %s", contactNames(sam))
	}
	boss, _ := svc.assistantContacts(withCompanyViewer(ctx, requestauth.Identity{Username: "boss"}))
	if contactNames(boss) != "alice,bob,boss,sam" {
		t.Fatalf("对照组:view_all 的助手名录是全员: %s", contactNames(boss))
	}
	if none, _ := svc.assistantContacts(ctx); len(none) != 0 {
		t.Fatalf("分了公司之后,没有提问人的入口必须拿到空名录: %s", contactNames(none))
	}

	svc.boundary = orgboundary.New(nil)
	if all, _ := svc.assistantContacts(ctx); contactNames(all) != "alice,bob,boss,sam" {
		t.Fatalf("单公司时没有提问人也应给全员: %s", contactNames(all))
	}

	if raw, _ := svc.contactsCached(withCompanyViewer(ctx, requestauth.Identity{Username: "sam"})); contactNames(raw) != "alice,bob,boss,sam" {
		t.Fatalf("contactsCached 必须是全员: %s", contactNames(raw))
	}
}

func TestCompanyViewerMiddlewarePutsSessionIntoContext(t *testing.T) {
	svc, _ := newCompanyBoundaryChatService(t)
	var seen string
	handler := svc.withCompanyViewerMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if identity, ok := companyViewerFrom(r.Context()); ok {
			seen = identity.Username
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	addChatSession(t, req, "sam", "system_user")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if seen != "sam" {
		t.Fatalf("ctx 里应有提问人 sam, got %q", seen)
	}
	seen = ""
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	if seen != "" {
		t.Fatalf("没有会话的请求 ctx 里不应有提问人, got %q", seen)
	}
}
