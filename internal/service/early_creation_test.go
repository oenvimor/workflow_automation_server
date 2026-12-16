package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

type startupStore struct {
	data.WorkflowStore
	task   domain.Task
	failed chan string
}

func (s *startupStore) CreateTask(_ context.Context, task domain.Task) error {
	s.task = task
	return nil
}
func (s *startupStore) GetTask(context.Context, string) (domain.Task, error)      { return s.task, nil }
func (s *startupStore) AppendEvent(context.Context, string, string, string) error { return nil }
func (s *startupStore) SetStatus(_ context.Context, _, status string) error {
	s.failed <- status
	return nil
}

func TestEarlyTaskHasGitAccessWithoutSession(t *testing.T) {
	t.Setenv("CODEX_BIN", filepath.Join(t.TempDir(), "missing"))
	repo := t.TempDir()
	gitTestInit(t, repo, true)
	store := &startupStore{failed: make(chan string, 1)}
	w := New(store)
	ctx, cancel := context.WithCancel(context.Background())
	task, err := w.CreateWithStartup(ctx, "id", repo, "创建工作台任务", "", "", codex.TurnOptions{}, true, true)
	cancel()
	if err != nil || task.ID != store.task.ID || task.CodexThreadID != "" || taskSplit(task).StartHeads["."] == "" {
		t.Fatalf("unexpected startup: %+v %v", task, err)
	}
	info, err := w.GitInfo(context.Background(), task.ID, ".")
	if err != nil || info.Branch != "main" {
		t.Fatalf("git unavailable: %+v %v", info, err)
	}
	select {
	case status := <-store.failed:
		if status != "codex_error" {
			t.Fatal(status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup failure not recorded")
	}
}
