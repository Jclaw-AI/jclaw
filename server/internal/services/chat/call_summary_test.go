package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/requestauth"
)

func TestCallSummaryRefsFromPostsDeduplicatesByVersion(t *testing.T) {
	post := func(version any) map[string]any {
		return map[string]any{"channel_id": "channel-1", "props": map[string]any{"jclaw_call_summary": map[string]any{
			"call_session_id": "call-1", "summary_version": version,
		}}}
	}
	refs := callSummaryRefsFromPosts([]map[string]any{post(float64(1)), post(float64(1)), post("2"), {"props": map[string]any{}}})
	if len(refs) != 2 {
		t.Fatalf("refs = %#v", refs)
	}
	if refs[0] != (callSummaryRef{CallSessionID: "call-1", SummaryVersion: 1, ChannelID: "channel-1"}) || refs[1].SummaryVersion != 2 {
		t.Fatalf("refs = %#v", refs)
	}
}

func TestCallSummaryPostIDsDeduplicates(t *testing.T) {
	ids := callSummaryPostIDs([]map[string]any{
		{"id": "post-1", "message": "📞 **通话纪要**\n\n【通话概要】..."},
		{"id": "post-1", "message": "📞 **通话纪要**\n\n【通话概要】..."},
		{"id": " ", "message": "📞 **通话纪要**\n\n【通话概要】..."},
		{"id": "post-ignored", "message": "普通聊天"},
		{"id": "post-2", "message": "【通话概要】确认事项"},
	})
	if len(ids) != 2 || ids[0] != "post-1" || ids[1] != "post-2" {
		t.Fatalf("ids = %#v", ids)
	}
}

func TestCallSummaryPostChannelIDsFiltersSummaryPosts(t *testing.T) {
	got := callSummaryPostChannelIDs([]map[string]any{
		{"id": "post-1", "channel_id": "channel-1", "message": "📞 **通话纪要**\n\n【通话概要】..."},
		{"id": "post-2", "channel_id": "channel-2", "message": "普通聊天"},
		{"id": "post-3", "channel_id": " ", "message": "【通话概要】..."},
	})
	if len(got) != 1 || got["post-1"] != "channel-1" {
		t.Fatalf("channels = %#v", got)
	}
}

func TestValidCallSummaryPostRefAllowsLegacyVersionZero(t *testing.T) {
	ref := callSummaryRef{CallSessionID: "11111111-1111-1111-1111-111111111111", ChannelID: "channel-1"}
	if !validCallSummaryPostRef("summary-post-1", ref) {
		t.Fatal("legacy summary_post_id rows without summary_version must remain eligible for lazy backfill")
	}
	ref.SummaryVersion = 1
	if !validCallSummaryPostRef("summary-post-1", ref) {
		t.Fatal("current summary_post_id rows must remain valid")
	}
	ref.SummaryVersion = -1
	if validCallSummaryPostRef("summary-post-1", ref) {
		t.Fatal("negative versions are invalid")
	}
	ref = callSummaryRef{CallSessionID: "11111111-1111-1111-1111-111111111111", SummaryVersion: 0}
	if validCallSummaryPostRef("summary-post-1", ref) {
		t.Fatal("channel_id is still required to avoid cross-channel attachment")
	}
}

func TestMissingCallSummaryPostIDSetSkipsResolvedRefs(t *testing.T) {
	missing := missingCallSummaryPostIDSet([]string{"post-1", "post-2", "post-2", " "}, map[string]callSummaryRef{
		"post-1": {CallSessionID: "call-1", ChannelID: "channel-1"},
	})
	if len(missing) != 1 {
		t.Fatalf("missing = %#v", missing)
	}
	if _, ok := missing["post-2"]; !ok {
		t.Fatalf("post-2 should remain missing: %#v", missing)
	}
}

func TestCallHistoryEndpointNormalizesBase(t *testing.T) {
	got, err := callHistoryEndpoint("http://127.0.0.1:3460/", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:3460/api/calls/history?limit=200" {
		t.Fatalf("endpoint = %q", got)
	}
	got, err = callHistoryEndpoint("http://127.0.0.1:3460/", "channel-1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:3460/api/calls/history?channelId=channel-1&limit=200" {
		t.Fatalf("channel endpoint = %q", got)
	}
}

func TestMissingCallSummaryChannelIDsReturnsSortedUniqueChannels(t *testing.T) {
	got := missingCallSummaryChannelIDs(map[string]struct{}{"post-1": {}, "post-2": {}, "post-3": {}}, map[string]string{
		"post-1": "channel-b",
		"post-2": "channel-a",
		"post-3": "channel-b",
	})
	if len(got) != 2 || got[0] != "channel-a" || got[1] != "channel-b" {
		t.Fatalf("channels = %#v", got)
	}
}

func TestAddCallHistoryFallbackAuthHeadersUsesBridgeTokenAndSignedIdentity(t *testing.T) {
	source := httptest.NewRequest(http.MethodGet, "/api/chat/messages", nil)
	token := requestauth.SignIdentityToken("session-secret", requestauth.Identity{UID: "user-1", Username: "alice"}, time.Hour)
	source.AddCookie(&http.Cookie{Name: requestauth.SessionCookieName, Value: token})
	target, err := http.NewRequest(http.MethodGet, "http://call.test/api/calls/history", nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{SessionSecret: "session-secret", CallsBridgeToken: "bridge-token"}}
	svc.addCallHistoryFallbackAuthHeaders(target, source)
	if got := target.Header.Get("X-Calls-Bridge-Token"); got != "bridge-token" {
		t.Fatalf("bridge token header = %q", got)
	}
	if got := target.Header.Get("X-JClaw-Username"); got != "alice" {
		t.Fatalf("username header = %q", got)
	}
	if got := target.Header.Get("X-JClaw-User-ID"); got != "user-1" {
		t.Fatalf("user id header = %q", got)
	}
	if got := target.Header.Get("Cookie"); !strings.Contains(got, requestauth.SessionCookieName+"=") {
		t.Fatalf("cookie header was not forwarded")
	}
}

func TestLegacyCallSessionStatusNormalizes(t *testing.T) {
	if legacyCallSessionStatus("completed") != "ended" {
		t.Fatal("completed should map to ended")
	}
	if legacyCallSessionStatus("DECLINED") != "declined" {
		t.Fatal("known statuses should be lower-cased")
	}
	if legacyCallSessionStatus("surprise") != "ended" {
		t.Fatal("unknown status should default to ended")
	}
}

func TestAssembleChatCallSummariesBuildsStableSectionsAndTask(t *testing.T) {
	rows := []chatCallSummaryRow{
		{
			CallSessionID: "call-1", ChannelID: "channel-1", SchemaVersion: 1, SummaryVersion: 2, Overview: "概要",
			Section: "topic", Item: chatCallSummaryItem{ID: "item-2", Content: "第二条", ordinal: 1},
		},
		{
			CallSessionID: "call-1", ChannelID: "channel-1", SchemaVersion: 1, SummaryVersion: 2, Overview: "概要",
			Section: "topic", Item: chatCallSummaryItem{ID: "item-1", Content: "第一条", ordinal: 0},
			TaskID: "task-1", Destination: "assigned", TaskStatus: "open", Assignee: "alice", PlanDate: "2026-07-14",
		},
	}
	ref := callSummaryRef{CallSessionID: "call-1", SummaryVersion: 2, ChannelID: "channel-1"}
	summary, ok := assembleChatCallSummaries(rows)[ref]
	if !ok || summary.Overview != "概要" || len(summary.Sections) != 5 {
		t.Fatalf("summary = %#v", summary)
	}
	if summary.Sections[2].Type != "done" {
		t.Fatalf("done section 应在 decision 之后:%#v", summary.Sections)
	}
	if summary.Sections[0].Type != "topic" || len(summary.Sections[0].Items) != 2 || summary.Sections[0].Items[0].ID != "item-1" {
		t.Fatalf("topic section = %#v", summary.Sections[0])
	}
	task := summary.Sections[0].Items[0].Task
	if task == nil || task.ID != "task-1" || task.Assignee != "alice" || task.PlanDate != "2026-07-14" {
		t.Fatalf("task = %#v", task)
	}
	for _, section := range summary.Sections[1:] {
		if section.Items == nil || len(section.Items) != 0 {
			t.Fatalf("empty section must serialize as []: %#v", section)
		}
	}
	body, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"id":"item-2","content":"第二条","task":null`) {
		t.Fatalf("unlinked item did not serialize task:null: %s", body)
	}
}

func TestAttachCallSummariesRequiresExactVersion(t *testing.T) {
	makePost := func(version int) map[string]any {
		return map[string]any{"channel_id": "channel-1", "props": map[string]any{"jclaw_call_summary": map[string]any{
			"call_session_id": "call-1", "summary_version": version,
		}}}
	}
	current := makePost(2)
	old := makePost(1)
	ref := callSummaryRef{CallSessionID: "call-1", SummaryVersion: 2, ChannelID: "channel-1"}
	attachCallSummaries([]map[string]any{current, old}, map[callSummaryRef]chatCallSummary{
		ref: {CallSessionID: "call-1", SummaryVersion: 2, Overview: "current"},
	}, nil)
	if _, ok := current["jclaw_call_summary"]; !ok {
		t.Fatal("current summary was not attached")
	}
	if _, ok := old["jclaw_call_summary"]; ok {
		t.Fatal("old post must not receive a different summary version")
	}
	wrongChannel := makePost(2)
	wrongChannel["channel_id"] = "channel-2"
	attachCallSummaries([]map[string]any{wrongChannel}, map[callSummaryRef]chatCallSummary{
		ref: {CallSessionID: "call-1", SummaryVersion: 2, Overview: "current"},
	}, nil)
	if _, ok := wrongChannel["jclaw_call_summary"]; ok {
		t.Fatal("post from another channel must not receive the call summary")
	}
}

func TestAttachCallSummariesFallsBackToSummaryPostID(t *testing.T) {
	post := map[string]any{"id": "summary-post-1", "channel_id": "channel-1"}
	ref := callSummaryRef{CallSessionID: "call-1", SummaryVersion: 2, ChannelID: "channel-1"}
	attachCallSummaries([]map[string]any{post}, map[callSummaryRef]chatCallSummary{
		ref: {CallSessionID: "call-1", SummaryVersion: 2, Overview: "fallback"},
	}, map[string]callSummaryRef{"summary-post-1": ref})
	got, _ := post["jclaw_call_summary"].(chatCallSummary)
	if got.Overview != "fallback" {
		t.Fatalf("summary = %#v", post["jclaw_call_summary"])
	}

	wrongChannel := map[string]any{"id": "summary-post-1", "channel_id": "channel-2"}
	attachCallSummaries([]map[string]any{wrongChannel}, map[callSummaryRef]chatCallSummary{
		ref: {CallSessionID: "call-1", SummaryVersion: 2, Overview: "fallback"},
	}, map[string]callSummaryRef{"summary-post-1": ref})
	if _, ok := wrongChannel["jclaw_call_summary"]; ok {
		t.Fatal("summary_post_id fallback must still require matching channel")
	}
}

func TestParseLegacyCallSummaryMarkdownExtractsTaskableSections(t *testing.T) {
	markdown := `📞 **通话纪要**

【通话概要】
本次讨论围绕登录异常和模拟器观察展开。

【讨论议题】
- 张三反馈重新登录后已有反应。
1. 田中 美咲提到需要在电脑上看模拟器。
- 张三反馈重新登录后已有反应。

【关键决定】
未明确

【待办事项】
• 孙勤学检查桌面端连接消失的问题

【下次行动】
暂无

---

**📝 转写全文**

张三: 这句转写不能进入下次行动。
`
	summary, ok := parseLegacyCallSummaryMarkdown(markdown)
	if !ok {
		t.Fatal("expected legacy summary to parse")
	}
	if summary.Overview != "本次讨论围绕登录异常和模拟器观察展开。" {
		t.Fatalf("overview = %q", summary.Overview)
	}
	if len(summary.Topics) != 2 || summary.Topics[0].Content != "张三反馈重新登录后已有反应。" || summary.Topics[1].Content != "田中 美咲提到需要在电脑上看模拟器。" {
		t.Fatalf("topics = %#v", summary.Topics)
	}
	if len(summary.Decisions) != 0 {
		t.Fatalf("empty decision placeholder must be ignored: %#v", summary.Decisions)
	}
	if len(summary.Todos) != 1 || summary.Todos[0].Content != "孙勤学检查桌面端连接消失的问题" {
		t.Fatalf("todos = %#v", summary.Todos)
	}
	if len(summary.NextActions) != 0 {
		t.Fatalf("transcript must not be parsed as next actions: %#v", summary.NextActions)
	}
	if got := legacyCallSummaryItemCount(summary); got != 3 {
		t.Fatalf("item count = %d", got)
	}
}

func TestParseLegacyCallSummaryMarkdownKeepsDoneAfterDBSchemaAllowsIt(t *testing.T) {
	summary, ok := parseLegacyCallSummaryMarkdown(`【通话概要】概要

【已完成事项】
- 已经修好 A

【待办事项】
- 继续验证 B`)
	if !ok {
		t.Fatal("expected summary to parse")
	}
	if len(summary.Done) != 1 || summary.Done[0].Content != "已经修好 A" {
		t.Fatalf("done = %#v", summary.Done)
	}
	if len(summary.Todos) != 1 || summary.Todos[0].Content != "继续验证 B" {
		t.Fatalf("todos = %#v", summary.Todos)
	}
}

func TestSQLChatMessagesBackfillsLegacyCallSummaryPostgresIntegration(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed legacy call-summary backfill test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{
		Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatal(err)
	}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	channelID := "itest-summary-channel-" + suffix
	postID := "itest-summary-post-" + suffix
	callID := uuid.NewString()
	if _, err := db.ExecContext(ctx, `
INSERT INTO chat_channels (id, type, display_name)
VALUES ($1, 'group', 'integration summary channel')`, channelID); err != nil {
		t.Fatal(err)
	}
	botUsername := "itest-summary-bot-" + suffix
	viewerUsername := "itest-summary-viewer-" + suffix

	defer func() {
		cleanupCtx := context.Background()
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM chat_messages WHERE legacy_post_id = $1`, postID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM call_sessions WHERE id = $1::uuid`, callID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM chat_channels WHERE id = $1`, channelID)
		_, _ = db.ExecContext(cleanupCtx, `DELETE FROM users WHERE username = ANY($1)`, []string{botUsername, viewerUsername})
	}()
	if _, err := db.ExecContext(ctx, `
INSERT INTO call_sessions (id, legacy_call_id, room_name, channel_id, status, metadata)
VALUES ($1::uuid, $1, 'integration-summary-room', $2, 'ended', jsonb_build_object('summary_post_id', $3::text))`,
		callID, channelID, postID,
	); err != nil {
		t.Fatal(err)
	}
	store := NewSQLChatStore(db)
	if _, err := store.Send(ctx, MessageRecord{
		ID:        postID,
		ChannelID: channelID,
		Username:  botUsername,
		Type:      "markdown",
		Message: `📞 **通话纪要**

【通话概要】
本次会议确认旧纪要任务化验证。

【讨论议题】
- 孙勤学确认旧纪要是否可以逐条任务化。
- 李四确认分派入口是否可以打开。

【关键决定】
- 旧纪要需要在消息读取时补成结构化条目。

【待办事项】
- Codex 继续发布到 jclaw-next 并完成业务 smoke。

【下次行动】
- 用户刷新测试群查看逐条菜单。

---

**📝 转写全文**

孙勤学: 这句不能进入任务条目。`,
		Props: map[string]any{"from_bot": "true"},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := store.AddMembers(ctx, channelID, []string{viewerUsername}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{config: Config{CallSummaryEnabled: true, SessionSecret: "test-secret"}, store: store, db: db}
	req := httptest.NewRequest(http.MethodGet, "/api/chat/messages?channel_id="+channelID, nil)
	addChatSessionPayload(t, req, map[string]any{"username": viewerUsername})
	res := httptest.NewRecorder()
	svc.handleMessages(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var payload struct {
		Posts []map[string]any `json:"posts"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Posts) != 1 {
		t.Fatalf("posts = %#v", payload.Posts)
	}
	summary, _ := payload.Posts[0]["jclaw_call_summary"].(map[string]any)
	if summary == nil {
		t.Fatalf("post missing jclaw_call_summary: %#v", payload.Posts[0])
	}
	if got := summary["summary_version"]; got != float64(1) {
		t.Fatalf("summary_version = %#v, summary=%#v", got, summary)
	}
	sections, _ := summary["sections"].([]any)
	totalItems := 0
	for _, raw := range sections {
		section, _ := raw.(map[string]any)
		items, _ := section["items"].([]any)
		for _, itemRaw := range items {
			item, _ := itemRaw.(map[string]any)
			if strings.TrimSpace(anyString(item["id"])) == "" {
				t.Fatalf("summary item missing id: %#v", item)
			}
			totalItems++
		}
	}
	if totalItems != 5 {
		t.Fatalf("total items = %d, summary=%#v", totalItems, summary)
	}
	var persisted int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM call_summary_items
WHERE call_session_id = $1::uuid AND active = true`, callID).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if persisted != 5 {
		t.Fatalf("persisted item count = %d", persisted)
	}
}
