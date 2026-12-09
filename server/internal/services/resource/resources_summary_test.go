package resource

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestResourceListSummaryFieldsOptIn(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Config{
		ResourcesFile:  filepath.Join(dir, "resources.json"),
		SystemDocsFile: filepath.Join(dir, "system-docs.json"),
		AuditFile:      filepath.Join(dir, "events.jsonl"),
		SessionSecret:  "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	bigBase64 := strings.Repeat("QUJD", 4096)
	if _, err := svc.store.Create(contextBackground(), ResourceRecord{
		ID: "res-big", Category: "doc", Type: "file", Title: "合同.pdf", Owner: "alice",
		Summary: "PDF 摘要", Details: "很长的正文第二段",
		ACL:      map[string]any{"public": true},
		Metadata: map[string]any{"_legacy_updates": []any{map[string]any{"at": "2026-01-01"}}, "source": "upload"},
		Payload:  map[string]any{"file_id": "f-1", "filename": "合同.pdf", "mime_type": "application/pdf", "size": 12, "content_base64": bigBase64, "content_text": "抽取正文", "content_md": "# md"},
	}); err != nil {
		t.Fatal(err)
	}
	list := func(target string) map[string]any {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		addResourceWebSession(t, req, "bob", "")
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", target, res.Code, res.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := func(out map[string]any) map[string]any {
		t.Helper()
		items, _ := out["resources"].([]any)
		if len(items) != 1 {
			t.Fatalf("want 1 resource, got %v", out)
		}
		return items[0].(map[string]any)
	}

	t.Run("legacy", func(t *testing.T) {
		out := list("/api/resources")
		if _, ok := out["fields"]; ok {
			t.Fatalf("legacy response must not echo fields: %v", out["fields"])
		}
		r := first(out)
		p := r["payload"].(map[string]any)
		if p["content_base64"] != bigBase64 || p["content_text"] != "抽取正文" || r["details"] != "很长的正文第二段" {
			t.Fatalf("legacy list must keep full fields: %v", r)
		}
		if _, ok := r["metadata"].(map[string]any)["_legacy_updates"]; !ok {
			t.Fatalf("legacy list must keep metadata._legacy_updates")
		}
	})
	t.Run("summary", func(t *testing.T) {
		out := list("/api/resources?fields=summary")
		if out["fields"] != "summary" {
			t.Fatalf("summary response must echo fields=summary: %v", out["fields"])
		}
		r := first(out)
		p := r["payload"].(map[string]any)
		for _, k := range []string{"content_base64", "content_text"} {
			if _, ok := p[k]; ok {
				t.Fatalf("summary list leaked payload.%s", k)
			}
		}
		if _, ok := r["details"]; ok {
			t.Fatalf("summary list leaked details")
		}
		meta := r["metadata"].(map[string]any)
		if _, ok := meta["_legacy_updates"]; ok {
			t.Fatalf("summary list leaked metadata._legacy_updates")
		}

		if r["summary"] != "PDF 摘要" || r["title"] != "合同.pdf" || p["file_id"] != "f-1" || p["filename"] != "合同.pdf" || p["content_md"] != "# md" || meta["source"] != "upload" {
			t.Fatalf("summary list dropped a field clients use: %v", r)
		}
	})
	t.Run("detail still full", func(t *testing.T) {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/resources/res-big", nil)
		addResourceWebSession(t, req, "bob", "")
		svc.Routes().ServeHTTP(res, req)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), bigBase64) {
			t.Fatalf("detail must stay full: status=%d", res.Code)
		}
	})
}

func TestSummarizeResourceDoesNotMutateInput(t *testing.T) {
	in := ResourceRecord{Details: "d", Payload: map[string]any{"content_text": "x", "a": 1}, Metadata: map[string]any{"_legacy_updates": 1}}
	out := summarizeResource(in)
	if _, ok := in.Payload["content_text"]; !ok {
		t.Fatal("input payload mutated")
	}
	if _, ok := out.Payload["content_text"]; ok || out.Details != "" || out.Payload["a"] != 1 {
		t.Fatalf("bad summary: %+v", out)
	}
}
