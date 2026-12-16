package mysql

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	driver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"workflow-automation/internal/domain"
)

const requirementTable = "workflow_requirements"

type requirementRow struct {
	BodyHTML                             string
	IterationID, IterationName           string
	ID, Title, Body, SourceURL, Priority string
	DingTalkURL                          string
	DingTalkProjectURL                   string
	ImagesJSON                           string
	DueDate                              *time.Time
	TaskID, TaskPhase, TaskStatus        *string
	TaskArchiveGroupID                   *string
	TaskArchived                         bool
	CreatedAt, UpdatedAt                 time.Time
}

func (row requirementRow) requirement() domain.Requirement {
	item := domain.Requirement{
		ID: row.ID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		TaskArchived: row.TaskArchived, TaskArchiveGroupID: stringValue(row.TaskArchiveGroupID), IterationName: row.IterationName,
		RequirementInput: domain.RequirementInput{
			IterationID: row.IterationID, Title: row.Title, Body: row.Body, BodyHTML: row.BodyHTML, SourceURL: row.SourceURL, DingTalkURL: row.DingTalkURL, DingTalkProjectURL: row.DingTalkProjectURL, Priority: row.Priority,
		},
	}
	if row.DueDate != nil {
		item.DueDate = row.DueDate.Format(domain.RequirementDeadlineLayout)
	}
	if row.ImagesJSON != "" {
		_ = json.Unmarshal([]byte(row.ImagesJSON), &item.Images)
	}
	if row.TaskID != nil {
		item.TaskID = *row.TaskID
	}
	if row.TaskPhase != nil {
		item.TaskPhase = *row.TaskPhase
	}
	if row.TaskStatus != nil {
		item.TaskStatus = *row.TaskStatus
	}
	return item
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func requirementQuery(db *gorm.DB) *gorm.DB {
	return db.Table(requirementTable + " AS r").
		Select("r.*, i.name AS iteration_name, t.phase AS task_phase, t.status AS task_status, t.archived_at IS NOT NULL AS task_archived").
		Joins("LEFT JOIN workflow_tasks AS t ON t.id = CONVERT(r.task_id USING ascii)").
		Joins("LEFT JOIN " + iterationTable + " AS i ON i.id = r.iteration_id")
}

func (s *Store) ListRequirementSummaries(ctx context.Context) ([]domain.Requirement, error) {
	var rows []requirementRow
	if err := s.db.WithContext(ctx).Table(requirementTable).
		Select("id, title, task_id, due_date, created_at, updated_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]domain.Requirement, 0, len(rows))
	for _, row := range rows {
		items = append(items, row.requirement())
	}
	return items, nil
}

func (s *Store) ListRequirements(ctx context.Context, filter domain.RequirementFilter) (domain.RequirementPage, error) {
	query := s.db.WithContext(ctx).Table(requirementTable + " AS r")
	if filter.IterationID != "" {
		query = query.Where("r.iteration_id = ?", filter.IterationID)
	}
	switch filter.Status {
	case "converted":
		query = query.Where("r.task_id IS NOT NULL")
	case "", "pending":
		query = query.Where("r.task_id IS NULL")
	}
	if filter.Priority != "" {
		query = query.Where("r.priority = ?", filter.Priority)
	}
	if filter.Keyword != "" {
		pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(filter.Keyword) + "%"
		query = query.Where("r.title LIKE ? ESCAPE '!'", pattern)
	}
	pageSize := filter.PageSize
	switch pageSize {
	case 10, 20, 50, 100:
	default:
		pageSize = domain.RequirementPageSize
	}
	page := domain.RequirementPage{List: []domain.Requirement{}, PageSize: pageSize}
	if err := query.Count(&page.Total).Error; err != nil {
		return page, err
	}
	lastPage := int((page.Total + int64(page.PageSize) - 1) / int64(page.PageSize))
	page.Page = min(max(filter.Page, 1), max(lastPage, 1))
	// The list displays titles and metadata. Full text is read by the detail endpoint.
	var rows []requirementRow
	err := requirementQuery(query).Select("r.id, r.title, r.iteration_id, i.name AS iteration_name, r.source_url, r.ding_talk_url, r.ding_talk_project_url, r.priority, r.due_date, r.task_id, r.created_at, r.updated_at, t.phase AS task_phase, t.status AS task_status, t.archive_group_id AS task_archive_group_id, t.archived_at IS NOT NULL AS task_archived").
		Order("CASE r.priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 WHEN 'low' THEN 2 ELSE 3 END, CASE WHEN r.task_id IS NULL THEN 1 ELSE 0 END, r.created_at ASC, r.id ASC").Limit(page.PageSize).Offset((page.Page - 1) * page.PageSize).Find(&rows).Error
	for _, row := range rows {
		page.List = append(page.List, row.requirement())
	}
	return page, err
}

func (s *Store) GetRequirement(ctx context.Context, id string) (domain.Requirement, error) {
	var row requirementRow
	err := requirementQuery(s.db.WithContext(ctx).Table(requirementTable+" AS r")).Take(&row, "r.id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = domain.ErrRequirementNotFound
	}
	return row.requirement(), err
}

func requirementFields(input domain.RequirementInput) map[string]any {
	var dueDate any
	if input.DueDate != "" {
		value := input.DueDate
		if len(value) == len(time.DateOnly) {
			value += "T00:00"
		}
		dueDate = strings.Replace(value, "T", " ", 1) + ":00"
	}
	var imagesJSON any
	if len(input.Images) > 0 {
		encoded, _ := json.Marshal(input.Images)
		imagesJSON = string(encoded)
	}
	return map[string]any{
		"title": input.Title, "body": input.Body, "body_html": input.BodyHTML, "source_url": input.SourceURL,
		"ding_talk_url": input.DingTalkURL, "ding_talk_project_url": input.DingTalkProjectURL, "images_json": imagesJSON,
		"priority": input.Priority, "due_date": dueDate, "updated_at": time.Now().UTC(),
	}
}

func (s *Store) CreateRequirement(ctx context.Context, item domain.Requirement) error {
	fields := requirementFields(item.RequirementInput)
	fields["id"], fields["created_at"], fields["updated_at"] = item.ID, item.CreatedAt, item.UpdatedAt
	if item.IterationID != "" {
		fields["iteration_id"] = item.IterationID
	}
	err := s.db.WithContext(ctx).Table(requirementTable).Create(fields).Error
	var mysqlErr *driver.MySQLError
	if item.IterationID != "" && errors.As(err, &mysqlErr) && mysqlErr.Number == 1452 {
		return domain.ErrIterationNotFound
	}
	return err
}

func (s *Store) UpdateRequirement(ctx context.Context, id string, input domain.RequirementInput) error {
	fields := requirementFields(input)
	if input.UpdateIteration {
		fields["iteration_id"] = nil
		if input.IterationID != "" {
			fields["iteration_id"] = input.IterationID
		}
	}
	result := s.db.WithContext(ctx).Table(requirementTable).Where("id = ?", id).Updates(fields)
	var mysqlErr *driver.MySQLError
	if input.UpdateIteration && errors.As(result.Error, &mysqlErr) && mysqlErr.Number == 1452 {
		return domain.ErrIterationNotFound
	}
	if result.Error != nil || result.RowsAffected != 0 {
		return result.Error
	}
	_, err := s.GetRequirement(ctx, id)
	return err
}

// DeleteRequirement removes the requirement and leaves its linked task available.
func (s *Store) DeleteRequirement(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Exec("DELETE FROM "+requirementTable+" WHERE id = ?", id).Error
}

func (s *Store) CreateTaskForRequirement(ctx context.Context, id string, task domain.Task) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row requirementRow
		err := tx.Table(requirementTable).Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id, task_id").Take(&row, "id = ?", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrRequirementNotFound
		}
		if err != nil {
			return err
		}
		if row.TaskID != nil {
			var linked taskRecord
			loadErr := tx.Select("archived_at").First(&linked, "id = ?", *row.TaskID).Error
			if errors.Is(loadErr, gorm.ErrRecordNotFound) {
				return &domain.RequirementConverted{TaskID: *row.TaskID}
			}
			if loadErr != nil {
				return loadErr
			}
			if linked.ArchivedAt == nil {
				return &domain.RequirementConverted{TaskID: *row.TaskID}
			}
		}
		if err := insertTask(tx, task); err != nil {
			return err
		}
		return tx.Table(requirementTable).Where("id = ?", id).
			Updates(map[string]any{"task_id": task.ID, "updated_at": time.Now().UTC()}).Error
	})
}
