package service

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"workflow-automation/internal/domain"
)

func (w *Workflow) ListIterations(ctx context.Context) ([]domain.Iteration, error) {
	return w.repo.ListIterations(ctx)
}

func validIterationID(id string) bool {
	return len(id) == 36 && uuid.Validate(id) == nil
}

func (w *Workflow) CreateIteration(ctx context.Context, name string) (domain.Iteration, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return domain.Iteration{}, &RequirementValidationError{"迭代名称须为 1 至 80 个字符"}
	}
	item := domain.Iteration{ID: uuid.NewString(), Name: name, CreatedAt: time.Now().UTC().Truncate(time.Millisecond)}
	return item, w.repo.CreateIteration(ctx, item)
}

func (w *Workflow) DeleteIteration(ctx context.Context, id string) error {
	if !validIterationID(id) {
		return &RequirementValidationError{"迭代 ID 无效"}
	}
	return w.repo.DeleteIteration(ctx, id)
}
