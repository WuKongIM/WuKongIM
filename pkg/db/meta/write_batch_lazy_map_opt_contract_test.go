package meta

import (
	"context"
	"errors"
	"testing"
)

// TestWriteBatchLazyMigrationCreatesMapOptContract defines the failure modes
// for lazily allocating WriteBatch.migrationCreates before implementation:
//  1. NewWriteBatch() must NOT allocate migrationCreates upfront (stays nil
//     for ordinary Slot FSM writes that do not create channel migration tasks).
//  2. CreateChannelMigrationTask() lazily initializes migrationCreates, accepts
//     an identical duplicate task in the same batch idempotently, rejects a
//     conflicting duplicate task in the same batch with ErrAlreadyExists, and
//     commits cleanly.
func TestWriteBatchLazyMigrationCreatesMapOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	t.Run("ordinary_batch_leaves_migration_creates_nil", func(t *testing.T) {
		wb := db.NewWriteBatch()
		defer wb.Close()

		if wb.migrationCreates != nil {
			t.Fatal("NewWriteBatch() eagerly allocated migrationCreates map; want nil until CreateChannelMigrationTask")
		}
		if err := wb.UpsertChannel(1, Channel{ChannelID: "ch-lazy-1", ChannelType: 2}); err != nil {
			t.Fatalf("UpsertChannel() error = %v", err)
		}
		if wb.migrationCreates != nil {
			t.Fatal("ordinary UpsertChannel unexpectedly allocated migrationCreates map")
		}
		if err := wb.Commit(); err != nil {
			t.Fatalf("Commit() error = %v", err)
		}
	})

	t.Run("create_channel_migration_task_lazy_init_idempotency_and_conflict", func(t *testing.T) {
		wb := db.NewWriteBatch()
		defer wb.Close()

		task := ChannelMigrationTask{
			TaskID:        "mig-task-1",
			Kind:          ChannelMigrationKindLeaderTransfer,
			Status:        ChannelMigrationStatusPending,
			Phase:         ChannelMigrationPhaseValidate,
			ChannelID:     "ch-mig-1",
			ChannelType:   2,
			SourceNode:    1,
			TargetNode:    2,
			DesiredLeader: 2,
		}
		if err := wb.CreateChannelMigrationTask(1, task); err != nil {
			t.Fatalf("first CreateChannelMigrationTask() error = %v", err)
		}
		if wb.migrationCreates == nil {
			t.Fatal("CreateChannelMigrationTask() did not initialize migrationCreates")
		}
		// Identical duplicate in same batch is idempotent.
		if err := wb.CreateChannelMigrationTask(1, task); err != nil {
			t.Fatalf("idempotent duplicate CreateChannelMigrationTask() error = %v", err)
		}
		// Conflicting duplicate with same primary key must fail with ErrAlreadyExists.
		conflict := task
		conflict.TargetNode = 3
		conflict.DesiredLeader = 3
		if err := wb.CreateChannelMigrationTask(1, conflict); !errors.Is(err, ErrAlreadyExists) {
			t.Fatalf("conflicting duplicate error = %v, want ErrAlreadyExists", err)
		}
		if err := wb.Commit(); err != nil {
			t.Fatalf("Commit() error = %v", err)
		}

		got, err := db.ForHashSlot(1).GetChannelMigrationTask(context.Background(), task.ChannelID, task.ChannelType, task.TaskID)
		if err != nil {
			t.Fatalf("GetChannelMigrationTask() error = %v", err)
		}
		if got.TaskID != task.TaskID || got.DesiredLeader != task.DesiredLeader {
			t.Fatalf("persisted task = %#v, want %#v", got, task)
		}
	})
}
