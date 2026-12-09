package etagjson

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteConditionalRoundTrip(t *testing.T) {
	payload := map[string]any{"ok": true, "items": []string{"a", "b"}}

	first := httptest.NewRecorder()
	Write(first, httptest.NewRequest(http.MethodGet, "/api/plan/week", nil), http.StatusOK, payload)
	if first.Code != http.StatusOK {
		t.Fatalf("first code=%d", first.Code)
	}
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	if cc := first.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("cache-control=%q", cc)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/plan/week", nil)
	req.Header.Set("If-None-Match", etag)
	second := httptest.NewRecorder()
	Write(second, req, http.StatusOK, payload)
	if second.Code != http.StatusNotModified {
		t.Fatalf("second code=%d want 304", second.Code)
	}
	if second.Body.Len() != 0 {
		t.Fatalf("304 body should be empty, got %q", second.Body.String())
	}
	if second.Header().Get("ETag") != etag {
		t.Fatal("304 must echo ETag (RFC 9110 15.4.5)")
	}
}

func TestWriteDifferentBodiesDifferentETags(t *testing.T) {
	a := httptest.NewRecorder()
	Write(a, httptest.NewRequest(http.MethodGet, "/x", nil), http.StatusOK, map[string]any{"user": "alice"})
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("If-None-Match", a.Header().Get("ETag"))
	b := httptest.NewRecorder()
	Write(b, req, http.StatusOK, map[string]any{"user": "bob"})
	if b.Code != http.StatusOK {
		t.Fatalf("changed body must 200, got %d", b.Code)
	}
	if a.Header().Get("ETag") == b.Header().Get("ETag") {
		t.Fatal("different bodies must yield different ETags")
	}
}

func TestMatches(t *testing.T) {
	etag := `"abc"`
	cases := []struct {
		header string
		want   bool
	}{
		{`"abc"`, true},
		{`*`, true},
		{`W/"abc"`, true},
		{`"x", "abc"`, true},
		{`"x"`, false},
		{``, false},
	}
	for _, tc := range cases {
		if got := Matches(tc.header, etag); got != tc.want {
			t.Fatalf("Matches(%q)=%v want %v", tc.header, got, tc.want)
		}
	}
}
