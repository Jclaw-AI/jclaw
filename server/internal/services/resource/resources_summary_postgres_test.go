package resource

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func TestResourceSummaryPostgres(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("JCLAW_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the Postgres-backed resource summary test")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.Config{Driver: "pgx", URL: url, MaxOpenConns: 4, MaxIdleConns: 2, PingTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Apply(ctx, db, items); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	cleanup := func() {
		for _, stmt := range []string{
			`DELETE FROM resources WHERE legacy_id LIKE 'rsum_%'`,
		} {
			_, _ = db.ExecContext(ctx, stmt)
		}
	}
	cleanup()
	defer cleanup()

	store := NewSQLResourceStore(db)
	if _, err := store.Create(ctx, ResourceRecord{
		ID: "rsum_a", Category: "doc", Type: "file", Title: "rsum 合同", Summary: "首段摘要", Details: "第二段\n\n第三段",
		Metadata: map[string]any{"_legacy_updates": []any{"x"}, "source": "upload"},
		Payload:  map[string]any{"file_id": "f1", "content_base64": strings.Repeat("Q", 2048), "content_text": "抽取正文", "content_md": "# md"},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Create(ctx, ResourceRecord{
		ID: "rsum_shared", Category: "doc", Type: "file", Title: "考勤.xlsx", Visibility: "company",
		Payload: map[string]any{"file_id": "fil_0123456789abcdef0123456789abcdef", "filename": "考勤.xlsx"},
	}); err != nil {
		t.Fatal(err)
	}
	byFile, err := store.List(ctx, ResourceFilter{Type: "file", Query: "fil_0123456789abcdef0123456789abcdef", Summary: true})
	if err != nil || len(byFile) != 1 || byFile[0].ID != "rsum_shared" || byFile[0].Payload["file_id"] != "fil_0123456789abcdef0123456789abcdef" || byFile[0].Visibility != "company" {
		t.Fatalf("lookup by file_id: %+v %v", byFile, err)
	}
	if none, err := store.List(ctx, ResourceFilter{Type: "article", Query: "fil_0123456789abcdef0123456789abcdef", Summary: true}); err != nil || len(none) != 0 {
		t.Fatalf("lookup by file_id is narrowed by type: %+v %v", none, err)
	}
	full, err := store.List(ctx, ResourceFilter{Query: "rsum 合同"})
	if err != nil || len(full) != 1 {
		t.Fatalf("full list: %v %v", full, err)
	}
	slim, err := store.List(ctx, ResourceFilter{Query: "第三段", Summary: true})
	if err != nil || len(slim) != 1 {
		t.Fatalf("summary list must still match q against full body: %v %v", slim, err)
	}
	f, s := full[0], slim[0]
	if f.Details != "第二段\n\n第三段" || f.Payload["content_base64"] == nil || f.Metadata["_legacy_updates"] == nil {
		t.Fatalf("full list must keep big fields: %+v", f)
	}
	if s.Summary != f.Summary || s.Summary != "首段摘要" || s.Details != "" {
		t.Fatalf("summary body split mismatch: full=%q slim=%q/%q", f.Summary, s.Summary, s.Details)
	}
	if _, ok := s.Payload["content_base64"]; ok {
		t.Fatal("summary leaked content_base64")
	}
	if _, ok := s.Payload["content_text"]; ok {
		t.Fatal("summary leaked content_text")
	}
	if _, ok := s.Metadata["_legacy_updates"]; ok {
		t.Fatal("summary leaked _legacy_updates")
	}
	if s.Payload["file_id"] != "f1" || s.Payload["content_md"] != "# md" || s.Metadata["source"] != "upload" || !s.UpdatedAt.Equal(f.UpdatedAt) {
		t.Fatalf("summary dropped kept fields: %+v", s)
	}

}
