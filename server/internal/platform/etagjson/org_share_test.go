package etagjson

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func enableSharedVersionCaches(t *testing.T) {
	t.Helper()
	orgDigestCache.SetTTL(10 * time.Second)
	pollVersionShare.SetTTL(3 * time.Second)
	InvalidateSharedVersions()
	t.Cleanup(func() {
		orgDigestCache.SetTTL(0)
		pollVersionShare.SetTTL(0)
		InvalidateSharedVersions()
	})
}

func TestOrgDigestsIsPlaceholderNotInlinedIntoQuery(t *testing.T) {
	q := NewVersionQuery("t", append([]Digest{RawDigest("'x'")}, OrgDigests()...)...)
	if !q.hasOrg() {
		t.Fatal("query with OrgDigests must report hasOrg")
	}
	text, err := q.text(context.Background(), &sql.DB{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "user_roles") || strings.Contains(text, "pg_proc") {
		t.Fatalf("org tables must not be inlined per request anymore: %s", text)
	}

	if got := len(orgDigestParts()); got != 13 {
		t.Fatalf("orgDigestParts = %d, want 13", got)
	}
}

func TestSharedPollVersionSharesWithinTTLPerArgs(t *testing.T) {
	enableSharedVersionCaches(t)
	now := time.Unix(5000, 0)
	pollVersionShare.SetClock(func() time.Time { return now })
	t.Cleanup(func() { pollVersionShare.SetClock(time.Now); InvalidateSharedVersions() })

	q := NewVersionQuery("share-test", RawDigest("'x'"))
	db := &sql.DB{}
	calls := 0
	load := func() (string, error) { calls++; return "v" + string(rune('0'+calls)), nil }

	a1, _ := sharedPollVersion(q, db, []any{"2026-11-27"}, load)
	a2, _ := sharedPollVersion(q, db, []any{"2026-11-27"}, load)
	if a1 != a2 || calls != 1 {
		t.Fatalf("same args within ttl: %q %q calls=%d, want shared", a1, a2, calls)
	}
	b, _ := sharedPollVersion(q, db, []any{"2026-11-28"}, load)
	if b == a1 || calls != 2 {
		t.Fatalf("different args must not share: %q calls=%d", b, calls)
	}
	now = now.Add(3 * time.Second)
	a3, _ := sharedPollVersion(q, db, []any{"2026-11-27"}, load)
	if a3 == a1 || calls != 3 {
		t.Fatalf("after ttl must reload: %q calls=%d", a3, calls)
	}
}

func TestInvalidateSharedOnWriteClearsAfterNonGET(t *testing.T) {
	enableSharedVersionCaches(t)
	t.Cleanup(InvalidateSharedVersions)
	q := NewVersionQuery("write-test", RawDigest("'x'"))
	db := &sql.DB{}
	calls := 0
	load := func() (string, error) { calls++; return "v", nil }
	h := InvalidateSharedOnWrite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	_, _ = sharedPollVersion(q, db, nil, load)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	_, _ = sharedPollVersion(q, db, nil, load)
	if calls != 1 {
		t.Fatalf("GET must not invalidate, calls=%d", calls)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/x", nil))
	_, _ = sharedPollVersion(q, db, nil, load)
	if calls != 2 {
		t.Fatalf("POST must invalidate (read-your-writes), calls=%d", calls)
	}
}

func TestOrgDigestCachedPerDBUntilInvalidated(t *testing.T) {
	enableSharedVersionCaches(t)
	t.Cleanup(InvalidateSharedVersions)
	db := &sql.DB{}
	orgDigestCache.Set(db, "cached-org")
	got, err := orgDigest(context.Background(), db)
	if err != nil || got != "cached-org" {
		t.Fatalf("orgDigest = %q, %v; want cached value without touching DB", got, err)
	}
}

func TestInvalidateSharedOnWriteClearsBeforeHandler(t *testing.T) {
	enableSharedVersionCaches(t)
	t.Cleanup(InvalidateSharedVersions)
	q := NewVersionQuery("before-test", RawDigest("'x'"))
	db := &sql.DB{}
	_, _ = sharedPollVersion(q, db, nil, func() (string, error) { return "v1", nil })
	var inside string
	h := InvalidateSharedOnWrite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inside, _ = sharedPollVersion(q, db, nil, func() (string, error) { return "v2", nil })
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPatch, "/x", nil))
	if inside != "v2" {
		t.Fatalf("inside write handler got %q, want fresh v2", inside)
	}
}
