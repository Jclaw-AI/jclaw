package authz

import (
	"context"
	"testing"
	"time"
)

func enableSummaryCache(t *testing.T) {
	t.Helper()
	summaryCache.SetTTL(defaultSummaryCacheTTL)
	InvalidateSummaryCache()
	t.Cleanup(func() { summaryCache.SetTTL(0); InvalidateSummaryCache() })
}

func TestSummaryCacheOffByDefaultInTests(t *testing.T) {
	if summaryCache.TTL() != 0 {
		t.Fatalf("summary cache ttl in tests = %v, want 0 unless explicitly enabled", summaryCache.TTL())
	}
}

func TestSummaryCacheServesRepeatReadsWithoutDB(t *testing.T) {
	enableSummaryCache(t)
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'cache-user', 'active')`)
	mustExecAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r1', 'member')`)
	mustExecAuthzTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p1', 'chat.use')`)
	mustExecAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u1', 'r1')`)
	mustExecAuthzTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES ('r1', 'p1')`)

	ok, _, err := HasPermission(context.Background(), db, "cache-user", "", "", "chat.use")
	if err != nil || !ok {
		t.Fatalf("first HasPermission = %v, %v; want true", ok, err)
	}

	mustExecAuthzTest(t, db, `DELETE FROM user_roles`)
	ok, _, err = HasPermission(context.Background(), db, "cache-user", "", "", "chat.use")
	if err != nil || !ok {
		t.Fatalf("cached HasPermission = %v, %v; want cached true", ok, err)
	}

	InvalidateSummaryCache()
	ok, _, err = HasPermission(context.Background(), db, "cache-user", "", "", "chat.use")
	if err != nil || ok {
		t.Fatalf("after invalidate HasPermission = %v, %v; want false", ok, err)
	}
}

func TestSummaryCacheExpiresAfterTTL(t *testing.T) {
	enableSummaryCache(t)
	now := time.Unix(10_000, 0)
	summaryCache.SetClock(func() time.Time { return now })
	t.Cleanup(func() { summaryCache.SetClock(time.Now); InvalidateSummaryCache() })

	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'ttl-user', 'active')`)
	if _, found, _ := SummaryForPrincipal(context.Background(), db, "ttl-user", ""); !found {
		t.Fatal("want found")
	}
	mustExecAuthzTest(t, db, `UPDATE users SET status = 'disabled'`)
	s, _, _ := SummaryForPrincipal(context.Background(), db, "ttl-user", "")
	if s.Source != "db-rbac-unassigned" {
		t.Fatalf("within ttl source = %q, want cached db-rbac-unassigned", s.Source)
	}
	now = now.Add(defaultSummaryCacheTTL + time.Second)
	s, _, _ = SummaryForPrincipal(context.Background(), db, "ttl-user", "")
	if s.Source != "db-rbac-disabled-user" {
		t.Fatalf("after ttl source = %q, want db-rbac-disabled-user", s.Source)
	}
}

func TestSummaryCacheReturnsIndependentCopies(t *testing.T) {
	enableSummaryCache(t)
	db := newAuthzTestDB(t)
	mustExecAuthzTest(t, db, `INSERT INTO users (id, username, status) VALUES ('u1', 'copy-user', 'active')`)
	mustExecAuthzTest(t, db, `INSERT INTO roles (id, key) VALUES ('r1', 'member')`)
	mustExecAuthzTest(t, db, `INSERT INTO permissions (id, key) VALUES ('p1', 'chat.use')`)
	mustExecAuthzTest(t, db, `INSERT INTO user_roles (user_id, role_id) VALUES ('u1', 'r1')`)
	mustExecAuthzTest(t, db, `INSERT INTO role_permissions (role_id, permission_id) VALUES ('r1', 'p1')`)
	first, _, _ := SummaryForPrincipal(context.Background(), db, "copy-user", "")
	first.Permissions[0] = "mutated"
	second, _, _ := SummaryForPrincipal(context.Background(), db, "copy-user", "")
	if second.Permissions[0] != "chat.use" {
		t.Fatalf("cache leaked caller mutation: %#v", second.Permissions)
	}
}
