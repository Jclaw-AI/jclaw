package worker

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFeedbackLifecyclePostgres(t *testing.T) {
	db, ctx := openWorkerPostgres(t)
	defer db.Close()
	must := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	cleanup := func() {
		must(`DELETE FROM notifications WHERE recipient LIKE 'fbt_%'`)
		must(`DELETE FROM feedback_reports WHERE reporter LIKE 'fbt_%'`)
		must(`DELETE FROM settings WHERE key='feedback.settings'`)
		must(`DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE username LIKE 'fbt_%')`)
		must(`DELETE FROM users WHERE username LIKE 'fbt_%'`)
	}
	cleanup()
	defer cleanup()
	for _, row := range [][2]string{{"fbt_alice", "Alice 山田"}, {"fbt_bob", "Bob"}, {"fbt_owner", "Owner"}, {"fbt_admin", "Admin"}} {
		must(`INSERT INTO users (username, display_name, status) VALUES ($1,$2,'active')`, row[0], row[1])
	}
	must(`INSERT INTO users (username, display_name, status) VALUES ('fbt_gone','Gone','disabled')`)

	must(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username='fbt_admin' AND r.key='super_admin'`)

	svc := &Service{db: db, feed: NewSQLNotificationFeedStore(db)}
	call := func(method, path, user, roles string, body any) (int, map[string]any) {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("X-JClaw-Username", user)
		req.Header.Set("X-JClaw-Roles", roles)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		svc.Routes().ServeHTTP(res, req)
		out := map[string]any{}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return res.Code, out
	}

	if code, _ := call(http.MethodPut, "/api/feedback/settings", "fbt_alice", "member", map[string]any{"owners": []string{"fbt_owner"}}); code != http.StatusForbidden {
		t.Fatalf("member set owners: %d", code)
	}
	if code, body := call(http.MethodPut, "/api/feedback/settings", "fbt_admin", "member", map[string]any{"owners": []string{"fbt_gone"}}); code != http.StatusBadRequest {
		t.Fatalf("inactive owner accepted: %d %v", code, body)
	}
	if code, body := call(http.MethodPut, "/api/feedback/settings", "fbt_admin", "member", map[string]any{"owners": []string{"FBT_Owner", "fbt_owner"}}); code != http.StatusOK {
		t.Fatalf("set owners: %d %v", code, body)
	}
	if code, body := call(http.MethodGet, "/api/feedback/settings", "fbt_admin", "member", nil); code != http.StatusOK || body["can_edit"] != true {
		t.Fatalf("db super_admin cannot edit: %d %v", code, body)
	}
	if code, body := call(http.MethodGet, "/api/feedback/settings", "fbt_owner", "member", nil); code != http.StatusOK || len(body["effective_owners"].([]any)) != 1 || body["can_edit"] != false {
		t.Fatalf("owner read settings: %d %v", code, body)
	}

	if code, _ := call(http.MethodPost, "/api/feedback", "fbt_alice", "member", map[string]any{"description": "  "}); code != http.StatusBadRequest {
		t.Fatalf("empty feedback accepted: %d", code)
	}
	attachments := []map[string]any{}
	for i := 0; i < 8; i++ {
		attachments = append(attachments, map[string]any{"file_id": "fil_" + string(rune('a'+i)), "name": "shot.png", "mime": "image/png"})
	}
	code, created := call(http.MethodPost, "/api/feedback", "fbt_alice", "member", map[string]any{
		"category": "bug", "description": "下载的文件名是乱码", "attachments": attachments,
		"context": map[string]any{"platform": "ios", "app_version": "1.3.76", "evil": "x"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, created)
	}
	item := created["item"].(map[string]any)
	id := item["id"].(string)
	if len(item["attachments"].([]any)) != 6 || item["context"].(map[string]any)["evil"] != nil || item["context"].(map[string]any)["app_version"] != "1.3.76" {
		t.Fatalf("normalized item: %v", item)
	}
	if item["reporter_name"] != "Alice 山田" || item["status"] != "open" || len(item["assignees"].([]any)) != 1 {
		t.Fatalf("item fields: %v", item)
	}
	var ownerNotices int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE recipient='fbt_owner' AND kind='feedback_submitted' AND ref_id=$1`, id).Scan(&ownerNotices); err != nil || ownerNotices != 1 {
		t.Fatalf("owner notification: %d %v", ownerNotices, err)
	}

	if code, _ := call(http.MethodGet, "/api/feedback/"+id, "fbt_bob", "member", nil); code != http.StatusNotFound {
		t.Fatalf("bob sees alice feedback: %d", code)
	}
	if code, _ := call(http.MethodGet, "/api/feedback?scope=all", "fbt_bob", "member", nil); code != http.StatusForbidden {
		t.Fatalf("bob lists all: %d", code)
	}
	if code, _ := call(http.MethodPatch, "/api/feedback/"+id, "fbt_alice", "member", map[string]any{"status": "closed"}); code != http.StatusForbidden {
		t.Fatalf("reporter closes own feedback: %d", code)
	}
	if code, body := call(http.MethodGet, "/api/feedback", "fbt_alice", "member", nil); code != http.StatusOK || len(body["items"].([]any)) != 1 || body["can_handle"] != false {
		t.Fatalf("my list: %d %v", code, body)
	}
	if code, body := call(http.MethodGet, "/api/feedback?scope=all&status=pending", "fbt_owner", "member", nil); code != http.StatusOK || len(body["items"].([]any)) != 1 {
		t.Fatalf("owner list: %d %v", code, body)
	}

	code, updated := call(http.MethodPatch, "/api/feedback/"+id, "fbt_owner", "member", map[string]any{"status": "resolved", "reply": "已修复，更新后再试"})
	if code != http.StatusOK || updated["item"].(map[string]any)["status"] != "resolved" || updated["item"].(map[string]any)["handled_by"] != "fbt_owner" {
		t.Fatalf("update: %d %v", code, updated)
	}
	var reporterNotices int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE recipient='fbt_alice' AND kind='feedback_updated' AND ref_id=$1`, id).Scan(&reporterNotices); err != nil || reporterNotices != 1 {
		t.Fatalf("reporter notification: %d %v", reporterNotices, err)
	}
	if code, body := call(http.MethodPatch, "/api/feedback/"+id, "fbt_owner", "member", map[string]any{"status": "bogus"}); code != http.StatusBadRequest {
		t.Fatalf("bogus status: %d %v", code, body)
	}

	if code, body := call(http.MethodPut, "/api/feedback/settings", "fbt_admin", "member", map[string]any{"owners": []string{}}); code != http.StatusOK || body["source"] != "default_admins" {
		t.Fatalf("clear owners: %d %v", code, body)
	}
	if code, _ := call(http.MethodGet, "/api/feedback?scope=all", "fbt_owner", "member", nil); code != http.StatusForbidden {
		t.Fatalf("former owner still lists all: %d", code)
	}
}
