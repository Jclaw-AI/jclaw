package worker

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestReminderLifecycleActionsRemainGovernanceReady(t *testing.T) {
	wanted := map[string]bool{
		"create_my_reminder":   false,
		"complete_my_reminder": false,
		"cancel_my_reminder":   false,
	}
	for _, operation := range AgentContractOperations() {
		if _, ok := wanted[operation.ID]; !ok {
			continue
		}
		wanted[operation.ID] = true
		if operation.Action == nil || operation.Action.ConfirmationPolicy != "always" || operation.Action.IdempotencyMode != "required" {
			t.Errorf("%s lost governed action policy: %#v", operation.ID, operation.Action)
		}
		if operation.ReadOnly || !operation.ChatEnabled || !operation.VoiceEnabled {
			t.Errorf("%s exposure changed: read_only=%v chat=%v voice=%v", operation.ID, operation.ReadOnly, operation.ChatEnabled, operation.VoiceEnabled)
		}
		if operation.RequiredPermission != "worker.reminders" {
			t.Errorf("%s permission=%q, want worker.reminders", operation.ID, operation.RequiredPermission)
		}
	}
	for id, found := range wanted {
		if !found {
			t.Errorf("missing Worker App Contract operation %s", id)
		}
	}
}

func TestSQLReminderStoreReportsCrossOwnerDenial(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewSQLReminderStore(db)
	mock.ExpectQuery(`WITH candidate AS`).
		WithArgs("reminder-1", "bob", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"exists", "updated"}).AddRow(true, false))
	changed, err := store.Cancel(context.Background(), "reminder-1", "bob")
	if changed || err != errReminderAccessDenied {
		t.Fatalf("cross-owner SQL cancel changed=%v err=%v", changed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLReminderStoreAllowsOwnerMutation(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewSQLReminderStore(db)
	mock.ExpectQuery(`WITH candidate AS`).
		WithArgs("reminder-1", "alice", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"exists", "updated"}).AddRow(true, true))
	changed, err := store.MarkDone(context.Background(), "reminder-1", "alice")
	if !changed || err != nil {
		t.Fatalf("owner SQL done changed=%v err=%v", changed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestFileReminderStoreRejectsCrossOwnerMutation(t *testing.T) {
	store := NewFileReminderStore(t.TempDir() + "/reminders.json")
	ctx := context.Background()
	created, err := store.Create(ctx, ReminderRecord{
		Creator: "alice", Target: "alice", WhenISO: "2026-08-29T10:00:00Z", Content: "call client",
	})
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := store.MarkDone(ctx, created.ID, "bob"); changed || err != errReminderAccessDenied {
		t.Fatalf("cross-owner done changed=%v err=%v", changed, err)
	}
	if changed, err := store.Cancel(ctx, created.ID, "bob"); changed || err != errReminderAccessDenied {
		t.Fatalf("cross-owner cancel changed=%v err=%v", changed, err)
	}
	if changed, err := store.Cancel(ctx, created.ID, ""); changed || err != errReminderAccessDenied {
		t.Fatalf("empty-actor cancel changed=%v err=%v", changed, err)
	}
	if changed, err := store.MarkDone(ctx, created.ID, "alice"); !changed || err != nil {
		t.Fatalf("owner done changed=%v err=%v", changed, err)
	}
}
