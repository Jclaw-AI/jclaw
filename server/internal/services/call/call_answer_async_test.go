package call

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestIncomingAnswerDoesNotWaitForSlowCallRecordUpdate(t *testing.T) {
	const (
		postID   = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
		mmDelay  = 2 * time.Second
		maxReply = 500 * time.Millisecond
	)
	release := make(chan struct{})
	patched := make(chan string, 1)
	mattermost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(mmDelay):
		case <-release:
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"message": "test finished"})
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == "/api/v4/posts/"+postID {
			select {
			case patched <- r.URL.Path:
			default:
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": postID})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "unexpected " + r.Method + " " + r.URL.Path})
	}))
	defer mattermost.Close()
	defer close(release)

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.MatchExpectationsInOrder(false)

	store := NewMemoryCallStore()
	invite, err := store.Create(context.Background(), CallInvite{
		CallSessionID: "call-answer-async", Room: "jclaw-vr-answer-async",

		ChannelID: syntheticCallChannelPrefix + "answer-async",
		Caller:    "kimura", Participants: []string{"kimura", "tanakamisaki"},
	})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	mock.ExpectQuery("SELECT COALESCE\\(metadata->>'call_record_post_id',''\\)").
		WithArgs(invite.CallSessionID).
		WillReturnRows(sqlmock.NewRows([]string{"call_record_post_id"}).AddRow(postID))
	mock.ExpectQuery("SELECT COALESCE\\(u.username, ''\\)").
		WithArgs(invite.CallSessionID).
		WillReturnRows(sqlmock.NewRows([]string{"username"}).AddRow("tanakamisaki"))

	svc := &Service{
		store: store,
		db:    db,
		config: Config{
			MattermostAPIURL:        mattermost.URL,
			MattermostBotToken:      "bot-token",
			CallsRecordingStateFile: filepath.Join(t.TempDir(), "rec.json"),
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/incoming-call/answer", strings.NewReader(`{"call_session_id":"`+invite.CallSessionID+`"}`))
	req.Header.Set("X-JClaw-Username", "tanakamisaki")
	res := httptest.NewRecorder()
	started := time.Now()
	svc.handleIncomingAnswer(res, req)
	elapsed := time.Since(started)

	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"ok":true`) {
		t.Fatalf("answer status=%d body=%s", res.Code, res.Body.String())
	}
	if elapsed > maxReply {
		t.Fatalf("answer took %s, must not wait for the call card update (limit %s)", elapsed, maxReply)
	}
	history, found, err := store.GetHistory(context.Background(), invite.CallSessionID)
	if err != nil || !found || history.Status != "answered" {
		t.Fatalf("history status=%q found=%v err=%v, want answered", history.Status, found, err)
	}

	select {
	case <-patched:
	case <-time.After(mmDelay + 5*time.Second):
		t.Fatal("background call card patch never reached Mattermost")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateCallRecordAsyncSurvivesCancelAndPanic(t *testing.T) {
	svc := &Service{}
	called := make(chan error, 1)
	svc.callRecordUpdater = func(ctx context.Context, invite CallInvite, reason string) {
		if _, ok := ctx.Deadline(); !ok {
			called <- context.DeadlineExceeded
			return
		}
		called <- ctx.Err()
	}
	reqCtx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.updateCallRecordAsync(reqCtx, CallInvite{CallSessionID: "call-cancel"}, "")
	select {
	case err := <-called:
		if err != nil {
			t.Fatalf("background ctx err=%v, want live ctx with deadline", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("background updater never ran")
	}

	var panicked atomic.Bool
	done := make(chan struct{})
	svc.callRecordUpdater = func(context.Context, CallInvite, string) {
		panicked.Store(true)
		defer close(done)
		panic("boom")
	}
	svc.updateCallRecordAsync(context.Background(), CallInvite{CallSessionID: "call-panic"}, "")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("panicking updater never ran")
	}
	if !panicked.Load() {
		t.Fatal("updater did not run")
	}
}
