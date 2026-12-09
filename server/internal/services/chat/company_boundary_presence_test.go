package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestCompanyBoundaryPresence(t *testing.T) {
	received := make(chan []string, 4)
	activity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Recipients []string `json:"recipients"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sort.Strings(body.Recipients)
		received <- body.Recipients
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	defer activity.Close()

	svc, handler := newCompanyBoundaryChatService(t)
	svc.config.EventsURL = activity.URL
	svc.presence = &presenceService{owner: svc, store: newMemoryPresenceStore(), ttl: time.Minute, last: map[string]presenceState{}}

	snapshot := companyTestCall(t, handler, "alice", http.MethodGet, "/api/presence", "").Body.String()
	if !strings.Contains(snapshot, `"bob"`) || strings.Contains(snapshot, `"sam"`) {
		t.Fatalf("快照应有本部的 bob、没有子公司的 sam: %s", snapshot)
	}
	asked := companyTestCall(t, handler, "alice", http.MethodGet, "/api/presence?usernames=sam,bob", "").Body.String()
	if strings.Contains(asked, `"sam"`) || !strings.Contains(asked, `"bob"`) {
		t.Fatalf("点名要别家的人也不给: %s", asked)
	}
	if boss := companyTestCall(t, handler, "boss", http.MethodGet, "/api/presence?usernames=sam", "").Body.String(); !strings.Contains(boss, `"sam"`) {
		t.Fatalf("对照组:view_all 看得到 sam 的在线状态: %s", boss)
	}

	recipientsFor := func(username string) string {
		t.Helper()
		svc.postPresenceEvent(presenceView{Username: username, State: presenceOnline})
		select {
		case got := <-received:
			return strings.Join(got, ",")
		case <-time.After(2 * time.Second):
			t.Fatalf("没有推送 %s 的状态变化", username)
			return ""
		}
	}
	if got := recipientsFor("sam"); got != "boss,sam" {
		t.Fatalf("子公司 sam 的状态只推给 sam 本人和 view_all 的 boss, got %s", got)
	}
	if got := recipientsFor("bob"); got != "alice,bob,boss" {
		t.Fatalf("对照组:本部 bob 的状态推给本部全员, got %s", got)
	}
}
