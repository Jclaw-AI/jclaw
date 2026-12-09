package worker

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSQLTaskStatsFieldsPostgres(t *testing.T) {
	databaseURL := os.Getenv("JCLAW_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set JCLAW_TEST_DATABASE_URL to run the PostgreSQL task stats fields test")
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TEMP TABLE users (id uuid PRIMARY KEY, username text NOT NULL)`,
		`CREATE TEMP TABLE tasks (
			id uuid PRIMARY KEY,
			legacy_id text UNIQUE,
			title text NOT NULL,
			description text NOT NULL DEFAULT '',
			status text NOT NULL,
			priority text NOT NULL DEFAULT 'normal',
			creator_user_id uuid,
			assignee_user_id uuid,
			due_at timestamptz,
			completed_at timestamptz,
			metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
			created_at timestamptz NOT NULL,
			updated_at timestamptz NOT NULL
		)`,
		`INSERT INTO users (id, username) VALUES
			('00000000-0000-0000-0000-000000000001', 'boss'),
			('00000000-0000-0000-0000-000000000002', 'alice'),
			('00000000-0000-0000-0000-000000000003', 'bob')`,

		`INSERT INTO tasks (id, legacy_id, title, status, creator_user_id, assignee_user_id, due_at, completed_at, metadata, created_at, updated_at) VALUES
			('20000000-0000-0000-0000-000000000001', 'proj-a', 'Project A', 'open',
				'00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', NULL, NULL,
				'{"assignees":["alice"],"is_project":true}', '2026-09-03T01:00:00Z', '2026-09-03T09:00:00Z'),
			('20000000-0000-0000-0000-000000000002', 'child-a1', 'Child A1', 'done',
				'00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', NULL, '2026-09-03T05:00:00Z',
				'{"assignees":["alice"],"parent_id":"proj-a","postpone_count":2}', '2026-09-03T02:00:00Z', '2026-09-03T08:00:00Z'),
			('20000000-0000-0000-0000-000000000003', 'child-a2', 'Child A2', 'open',
				'00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000002', NULL, NULL,
				'{"assignees":["alice"],"root_id":"proj-a","postpone_count":"3"}', '2026-09-03T03:00:00Z', '2026-09-03T07:00:00Z'),
			('20000000-0000-0000-0000-000000000004', 'child-bad', 'Bad postpone', 'open',
				'00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000003', NULL, NULL,
				'{"assignees":["bob"],"postpone_count":"n/a"}', '2026-09-03T04:00:00Z', '2026-09-03T06:00:00Z'),
			('20000000-0000-0000-0000-000000000005', 'stuck', 'Stuck', 'open',
				'00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000003', NULL, NULL,
				'{"assignees":["bob"],"progress_state":"blocked"}', '2026-09-03T04:10:00Z', '2026-09-03T06:10:00Z'),
			('20000000-0000-0000-0000-000000000006', 'stuck-but-done', 'Stuck but done', 'done',
				'00000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000003', NULL, '2026-09-03T06:20:00Z',
				'{"assignees":["bob"],"progress_state":"blocked"}', '2026-09-03T04:20:00Z', '2026-09-03T06:20:00Z')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("postgres setup failed: %v\n%s", err, statement)
		}
	}
	store := NewSQLTaskStore(db)
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)

	page, err := store.ListPage(ctx, taskPageFilter{Limit: 50, IncludeParents: true, OnlyParents: true})
	if err != nil {
		t.Fatalf("ListPage(only_parents): %v", err)
	}
	if len(page.Records) != 1 || page.Records[0].ID != "proj-a" {
		t.Fatalf("only_parents 页 = %#v，want 只有 proj-a", page.Records)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO tasks (id, legacy_id, title, status, creator_user_id, metadata, created_at, updated_at) VALUES
	('20000000-0000-0000-0000-000000000010', 'bare-parent', 'Bare parent', 'open',
		'00000000-0000-0000-0000-000000000001', '{}'::jsonb, '2026-09-03T01:10:00Z', '2026-09-03T09:10:00Z'),
	('20000000-0000-0000-0000-000000000011', 'child-of-bare', 'Child of bare', 'open',
		'00000000-0000-0000-0000-000000000001', '{"parent_id":"bare-parent"}'::jsonb, '2026-09-03T01:20:00Z', '2026-09-03T09:20:00Z'),
	('20000000-0000-0000-0000-000000000012', 'ghost-parent', 'Ghost parent', 'open',
		'00000000-0000-0000-0000-000000000001', '{}'::jsonb, '2026-09-03T01:30:00Z', '2026-09-03T09:30:00Z'),
	('20000000-0000-0000-0000-000000000013', 'deleted-child', 'Deleted child', 'open',
		'00000000-0000-0000-0000-000000000001', '{"parent_id":"ghost-parent","deleted_at":"2026-09-03T02:00:00Z"}'::jsonb,
		'2026-09-03T01:40:00Z', '2026-09-03T09:40:00Z')`); err != nil {
		t.Fatalf("insert bare parent fixtures: %v", err)
	}
	page, err = store.ListPage(ctx, taskPageFilter{Limit: 50, IncludeParents: true, OnlyParents: true})
	if err != nil {
		t.Fatalf("ListPage(only_parents, bare): %v", err)
	}
	parents := map[string]bool{}
	for _, record := range page.Records {
		parents[record.ID] = true
	}
	if !parents["proj-a"] || !parents["bare-parent"] {
		t.Fatalf("only_parents 漏掉父任务：%v", parents)
	}
	if parents["child-of-bare"] || parents["ghost-parent"] || parents["deleted-child"] {
		t.Fatalf("only_parents 放行了子任务，或把「只有已删子任务」的 ghost-parent 当成了父任务：%v", parents)
	}

	byParents, err := store.ListPage(ctx, taskPageFilter{Limit: 50, ParentIDs: []string{"proj-a", "bare-parent"}})
	if err != nil {
		t.Fatalf("ListPage(parent_ids): %v", err)
	}
	children := map[string]bool{}
	for _, record := range byParents.Records {
		children[record.ID] = true
	}
	if !children["child-a1"] || !children["child-a2"] || !children["child-of-bare"] {
		t.Fatalf("parent_ids 漏掉子任务：%v", children)
	}
	if children["child-bad"] || children["proj-a"] {
		t.Fatalf("parent_ids 放行了无关任务：%v", children)
	}

	plain, err := store.ListPage(ctx, taskPageFilter{Limit: 50})
	if err != nil {
		t.Fatalf("ListPage(default): %v", err)
	}

	if len(plain.Records) != 8 {
		t.Fatalf("默认页 %d 条，want 8：%#v", len(plain.Records), plain.Records)
	}

	stats, err := store.AggregateStats(ctx, taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true}, Username: "alice", Now: now,
	})
	if err != nil {
		t.Fatalf("AggregateStats: %v", err)
	}
	postpone := map[string]int{}
	for _, person := range stats.People {
		postpone[person.Username] = person.Postpone
	}
	if postpone["alice"] != 5 {
		t.Fatalf("alice postpone = %d, want 5（%#v）", postpone["alice"], stats.People)
	}
	if postpone["bob"] != 0 {
		t.Fatalf("bob postpone = %d, want 0（脏数据应记 0）", postpone["bob"])
	}
	if len(stats.Projects) != 0 {
		t.Fatalf("未请求分组却算了 projects：%#v", stats.Projects)
	}

	if stats.Blocked != 1 {
		t.Fatalf("总 blocked = %d, want 1（stuck-but-done 已完成不算）", stats.Blocked)
	}
	blocked := map[string]int{}
	for _, person := range stats.People {
		blocked[person.Username] = person.Blocked
	}
	if blocked["bob"] != 1 || blocked["alice"] != 0 {
		t.Fatalf("逐人 blocked = %v，want bob=1 alice=0", blocked)
	}

	if stats.Unassigned != 3 {
		t.Fatalf("unassigned = %d, want 3（三条无负责人的 fixture）", stats.Unassigned)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO tasks (id, legacy_id, title, status, creator_user_id, assignee_user_id, metadata, created_at, updated_at)
VALUES ('20000000-0000-0000-0000-000000000007', 'orphan', 'Orphan', 'open',
	'00000000-0000-0000-0000-000000000001', NULL, '{}'::jsonb, '2026-09-03T04:30:00Z', '2026-09-03T05:30:00Z')`); err != nil {
		t.Fatalf("insert orphan: %v", err)
	}
	withOrphan, err := store.AggregateStats(ctx, taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true}, Username: "alice", Now: now,
	})
	if err != nil {
		t.Fatalf("AggregateStats(orphan): %v", err)
	}
	if withOrphan.Unassigned != 4 {
		t.Fatalf("unassigned = %d, want 4（原 3 条 + 新插的 orphan）", withOrphan.Unassigned)
	}

	if withOrphan.UnassignedOpen != 4 || withOrphan.UnassignedDone != 0 {
		t.Fatalf("unassigned 拆分 = open %d / done %d，want 4 / 0", withOrphan.UnassignedOpen, withOrphan.UnassignedDone)
	}
	for _, person := range withOrphan.People {
		if strings.TrimSpace(person.Username) == "" {
			t.Fatalf("无主任务在 people[] 里造出了空用户名行：%#v", person)
		}
	}

	grouped, err := store.AggregateStats(ctx, taskStatsFilter{
		Page: taskPageFilter{IncludeParents: true}, Username: "alice", Now: now, GroupByProject: true,
	})
	if err != nil {
		t.Fatalf("AggregateStats(group_by=project): %v", err)
	}

	groupedByID := map[string]taskProjectStats{}
	for _, project := range grouped.Projects {
		groupedByID[project.ProjectID] = project
	}
	if len(groupedByID) != 2 {
		t.Fatalf("projects = %#v，want proj-a 与 bare-parent 两组", grouped.Projects)
	}
	if p := groupedByID["proj-a"]; p.Total != 2 || p.Done != 1 {
		t.Fatalf("proj-a 统计 = %#v，want total=2 done=1", p)
	}
	if p := groupedByID["bare-parent"]; p.Total != 1 || p.Done != 0 {
		t.Fatalf("bare-parent 统计 = %#v，want total=1 done=0", p)
	}

	fileEquivalent := aggregateTaskMaps([]map[string]any{
		{"id": "proj-a", "status": "open", "is_project": true, "created_at": "2026-09-03T01:00:00Z", "assignees": []any{"alice"}},
		{"id": "child-a1", "status": "done", "parent_id": "proj-a", "created_at": "2026-09-03T02:00:00Z", "completed_at": "2026-09-03T05:00:00Z", "assignees": []any{"alice"}, "postpone_count": 2},
		{"id": "child-a2", "status": "open", "root_id": "proj-a", "created_at": "2026-09-03T03:00:00Z", "assignees": []any{"alice"}, "postpone_count": "3"},
		{"id": "child-bad", "status": "open", "created_at": "2026-09-03T04:00:00Z", "assignees": []any{"bob"}, "postpone_count": "n/a"},
		{"id": "stuck", "status": "open", "created_at": "2026-09-03T04:10:00Z", "assignees": []any{"bob"}, "progress_state": "blocked"},
		{"id": "stuck-but-done", "status": "done", "created_at": "2026-09-03T04:20:00Z", "completed_at": "2026-09-03T06:20:00Z", "assignees": []any{"bob"}, "progress_state": "blocked"},
	}, taskStatsFilter{Page: taskPageFilter{IncludeParents: true}, Username: "alice", Now: now, GroupByProject: true})
	if fileEquivalent.Blocked != grouped.Blocked {
		t.Fatalf("两条实现的 blocked 不一致：file=%d sql=%d", fileEquivalent.Blocked, grouped.Blocked)
	}

	if len(fileEquivalent.Projects) != 1 || fileEquivalent.Projects[0] != groupedByID["proj-a"] {
		t.Fatalf("两条实现的 proj-a 分组不一致：file=%#v sql=%#v", fileEquivalent.Projects, groupedByID["proj-a"])
	}
	filePostpone := map[string]int{}
	for _, person := range fileEquivalent.People {
		filePostpone[person.Username] = person.Postpone
	}
	if filePostpone["alice"] != postpone["alice"] || filePostpone["bob"] != postpone["bob"] {
		t.Fatalf("两条实现的 postpone 不一致：file=%v sql=%v", filePostpone, postpone)
	}
}
