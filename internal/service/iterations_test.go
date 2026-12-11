package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

type iterationTestStore struct {
	data.WorkflowStore
	created     domain.Iteration
	requirement domain.Requirement
	filter      domain.RequirementFilter
	deleted     string
}

func (s *iterationTestStore) CreateIteration(_ context.Context, item domain.Iteration) error {
	s.created = item
	return nil
}

func (s *iterationTestStore) CreateRequirement(_ context.Context, item domain.Requirement) error {
	s.requirement = item
	return nil
}

func (s *iterationTestStore) ListRequirements(_ context.Context, filter domain.RequirementFilter) (domain.RequirementPage, error) {
	s.filter = filter
	return domain.RequirementPage{}, nil
}

func (s *iterationTestStore) DeleteIteration(_ context.Context, id string) error {
	s.deleted = id
	return nil
}

func TestIterationRequirementAssociation(t *testing.T) {
	ctx := context.Background()
	store := &iterationTestStore{}
	workflow := New(store)
	if _, err := workflow.CreateIteration(ctx, "  "); err == nil {
		t.Fatal("blank iteration name accepted")
	}
	item, err := workflow.CreateIteration(ctx, " 5.12.0 ")
	if err != nil || item.Name != "5.12.0" || uuid.Validate(item.ID) != nil || item != store.created {
		t.Fatalf("invalid iteration: %+v, %v", item, err)
	}
	input := domain.RequirementInput{Title: "需求", Body: "正文", IterationID: "invalid"}
	if _, err := workflow.CreateRequirement(ctx, input); err == nil {
		t.Fatal("invalid iteration ID accepted on create")
	}
	input.IterationID = item.ID
	if _, err := workflow.CreateRequirement(ctx, input); err != nil || store.requirement.IterationID != item.ID {
		t.Fatalf("creation did not preserve iteration: %v", err)
	}
	if _, err := workflow.ListRequirements(ctx, domain.RequirementFilter{Status: "all", IterationID: item.ID}); err != nil || store.filter.IterationID != item.ID {
		t.Fatalf("list did not preserve iteration filter: %v", err)
	}
	var invalid *RequirementValidationError
	if err := workflow.DeleteIteration(ctx, "invalid"); !errors.As(err, &invalid) || store.deleted != "" {
		t.Fatalf("invalid deletion was not rejected: %v", err)
	}
	if err := workflow.DeleteIteration(ctx, item.ID); err != nil || store.deleted != item.ID {
		t.Fatalf("deletion did not target requested iteration: %v", err)
	}
}
