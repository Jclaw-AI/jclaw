package worker

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestListPlanSeriesForUpdateJoinsCreator(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()

	query := regexp.QuoteMeta(`
SELECT t.legacy_id,t.title,t.description,t.status,t.priority,COALESCE(assignee.username,''),COALESCE(creator.username,''),COALESCE(t.due_at::text,''),COALESCE(t.metadata,'{}'::jsonb)::text,t.created_at,t.updated_at,COALESCE(t.completed_at::text,'')
FROM tasks t
JOIN users assignee ON assignee.id=t.assignee_user_id
LEFT JOIN users creator ON creator.id=t.creator_user_id
WHERE assignee.username=$1 AND COALESCE(NULLIF(t.metadata->>'series_id',''),t.legacy_id)=$2 AND COALESCE(t.metadata->>'plan_kind','')<>'' AND t.status<>'cancelled'
ORDER BY t.legacy_id
FOR UPDATE OF t`)
	mock.ExpectQuery(query).
		WithArgs("alice", "task-1").
		WillReturnRows(sqlmock.NewRows([]string{
			"legacy_id", "title", "description", "status", "priority", "assignee", "creator",
			"due_at", "metadata", "created_at", "updated_at", "completed_at",
		}))

	store := NewSQLTaskStore(db)
	rows, err := store.listPlanSeriesForUpdate(context.Background(), tx, "alice", "task-1")
	if err != nil {
		t.Fatalf("listPlanSeriesForUpdate: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(rows))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL expectations: %v", err)
	}
}
