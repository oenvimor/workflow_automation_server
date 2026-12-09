package service

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"workflow-automation/internal/domain"
)

type RequirementValidationError struct{ Message string }

func (e *RequirementValidationError) Error() string { return e.Message }

func validRequirementPriority(value string) bool {
	switch value {
	case "", "high", "normal", "low":
		return true
	default:
		return false
	}
}

func validateRequirement(input domain.RequirementInput) (domain.RequirementInput, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.SourceURL = strings.TrimSpace(input.SourceURL)
	if input.Title == "" || strings.TrimSpace(input.Body) == "" {
		return input, &RequirementValidationError{"标题和需求正文均为必填项"}
	}
	if utf8.RuneCountInString(input.Title) > 200 || utf8.RuneCountInString(input.Body) > 50000 {
		return input, &RequirementValidationError{"标题最多 200 字，正文最多 50000 字"}
	}
	if input.SourceURL != "" {
		link, err := url.Parse(input.SourceURL)
		if err != nil || len(input.SourceURL) > 2048 || (link.Scheme != "http" && link.Scheme != "https") || link.Hostname() == "" || link.User != nil {
			return input, &RequirementValidationError{"请输入有效的 HTTP 或 HTTPS 原始链接"}
		}
	}
	if !validRequirementPriority(input.Priority) {
		return input, &RequirementValidationError{"优先级可选高、普通、低"}
	}
	if input.DueDate != "" {
		date, err := time.Parse(time.DateOnly, input.DueDate)
		if err != nil || date.Year() < 1000 {
			return input, &RequirementValidationError{"请输入有效的截止日期"}
		}
	}
	return input, nil
}

func (w *Workflow) ListRequirements(ctx context.Context, filter domain.RequirementFilter) (domain.RequirementPage, error) {
	filter.Keyword = strings.TrimSpace(filter.Keyword)
	if (filter.Status != "" && filter.Status != "all" && filter.Status != "pending" && filter.Status != "converted") ||
		!validRequirementPriority(filter.Priority) || utf8.RuneCountInString(filter.Keyword) > 200 {
		return domain.RequirementPage{}, &RequirementValidationError{"筛选条件无效"}
	}
	return w.repo.ListRequirements(ctx, filter)
}

func (w *Workflow) GetRequirement(ctx context.Context, id string) (domain.Requirement, error) {
	return w.repo.GetRequirement(ctx, id)
}

func (w *Workflow) CreateRequirement(ctx context.Context, input domain.RequirementInput) (domain.Requirement, error) {
	input, err := validateRequirement(input)
	if err != nil {
		return domain.Requirement{}, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	item := domain.Requirement{RequirementInput: input, ID: uuid.NewString(), CreatedAt: now, UpdatedAt: now}
	return item, w.repo.CreateRequirement(ctx, item)
}

func (w *Workflow) UpdateRequirement(ctx context.Context, id string, input domain.RequirementInput) error {
	input, err := validateRequirement(input)
	if err != nil {
		return err
	}
	return w.repo.UpdateRequirement(ctx, id, input)
}

func (w *Workflow) DeleteRequirement(ctx context.Context, id string) error {
	return w.repo.DeleteRequirement(ctx, id)
}

func isRequirementConflict(err error) bool {
	var converted *domain.RequirementConverted
	return errors.As(err, &converted) || errors.Is(err, domain.ErrRequirementNotFound)
}
