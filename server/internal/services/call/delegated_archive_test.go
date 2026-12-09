package call

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestCallHistoryNestedOnlyAllowsParticipants(t *testing.T) {
	store := NewMemoryCallStore()
	svc := &Service{config: Config{CallsBridgeToken: "history-token", SessionSecret: "session-secret"}, store: store}
	for _, session := range []CallHistorySession{
		{
			ID: "ordinary-call", InitiatorUsername: "alice",
			InvitedUsernames: []string{"bob"}, JoinedUsernames: []string{"carol"},
		},
		{
			ID:                "delegated-call",
			InitiatorUsername: "sunqinxue", InvitedUsernames: []string{"lisi"},
		},
	} {
		if _, err := store.UpsertHistory(context.Background(), session); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name       string
		sessionID  string
		username   string
		wantStatus int
	}{
		{"ordinary initiator", "ordinary-call", "alice", http.StatusOK},
		{"ordinary invited", "ordinary-call", "bob", http.StatusOK},
		{"ordinary joined", "ordinary-call", "carol", http.StatusOK},
		{"ordinary unrelated", "ordinary-call", "mallory", http.StatusNotFound},
		{"delegated requester", "delegated-call", "sunqinxue", http.StatusOK},
		{"delegated recipient", "delegated-call", "lisi", http.StatusOK},
		{"delegated unrelated", "delegated-call", "mallory", http.StatusNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/calls/"+test.sessionID, nil)
			req.Header.Set("X-Calls-Bridge-Token", "history-token")
			req.Header.Set("X-JClaw-Username", test.username)
			res := httptest.NewRecorder()
			svc.Routes().ServeHTTP(res, req)
			if res.Code != test.wantStatus {
				t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
			}
		})
	}

	sessionReq := httptest.NewRequest(http.MethodGet, "/api/calls/ordinary-call", nil)
	sessionReq.Header.Set("X-JClaw-Session", requestauth.SignIdentityToken(
		"session-secret", requestauth.Identity{Username: "mallory"}, time.Minute,
	))
	sessionRes := httptest.NewRecorder()
	svc.Routes().ServeHTTP(sessionRes, sessionReq)
	if sessionRes.Code != http.StatusNotFound {
		t.Fatalf("signed session status=%d body=%s", sessionRes.Code, sessionRes.Body.String())
	}
}

func TestCallHistoryNestedRejectsNonParticipantBeforeRecordingAccess(t *testing.T) {
	store := NewMemoryCallStore()
	svc := &Service{config: Config{CallsBridgeToken: "history-token"}, store: store}
	if _, err := store.UpsertHistory(context.Background(), CallHistorySession{
		ID: "private-call", InitiatorUsername: "alice", InvitedUsernames: []string{"bob"},
		RecordingFileID: "private-recording",
	}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		"/api/calls/private-call/recording",
		"/api/calls/private-call/recording/stream",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Calls-Bridge-Token", "history-token")
		req.Header.Set("X-JClaw-Username", "mallory")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusNotFound || !strings.Contains(res.Body.String(), "not found") {
			t.Fatalf("path=%s status=%d body=%s", path, res.Code, res.Body.String())
		}
	}
}

func TestCallHistoryArtifactStatusIsMonotonic(t *testing.T) {
	store := NewMemoryCallStore()
	ctx := context.Background()
	if _, err := store.UpsertHistory(ctx, CallHistorySession{
		ID: "call-monotonic", RecordingStatus: "failed", RecordingError: "upload_failed",
		TranscriptStatus: "failed", TranscriptError: "asr_failed",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertHistory(ctx, CallHistorySession{
		ID: "call-monotonic", RecordingStatus: "ready", RecordingFileID: "file-1",
		TranscriptStatus: "ready", Transcript: "完整转写",
		SummaryPostStatus: "ready", SummaryPostID: "post-1",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := store.UpsertHistory(ctx, CallHistorySession{
		ID: "call-monotonic", RecordingStatus: "processing", RecordingError: "late_error",
		TranscriptStatus: "failed", TranscriptError: "late_asr_error",
		SummaryPostStatus: "failed", SummaryPostError: "late_post_error",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.RecordingStatus != "ready" || got.RecordingError != "" || got.TranscriptStatus != "ready" || got.TranscriptError != "" ||
		got.RecordingFileID != "file-1" || got.SummaryPostStatus != "ready" || got.SummaryPostError != "" {
		t.Fatalf("artifact status regressed: %#v", got)
	}
}
