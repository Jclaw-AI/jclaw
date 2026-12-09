package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestLegacyCallHistoryFetchHasStrictTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
			_ = json.NewEncoder(w).Encode(map[string]any{"sessions": []any{}})
		}
	}))
	defer server.Close()

	service := &Service{config: Config{CallURL: server.URL}}
	request := httptest.NewRequest(http.MethodGet, "/api/chat/messages", nil)
	startedAt := time.Now()
	if _, err := service.fetchLegacyCallHistorySessions(context.Background(), request, "channel-1"); err == nil {
		t.Fatal("slow call history request should time out")
	}
	if elapsed := time.Since(startedAt); elapsed > 2*time.Second {
		t.Fatalf("call history timeout took %s", elapsed)
	}
}

func TestFileInfosUsesBoundedConcurrency(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			previous := maximum.Load()
			if current <= previous || maximum.CompareAndSwap(previous, current) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":        r.URL.Path,
			"name":      "attachment.txt",
			"mime_type": "text/plain",
			"size":      12,
		})
	}))
	defer server.Close()

	fileIDs := make([]string, 0, 8)
	for index := 0; index < 8; index++ {
		fileIDs = append(fileIDs, fmt.Sprintf("file-%d", index))
	}
	client := mattermostUserClient{apiBase: server.URL, client: server.Client()}
	infos := client.fileInfos(context.Background(), fileIDs)
	if len(infos) != len(fileIDs) {
		t.Fatalf("file info count = %d", len(infos))
	}
	if got := maximum.Load(); got <= 1 || got > fileInfoConcurrency {
		t.Fatalf("file info concurrency = %d", got)
	}
}
