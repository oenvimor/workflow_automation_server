package mysql

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"workflow-automation/internal/domain"
)

// Run only against an isolated MySQL test database, since Open also runs the startup migrations.
func TestRequirementConversionTransaction(t *testing.T) {
	dsn := os.Getenv("WORKFLOW_REQUIREMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("WORKFLOW_REQUIREMENT_TEST_DSN is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	store := New(db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	item := domain.Requirement{
		ID: uuid.NewString(), CreatedAt: now, UpdatedAt: now,
		RequirementInput: domain.RequirementInput{Title: "事务验收", Body: "第一行\n第二行"},
	}
	first := domain.Task{
		ID: uuid.NewString(), Title: "开发任务", RepositoryPath: "/tmp", Description: item.Body,
		Phase: "plan", Status: "running", Result: map[string]any{}, CreatedAt: now, UpdatedAt: now,
	}
	second := first
	second.ID = uuid.NewString()
	t.Cleanup(func() {
		tasks := []string{first.ID, second.ID}
		for _, err := range []error{
			db.Exec("DELETE FROM "+requirementTable+" WHERE id = ?", item.ID).Error,
			db.Where("task_id IN ?", tasks).Delete(&eventRecord{}).Error,
			db.Where("id IN ?", tasks).Delete(&taskRecord{}).Error,
			Close(db),
		} {
			if err != nil {
				t.Errorf("clean requirement fixture: %v", err)
			}
		}
	})
	if err := store.CreateRequirement(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateTask(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateTaskForRequirement(ctx, item.ID, first); err == nil {
		t.Fatal("expected a duplicate task ID error")
	}
	saved, err := store.GetRequirement(ctx, item.ID)
	if err != nil || saved.TaskID != "" {
		t.Fatalf("failed conversion changed the requirement: %+v, %v", saved, err)
	}
	// Both requests race to create a linked task. Remove the standalone fixture first.
	if err := db.WithContext(ctx).Where("task_id = ?", first.ID).Delete(&eventRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.WithContext(ctx).Where("id = ?", first.ID).Delete(&taskRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	var requests sync.WaitGroup
	for _, task := range []domain.Task{first, second} {
		requests.Add(1)
		go func() {
			defer requests.Done()
			results <- store.CreateTaskForRequirement(ctx, item.ID, task)
		}()
	}
	requests.Wait()
	close(results)
	var converted int
	var existingTask string
	for err := range results {
		var previous *domain.RequirementConverted
		switch {
		case err == nil:
			converted++
		case errors.As(err, &previous):
			existingTask = previous.TaskID
		default:
			t.Fatal(err)
		}
	}
	saved, err = store.GetRequirement(ctx, item.ID)
	if err != nil || converted != 1 || existingTask == "" || saved.TaskID != existingTask || saved.TaskPhase != "plan" {
		t.Fatalf("unexpected linked requirement: %+v, successes %d, %v", saved, converted, err)
	}
	var count int64
	if err := db.Model(&taskRecord{}).Where("id IN ?", []string{first.ID, second.ID}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("expected one persisted task, got %d: %v", count, err)
	}
	if err := store.UpdateRequirement(ctx, item.ID, domain.RequirementInput{Title: "补充已转开发需求", Body: item.Body}); err != nil {
		t.Fatalf("update converted requirement: %v", err)
	}
	saved, err = store.GetRequirement(ctx, item.ID)
	if err != nil || saved.TaskID != existingTask || saved.Title != "补充已转开发需求" {
		t.Fatalf("expected the requirement change to preserve its linked task: %+v, %v", saved, err)
	}
	if err := store.DeleteRequirement(ctx, item.ID); err != nil {
		t.Fatalf("delete converted requirement: %v", err)
	}
	if _, err := store.GetRequirement(ctx, item.ID); !errors.Is(err, domain.ErrRequirementNotFound) {
		t.Fatalf("expected the converted requirement to be gone, got %v", err)
	}
	if task, err := store.GetTask(ctx, existingTask); err != nil || task.ID != existingTask {
		t.Fatalf("expected the linked task to remain, got %s: %v", task.ID, err)
	}

	unlinked := item
	unlinked.ID = uuid.NewString()
	t.Cleanup(func() {
		if err := db.Exec("DELETE FROM "+requirementTable+" WHERE id = ?", unlinked.ID).Error; err != nil {
			t.Errorf("clean unlinked requirement: %v", err)
		}
	})
	if err := store.CreateRequirement(ctx, unlinked); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.DeleteRequirement(ctx, unlinked.ID); err != nil {
			t.Fatalf("delete requirement attempt %d: %v", i+1, err)
		}
	}
	if _, err := store.GetRequirement(ctx, unlinked.ID); !errors.Is(err, domain.ErrRequirementNotFound) {
		t.Fatalf("expected the unlinked requirement to be gone, got %v", err)
	}
}

// TestRequirementReconversionAfterArchive verifies that a requirement whose
// linked development task has been archived can be converted again into a new
// development session, while a still-active task keeps blocking conversion.
func TestRequirementReconversionAfterArchive(t *testing.T) {
	dsn := os.Getenv("WORKFLOW_REQUIREMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("WORKFLOW_REQUIREMENT_TEST_DSN is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	store := New(db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	item := domain.Requirement{
		ID: uuid.NewString(), CreatedAt: now, UpdatedAt: now,
		RequirementInput: domain.RequirementInput{Title: "归档后重新转开发", Body: "第一行\n第二行"},
	}
	newTask := func(id, title string) domain.Task {
		return domain.Task{
			ID: id, Title: title, RepositoryPath: "/tmp", Description: item.Body,
			Phase: "plan", Status: "running", Result: map[string]any{}, CreatedAt: now, UpdatedAt: now,
		}
	}
	first := newTask(uuid.NewString(), "首次开发")
	second := newTask(uuid.NewString(), "再次开发")
	third := newTask(uuid.NewString(), "第三次开发")
	tasks := []string{first.ID, second.ID, third.ID}
	t.Cleanup(func() {
		for _, err := range []error{
			db.Exec("DELETE FROM "+requirementTable+" WHERE id = ?", item.ID).Error,
			db.Where("task_id IN ?", tasks).Delete(&eventRecord{}).Error,
			db.Where("id IN ?", tasks).Delete(&taskRecord{}).Error,
			Close(db),
		} {
			if err != nil {
				t.Errorf("clean requirement fixture: %v", err)
			}
		}
	})
	if err := store.CreateRequirement(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateTaskForRequirement(ctx, item.ID, first); err != nil {
		t.Fatalf("first conversion: %v", err)
	}
	// Archive the linked development task, then convert again into a new session.
	if err := db.Model(&taskRecord{}).Where("id = ?", first.ID).Update("archived_at", now).Error; err != nil {
		t.Fatalf("archive first task: %v", err)
	}
	if err := store.CreateTaskForRequirement(ctx, item.ID, second); err != nil {
		t.Fatalf("second conversion after archive: %v", err)
	}
	saved, err := store.GetRequirement(ctx, item.ID)
	if err != nil || saved.TaskID != second.ID {
		t.Fatalf("expected the requirement to link the new task: %+v, %v", saved, err)
	}
	var firstTask taskRecord
	if err := db.Select("archived_at").First(&firstTask, "id = ?", first.ID).Error; err != nil || firstTask.ArchivedAt == nil {
		t.Fatalf("expected the first task to stay archived: %v", err)
	}
	// A third conversion while the new task is still active must be rejected.
	var converted *domain.RequirementConverted
	err = store.CreateTaskForRequirement(ctx, item.ID, third)
	if !errors.As(err, &converted) || converted.TaskID != second.ID {
		t.Fatalf("expected a duplicate conversion error for the active task, got %v", err)
	}
}
