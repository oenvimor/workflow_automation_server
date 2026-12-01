package service

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"workflow-automation/internal/domain"
)

var ErrInvalidArchiveGroupName = errors.New("分组名称须为 1 至 80 个字符，且不能包含控制字符")

func (w *Workflow) ListArchiveGroups(ctx context.Context) ([]domain.ArchiveGroup, error) {
	return w.repo.ListArchiveGroups(ctx)
}

func (w *Workflow) CreateArchiveGroup(ctx context.Context, name, parentID string) (domain.ArchiveGroup, error) {
	name, err := archiveGroupName(name)
	if err != nil {
		return domain.ArchiveGroup{}, err
	}
	group := domain.ArchiveGroup{ID: uuid.NewString(), Name: name, ParentID: parentID}
	return group, w.repo.CreateArchiveGroup(ctx, group)
}

func (w *Workflow) RenameArchiveGroup(ctx context.Context, id, name string) error {
	name, err := archiveGroupName(name)
	if err != nil {
		return err
	}
	return w.repo.RenameArchiveGroup(ctx, id, name)
}

func archiveGroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInvalidArchiveGroupName
	}
	return name, nil
}

func (w *Workflow) DeleteArchiveGroup(ctx context.Context, id string) error {
	return w.repo.DeleteArchiveGroup(ctx, id)
}

func (w *Workflow) ReorderArchiveGroups(ctx context.Context, parentID string, ids []string) error {
	return w.repo.ReorderArchiveGroups(ctx, parentID, ids)
}
