package worker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteJSONWithETagSetsValidatorAndBody(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)

	writeJSONWithETag(rec, req, http.StatusOK, map[string]any{"ok": true, "total": 2})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("ETag header missing")
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("Cache-Control = %q, want %q", got, "private, no-cache")
	}

	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("body is not valid JSON: %v", err)
	}
	if decoded["ok"] != true {
		t.Fatalf("body = %v, want ok=true", decoded)
	}
}

func TestWriteJSONWithETagReturns304OnMatch(t *testing.T) {
	payload := map[string]any{"ok": true, "tasks": []string{"a", "b"}}

	first := httptest.NewRecorder()
	writeJSONWithETag(first, httptest.NewRequest(http.MethodGet, "/api/tasks", nil), http.StatusOK, payload)
	etag := first.Header().Get("ETag")

	second := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("If-None-Match", etag)
	writeJSONWithETag(second, req, http.StatusOK, payload)

	if second.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", second.Code)
	}
	if second.Body.Len() != 0 {
		t.Fatalf("304 must have empty body, got %d bytes", second.Body.Len())
	}

	if second.Header().Get("ETag") != etag {
		t.Fatalf("304 ETag = %q, want %q", second.Header().Get("ETag"), etag)
	}
}

func TestWriteJSONWithETagChangesWhenPayloadChanges(t *testing.T) {
	a := httptest.NewRecorder()
	writeJSONWithETag(a, httptest.NewRequest(http.MethodGet, "/api/tasks", nil), http.StatusOK,
		map[string]any{"total": 1})

	b := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("If-None-Match", a.Header().Get("ETag"))
	writeJSONWithETag(b, req, http.StatusOK, map[string]any{"total": 2})

	if b.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 when payload changed", b.Code)
	}
	if b.Header().Get("ETag") == a.Header().Get("ETag") {
		t.Fatal("ETag must change when payload changes")
	}
}

func TestWriteJSONWithETagDistinguishesPerUserPayloads(t *testing.T) {
	alice := httptest.NewRecorder()
	writeJSONWithETag(alice, httptest.NewRequest(http.MethodGet, "/api/tasks", nil), http.StatusOK,
		map[string]any{"tasks": []string{"alice-task"}})

	bob := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/tasks", nil)
	req.Header.Set("If-None-Match", alice.Header().Get("ETag"))
	writeJSONWithETag(bob, req, http.StatusOK, map[string]any{"tasks": []string{"bob-task"}})

	if bob.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: 另一个用户的 ETag 绝不能命中", bob.Code)
	}
}

func TestETagMatches(t *testing.T) {
	const etag = `"abc123"`
	cases := []struct {
		name   string
		header string
		want   bool
	}{
		{"exact", `"abc123"`, true},
		{"wildcard", "*", true},
		{"weak prefix", `W/"abc123"`, true},
		{"among several", `"other", "abc123"`, true},
		{"padded", `  "abc123"  `, true},
		{"different", `"zzz"`, false},
		{"empty", "", false},
		{"substring must not match", `"abc"`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := etagMatches(tc.header, etag); got != tc.want {
				t.Fatalf("etagMatches(%q) = %v, want %v", tc.header, got, tc.want)
			}
		})
	}
}
