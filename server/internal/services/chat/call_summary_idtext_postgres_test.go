package chat

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestChatCallSummaryLookupByUUIDMatchesLegacyPostgres(t *testing.T) {
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the PostgreSQL call summary lookup test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TEMP TABLE call_sessions (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), channel_id text NOT NULL DEFAULT '', metadata jsonb NOT NULL DEFAULT '{}'::jsonb)`,
		`CREATE TEMP TABLE call_summary_items (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), call_session_id uuid NOT NULL, active boolean NOT NULL DEFAULT true,
			summary_version int NOT NULL DEFAULT 0, section text NOT NULL, ordinal int NOT NULL DEFAULT 0, content text NOT NULL DEFAULT '',
			evidence_text text, mentioned_owner text, mentioned_date date)`,
		`CREATE TEMP TABLE call_summary_task_links (summary_item_id uuid NOT NULL, task_legacy_id text, destination text)`,
		`CREATE TEMP TABLE tasks (legacy_id text, status text, assignee_user_id uuid, metadata jsonb NOT NULL DEFAULT '{}'::jsonb)`,
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY, username text)`,
		`INSERT INTO call_sessions (channel_id, metadata)
		 SELECT 'ch-' || g, jsonb_build_object('summary_version', '1', 'summary_structured', jsonb_build_object('overview', 'ov ' || g))
		 FROM generate_series(1, 1500) g`,
		`INSERT INTO call_summary_items (call_session_id, summary_version, section, ordinal, content)
		 SELECT id, 1, s, 0, 'item ' || channel_id FROM call_sessions CROSS JOIN (VALUES ('topic'), ('todo')) AS v(s)`,
		`ANALYZE call_sessions`,
		`ANALYZE call_summary_items`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("setup %q: %v", statement, err)
		}
	}
	var ids []string
	rows, err := db.QueryContext(ctx, `SELECT id::text FROM call_sessions ORDER BY channel_id LIMIT 6`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()

	legacyIDs := func(refs []string) []string {
		placeholders := make([]string, len(refs))
		args := make([]any, len(refs))
		for i, ref := range refs {
			placeholders[i] = fmt.Sprintf("$%d", i+1)
			args[i] = ref
		}
		rows, err := db.QueryContext(ctx, `SELECT cs.id::text FROM call_sessions cs WHERE cs.id::text IN (`+strings.Join(placeholders, ",")+`) ORDER BY 1`, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		return out
	}
	inputs := [][]string{
		ids,
		ids[:1],
		{strings.ToUpper(ids[0]), ids[1], "legacy-call-123", "", "00000000-0000-0000-0000-000000000000"},
		{"not-a-uuid"},
	}
	for i, in := range inputs {
		refs := make([]callSummaryRef, len(in))
		for j, id := range in {
			refs[j] = callSummaryRef{CallSessionID: id}
		}
		got, err := loadChatCallSummaries(ctx, db, refs)
		if err != nil {
			t.Fatalf("input #%d: %v", i, err)
		}
		var gotIDs []string
		for ref, summary := range got {
			gotIDs = append(gotIDs, ref.CallSessionID)
			if summary.Overview == "" || len(summary.Sections) == 0 {
				t.Fatalf("input #%d: summary for %s not assembled: %+v", i, ref.CallSessionID, summary)
			}
		}
		sort.Strings(gotIDs)
		if want := legacyIDs(in); !reflect.DeepEqual(gotIDs, want) && !(len(gotIDs) == 0 && len(want) == 0) {
			t.Fatalf("input #%d: new lookup %v, legacy %v", i, gotIDs, want)
		}
	}
	if len(legacyIDs(ids)) != len(ids) {
		t.Fatal("corpus sanity: legacy lookup must find every seeded id")
	}

	for _, s := range []string{`SET enable_seqscan = off`, `SET plan_cache_mode = force_generic_plan`} {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	defer db.ExecContext(ctx, `RESET ALL`)
	explain := func(query string, args ...any) string {
		rows, err := db.QueryContext(ctx, "EXPLAIN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			b.WriteString(line + "\n")
		}
		return b.String()
	}
	newPlan := explain(`SELECT cs.channel_id FROM call_sessions cs WHERE `+sqlref.UUIDInList("cs.id", []string{"$1", "$2"}), ids[0], ids[1])
	if strings.Contains(newPlan, "Seq Scan on call_sessions") || !strings.Contains(newPlan, "Index Cond: (id = ANY") {
		t.Fatalf("new lookup must probe call_sessions_pkey:\n%s", newPlan)
	}
	oldPlan := explain(`SELECT cs.channel_id FROM call_sessions cs WHERE cs.id::text IN ($1, $2)`, ids[0], ids[1])
	if strings.Contains(oldPlan, "Index Cond: (id") {
		t.Fatalf("反证失效:旧写法不应能按主键探索引:\n%s", oldPlan)
	}
}
