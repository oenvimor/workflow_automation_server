package service

import (
	"context"
	"errors"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

type requirementTitleStore struct {
	data.WorkflowStore
	task domain.Task
}

var errStopBeforeCodex = errors.New("stop before launching Codex")

func (s *requirementTitleStore) GetRequirement(context.Context, string) (domain.Requirement, error) {
	return domain.Requirement{RequirementInput: domain.RequirementInput{Title: "需求原始标题"}}, nil
}

func (s *requirementTitleStore) CreateTaskForRequirement(_ context.Context, _ string, task domain.Task) error {
	s.task = task
	return errStopBeforeCodex
}

func TestCreateTaskForRequirementUsesRequirementTitle(t *testing.T) {
	store := &requirementTitleStore{}
	_, err := New(store).Create(context.Background(), "task", t.TempDir(), "正文首行不能替代需求标题", "", "requirement", codex.TurnOptions{}, false)
	if !errors.Is(err, errStopBeforeCodex) || store.task.Title != "需求原始标题" {
		t.Fatalf("unexpected task title %q or persistence error %v", store.task.Title, err)
	}
}
