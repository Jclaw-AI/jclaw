package chat

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func openPushTestSchema(t *testing.T) *sql.DB {
	t.Helper()
	raw := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL for isolated PostgreSQL test")
	}
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := "chat_push_wh_" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "_")
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	u, _ := url.Parse(raw)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	applyChatPushTables(t, db)
	return db
}

func TestChatPushWebhookStorePostgres(t *testing.T) {
	db := openPushTestSchema(t)
	ctx := context.Background()
	store := &sqlChatPushStore{db: db}
	t0 := time.Date(2026, 10, 6, 5, 0, 0, 0, time.UTC)

	if _, err := store.SetEnabled(ctx, "president", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetWebhookSecret(ctx, "president", "ENC", "whsec_…abcd", t0); err != nil {
		t.Fatal(err)
	}
	sub, err := store.SetWebhook(ctx, "president", true, "https://hook.example/x")
	if err != nil || !sub.WebhookEnabled || sub.WebhookURL != "https://hook.example/x" || sub.WebhookSecretEnc != "ENC" ||
		sub.WebhookSecretHint != "whsec_…abcd" || !sub.WebhookSecretIssuedAt.Equal(t0) || !sub.Enabled {
		t.Fatalf("webhook 字段读写 = %+v err=%v", sub, err)
	}
	if users, err := store.WebhookActiveUsernames(ctx); err != nil || len(users) != 1 || users[0] != "president" {
		t.Fatalf("WebhookActiveUsernames = %v %v", users, err)
	}
	store.SetEnabled(ctx, "president", false)
	if users, _ := store.WebhookActiveUsernames(ctx); len(users) != 0 {
		t.Fatalf("推送总开关关了,不该算 webhook 活跃: %v", users)
	}
	store.SetEnabled(ctx, "president", true)

	d := chatPushDelivery{Username: "president", MessageID: "m1", EventID: "chat:m1", Payload: []byte(`{"type":"message","message_id":"m1"}`)}
	if ok, err := store.EnqueueDelivery(ctx, d, t0); err != nil || !ok {
		t.Fatalf("首次入队 ok=%v err=%v", ok, err)
	}
	if ok, err := store.EnqueueDelivery(ctx, d, t0); err != nil || ok {
		t.Fatalf("重复入队应 inserted=false 且不报错: ok=%v err=%v", ok, err)
	}

	tr := t0.Add(-time.Hour)
	for round := 0; round < 5; round++ {
		user := fmt.Sprintf("race-%d", round)
		for i := 0; i < 40; i++ {
			id := fmt.Sprintf("r%d", i)
			if _, err := store.EnqueueDelivery(ctx, chatPushDelivery{Username: user, MessageID: id, EventID: "chat:" + id, Payload: []byte(`{}`)}, tr); err != nil {
				t.Fatal(err)
			}
		}
		var rmu sync.Mutex
		got := map[int64]int{}
		var rwg sync.WaitGroup
		for r := 0; r < 8; r++ {
			rwg.Add(1)
			go func() {
				defer rwg.Done()
				rows, err := store.ClaimDueDeliveries(ctx, tr, tr.Add(chatPushWebhookLease), 10)
				if err != nil {
					t.Error(err)
					return
				}
				rmu.Lock()
				for _, row := range rows {
					if row.Username == user {
						got[row.ID]++
					}
				}
				rmu.Unlock()
			}()
		}
		rwg.Wait()
		if len(got) != 40 {
			t.Fatalf("第 %d 轮:40 行应全部被抢到,实际 %d", round+1, len(got))
		}
		for id, n := range got {
			if n != 1 {
				t.Fatalf("第 %d 轮:行 %d 被抢了 %d 次——SKIP LOCKED / 租期失效,会重复发送", round+1, id, n)
			}
		}
		if _, err := db.Exec(`DELETE FROM chat_push_webhook_deliveries WHERE username = $1`, user); err != nil {
			t.Fatal(err)
		}
	}

	for i := 2; i <= 41; i++ {
		id := fmt.Sprintf("m%d", i)
		if _, err := store.EnqueueDelivery(ctx, chatPushDelivery{Username: "president", MessageID: id, EventID: "chat:" + id, Payload: []byte(`{}`)}, t0); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	claimed := map[int64]int{}
	var wg sync.WaitGroup
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := store.ClaimDueDeliveries(ctx, t0, t0.Add(chatPushWebhookLease), 10)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			for _, row := range rows {
				claimed[row.ID]++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(claimed) != 41 {
		t.Fatalf("41 行到期,应全部被抢到,实际 %d", len(claimed))
	}
	for id, n := range claimed {
		if n != 1 {
			t.Fatalf("行 %d 被抢了 %d 次——SKIP LOCKED / 租期失效,会重复发送", id, n)
		}
	}

	if rows, _ := store.ClaimDueDeliveries(ctx, t0.Add(time.Second), t0.Add(time.Minute), 100); len(rows) != 0 {
		t.Fatalf("租期内不该再被抢到,实际 %d", len(rows))
	}

	rows, _ := store.ClaimDueDeliveries(ctx, t0.Add(chatPushWebhookLease), t0.Add(2*chatPushWebhookLease), 100)
	if len(rows) != 41 {
		t.Fatalf("租期过后应能重新抢到全部 41 行,实际 %d", len(rows))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	ok, failed := rows[0], rows[1]
	ok.Status, ok.Attempts, ok.DeliveredAt, ok.LastStatusCode = "delivered", 1, t0.Add(time.Minute), 200
	failed.Status, failed.Attempts, failed.LastStatusCode, failed.LastError = "failed", 4, 500, "HTTP 500"
	for _, row := range []chatPushDelivery{ok, failed} {
		if err := store.FinishDelivery(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := store.ListDeliveries(ctx, "president", "failed", 50); err != nil || len(list) != 1 || list[0].LastError != "HTTP 500" || list[0].Attempts != 4 {
		t.Fatalf("failed 列表 = %+v err=%v", list, err)
	}
	if list, _ := store.ListDeliveries(ctx, "president", "", 5); len(list) != 5 {
		t.Fatalf("limit 未生效: %d", len(list))
	}
	st, err := store.DeliveryStats(ctx, "president", t0.Add(time.Hour))
	if err != nil || st.Pending != 39 || st.Failed24h != 1 || !st.LastDeliveredAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("stats = %+v err=%v", st, err)
	}

	if _, err := db.Exec(`UPDATE chat_push_webhook_deliveries SET status='sending' WHERE id=$1`, ok.ID); err == nil {
		t.Fatal("status 非法值应被 CHECK 拒绝")
	}

	if n, err := store.CleanupDeliveries(ctx, t0.Add(time.Second)); err != nil || n != 41 {
		t.Fatalf("cleanup = %d %v", n, err)
	}
}
