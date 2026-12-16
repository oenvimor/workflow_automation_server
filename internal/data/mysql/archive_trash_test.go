package mysql

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"workflow-automation/internal/domain"
)

func TestArchiveTrashRetention(t *testing.T) {
	dsn := os.Getenv("WORKFLOW_REQUIREMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an isolated MySQL test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)
	store := New(db)
	id := uuid.NewString()
	defer db.Where("id = ?", id).Delete(&taskRecord{})

	task := domain.Task{ID: id, Title: "Archive trash test", Phase: "plan", Status: "running", Result: map[string]any{}}
	if err := store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived(ctx, id, true, domain.DefaultArchiveGroupID); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-archiveTrashRetention - time.Hour)
	if err := db.Model(&taskRecord{}).Where("id = ?", id).Update("archived_at", old).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.MoveArchivedTasks(ctx, []string{id}, domain.TrashArchiveGroupID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetArchived(ctx, id, false, ""); err != nil {
		t.Fatalf("restore trash task returned %v", err)
	}
	if err := store.SetArchived(ctx, id, true, domain.TrashArchiveGroupID); err != nil {
		t.Fatal(err)
	}
	if err := store.MoveArchivedTasks(ctx, []string{id}, domain.DefaultArchiveGroupID); !errors.Is(err, domain.ErrArchiveTrashProtected) {
		t.Fatalf("move trash task returned %v", err)
	}
	var record taskRecord
	if err := db.First(&record, "id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	if record.ArchivedAt == nil || !record.ArchivedAt.After(old) {
		t.Fatal("moving to trash did not restart retention")
	}
	if err := store.purgeArchiveTrash(ctx, record.ArchivedAt.Add(-time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetTask(ctx, id); err != nil {
		t.Fatalf("task was removed before the retention deadline: %v", err)
	}
	if err := store.purgeArchiveTrash(ctx, *record.ArchivedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetTask(ctx, id); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expired task lookup returned %v", err)
	}
}
