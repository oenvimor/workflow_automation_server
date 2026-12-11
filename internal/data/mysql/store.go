package mysql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"workflow-automation/internal/domain"
)

// Open creates the GORM connection, applies schema migrations, and configures its connection pool.
func Open(ctx context.Context, dsn string) (*gorm.DB, error) {
	db, err := gorm.Open(gormmysql.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetConnMaxLifetime(3 * time.Minute)
	sqlDB.SetMaxOpenConns(10)
	sqlDB.SetMaxIdleConns(5)

	if err := Migrate(ctx, db); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return db, nil
}

// Close releases the connection pool owned by the GORM handle.
func Close(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

type Store struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Store {
	return &Store{
		db: db,
	}
}

// Ping performs a lightweight GORM query against the task table.
func (s *Store) Ping(ctx context.Context) error {
	var task taskRecord
	err := s.db.WithContext(ctx).Select("id").Take(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	return err
}

func (s *Store) CreateTask(ctx context.Context, task domain.Task) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return insertTask(tx, task) })
}

func insertTask(tx *gorm.DB, task domain.Task) error {
	record := taskRecordFromDomain(task)
	if err := tx.Create(&record).Error; err != nil {
		return err
	}
	return tx.Create(&eventRecord{
		TaskID: task.ID, Kind: "system", Message: "任务已创建，正在启动 Codex 会话", CreatedAt: task.CreatedAt,
	}).Error
}

func (s *Store) SetSession(ctx context.Context, id, thread string) error {
	return s.db.WithContext(ctx).
		Model(&taskRecord{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"codex_thread_id": thread,
			"updated_at":      time.Now().UTC(),
		}).Error
}

func (s *Store) SetStatus(ctx context.Context, id, status string) error {
	return s.updateTaskState(ctx, id, "", status, nil)
}

func (s *Store) SetPhase(ctx context.Context, id, phase, status string) error {
	return s.updateTaskState(ctx, id, phase, status, nil)
}

func (s *Store) SetPhaseAndResult(ctx context.Context, id, phase, status string, result map[string]any) error {
	return s.updateTaskState(ctx, id, phase, status, result)
}

// TransitionSplitTask saves the review and next phase together, rejecting concurrent changes.
func (s *Store) TransitionSplitTask(ctx context.Context, expected domain.Task, phase, status string, result map[string]any) error {
	update := s.db.WithContext(ctx).Model(&taskRecord{}).
		Where("id = ? AND phase = ? AND status = ? AND updated_at = ? AND archived_at IS NULL",
			expected.ID, expected.Phase, expected.Status, expected.UpdatedAt).
		Select("phase", "status", "result_json", "updated_at").
		Updates(taskRecord{Phase: phase, Status: status, Result: result, UpdatedAt: time.Now().UTC()})
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return errors.New("拆分任务已被更新，请刷新后重试")
	}
	return nil
}

// updateTaskState keeps archived tasks visibly archived while tracking their underlying workflow status.
func (s *Store) updateTaskState(ctx context.Context, id, phase, status string, result map[string]any) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task taskRecord
		if err := tx.Clauses(clause.Locking{
			Strength: "UPDATE",
		}).First(&task, "id = ?", id).Error; err != nil {
			return err
		}

		updates := map[string]any{
			"updated_at": time.Now().UTC(),
		}
		if phase != "" {
			updates["phase"] = phase
		}
		if task.ArchivedAt != nil {
			updates["archived_status"] = status
		} else {
			updates["status"] = status
		}
		if result != nil {
			if err := tx.Model(&taskRecord{}).Where("id = ?", id).
				Select("result_json").Updates(taskRecord{Result: result}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&taskRecord{}).Where("id = ?", id).Updates(updates).Error
	})
}

// SetArchived changes the task status in the workbench without affecting its Codex session.
func (s *Store) SetArchived(ctx context.Context, id string, archived bool, groupID string) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if archived {
			if err := lockArchiveGroup(tx, groupID, "UPDATE"); err != nil {
				return err
			}
		}
		var task taskRecord
		if err := tx.Clauses(clause.Locking{
			Strength: "UPDATE",
		}).First(&task, "id = ?", id).Error; err != nil {
			return err
		}

		updates := map[string]any{
			"updated_at": now,
		}
		if archived && task.ArchivedAt == nil {
			updates["archive_group_id"] = groupID
			previousStatus := task.Status
			updates["status"] = "archived"
			updates["archived_status"] = &previousStatus
			updates["archived_at"] = &now
		} else if !archived && task.ArchivedAt != nil {
			if task.ArchiveGroupID != nil && *task.ArchiveGroupID == domain.TrashArchiveGroupID {
				return domain.ErrArchiveTrashProtected
			}
			previousStatus := "running"
			if task.ArchivedStatus != nil && *task.ArchivedStatus != "" {
				previousStatus = *task.ArchivedStatus
			}
			updates["status"] = previousStatus
			updates["archived_status"] = nil
			updates["archived_at"] = nil
			updates["archive_group_id"] = nil
		}
		return tx.Model(&taskRecord{}).Where("id = ?", id).Updates(updates).Error
	})
}

func (s *Store) MoveArchivedTasks(ctx context.Context, ids []string, groupID string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockArchiveGroup(tx, groupID, "UPDATE"); err != nil {
			return err
		}
		var tasks []taskRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "status", "archived_at", "archive_group_id").
			Where("id IN ?", ids).Order("id").Find(&tasks).Error; err != nil {
			return err
		}
		if len(tasks) != len(ids) {
			return gorm.ErrRecordNotFound
		}
		for _, task := range tasks {
			if task.ArchiveGroupID != nil && *task.ArchiveGroupID == domain.TrashArchiveGroupID {
				return domain.ErrArchiveTrashProtected
			}
			if task.ArchivedAt == nil && task.Status != "archived" {
				return domain.ErrTaskNotArchived
			}
		}
		updates := map[string]any{"archive_group_id": groupID}
		if groupID == domain.TrashArchiveGroupID {
			updates["archived_at"] = time.Now().UTC()
		}
		return tx.Model(&taskRecord{}).Where("id IN ?", ids).Updates(updates).Error
	})
}

func (s *Store) AppendEvent(ctx context.Context, id, kind, message string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock the parent task so concurrent writers for the same task compare against one prior event.
		var task taskRecord
		if err := tx.Clauses(clause.Locking{
			Strength: "UPDATE",
		}).Select("id").Take(&task, "id = ?", id).Error; err != nil {
			return err
		}

		var previous eventRecord
		err := tx.Where("task_id = ?", id).Order("id DESC").Take(&previous).Error
		if err == nil && previous.Kind == kind && previous.Message == message {
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		event := eventRecord{
			TaskID:    id,
			Kind:      kind,
			Message:   message,
			CreatedAt: time.Now().UTC(),
		}
		return tx.Create(&event).Error
	})
}

func (s *Store) CreateApproval(ctx context.Context, approval domain.Approval, result map[string]any, expectedStatus string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task taskRecord
		if err := tx.Clauses(clause.Locking{
			Strength: "UPDATE",
		}).First(&task, "id = ?", approval.TaskID).Error; err != nil {
			return err
		}

		var existing approvalRecord
		err := tx.First(&existing, "task_id = ? AND status = ?", approval.TaskID, "pending").Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		status := task.Status
		if task.ArchivedAt != nil && task.ArchivedStatus != nil {
			status = *task.ArchivedStatus
			if expectedStatus == "archived" {
				expectedStatus = status
			}
		}
		if task.Phase != "plan" || status != expectedStatus {
			return errors.New("方案审核状态已变化，请刷新任务")
		}

		if approval.ID == "" {
			approval.ID = uuid.NewString()
		}
		now := time.Now().UTC()
		record := approvalRecord{
			ID:        approval.ID,
			TaskID:    approval.TaskID,
			Phase:     approval.Phase,
			Type:      approval.Type,
			Status:    "pending",
			Reason:    approval.Reason,
			Comment:   "",
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}

		taskUpdates := map[string]any{
			"updated_at": now,
			"phase":      approval.Phase,
		}
		if task.ArchivedAt != nil {
			taskUpdates["archived_status"] = "waiting_approval"
		} else {
			taskUpdates["status"] = "waiting_approval"
		}
		if err := tx.Model(&taskRecord{}).
			Where("id = ?", approval.TaskID).
			Updates(taskUpdates).Error; err != nil {
			return err
		}
		if err := tx.Model(&taskRecord{}).Where("id = ?", approval.TaskID).
			Select("result_json").Updates(taskRecord{Result: result}).Error; err != nil {
			return err
		}

		event := eventRecord{
			TaskID:    approval.TaskID,
			Kind:      "approval",
			Message:   "等待用户处理审批",
			CreatedAt: now,
		}
		return tx.Create(&event).Error
	})
}

func (s *Store) ListTasks(ctx context.Context) ([]domain.Task, error) {
	records := make([]taskRecord, 0)
	if err := s.db.WithContext(ctx).Order("updated_at DESC").Find(&records).Error; err != nil {
		return nil, err
	}

	tasks := make([]domain.Task, 0, len(records))
	for _, record := range records {
		tasks = append(tasks, taskRecordToDomain(record))
	}
	return tasks, nil
}

func (s *Store) ListTaskSummaries(ctx context.Context) ([]domain.Task, error) {
	var records []taskRecord
	if err := s.db.WithContext(ctx).
		Select("id, title, phase, status, codex_thread_id, archived_at, created_at, updated_at").Find(&records).Error; err != nil {
		return nil, err
	}
	tasks := make([]domain.Task, 0, len(records))
	for _, record := range records {
		tasks = append(tasks, taskRecordToDomain(record))
	}
	return tasks, nil
}

func (s *Store) GetTask(ctx context.Context, id string) (domain.Task, error) {
	var record taskRecord
	if err := s.db.WithContext(ctx).First(&record, "id = ?", id).Error; err != nil {
		return domain.Task{}, err
	}

	task := taskRecordToDomain(record)
	task.Events = make([]domain.Event, 0)
	var eventRecords []eventRecord
	if err := s.db.WithContext(ctx).
		Where("task_id = ?", id).
		Order("id DESC").
		Limit(100).
		Find(&eventRecords).Error; err != nil {
		return task, err
	}
	for _, event := range eventRecords {
		task.Events = append(task.Events, domain.Event{
			ID:        int64(event.ID),
			Kind:      event.Kind,
			Message:   event.Message,
			CreatedAt: event.CreatedAt,
		})
	}

	approval, err := s.PendingApproval(ctx, id)
	if err == nil {
		task.Approval = &approval
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return task, err
	}
	return task, nil
}

func (s *Store) PendingApproval(ctx context.Context, id string) (domain.Approval, error) {
	var record approvalRecord
	err := s.db.WithContext(ctx).
		Where("task_id = ? AND status = ?", id, "pending").
		Order("created_at DESC").
		First(&record).Error
	if err != nil {
		return domain.Approval{}, err
	}
	return domain.Approval{
		ID:        record.ID,
		TaskID:    record.TaskID,
		Phase:     record.Phase,
		Type:      record.Type,
		Status:    record.Status,
		Reason:    record.Reason,
		Comment:   record.Comment,
		UpdatedAt: record.UpdatedAt,
	}, nil
}

func (s *Store) ResolveApproval(ctx context.Context, id, status, comment string) error {
	result := s.db.WithContext(ctx).
		Model(&approvalRecord{}).
		Where("id = ? AND status = ?", id, "pending").
		Updates(map[string]any{
			"status":     status,
			"comment":    comment,
			"updated_at": time.Now().UTC(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (s *Store) CompleteApproval(ctx context.Context, approvalID, taskID, approvalStatus, comment, taskPhase, taskStatus string, resultUpdates ...map[string]any) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task taskRecord
		if err := tx.Clauses(clause.Locking{
			Strength: "UPDATE",
		}).First(&task, "id = ?", taskID).Error; err != nil {
			return err
		}

		now := time.Now().UTC()
		result := tx.Model(&approvalRecord{}).
			Where("id = ? AND task_id = ? AND status = ?", approvalID, taskID, "pending").
			Updates(map[string]any{
				"status":     approvalStatus,
				"comment":    comment,
				"updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}

		taskUpdates := map[string]any{
			"updated_at": now,
		}
		if task.ArchivedAt != nil {
			taskUpdates["archived_status"] = taskStatus
		} else {
			taskUpdates["status"] = taskStatus
		}
		if taskPhase != "" {
			taskUpdates["phase"] = taskPhase
		}
		if err := tx.Model(&taskRecord{}).Where("id = ?", taskID).Updates(taskUpdates).Error; err != nil {
			return err
		}

		if len(resultUpdates) > 0 {
			if err := tx.Model(&taskRecord{}).Where("id = ?", taskID).
				Select("result_json").Updates(taskRecord{Result: resultUpdates[0]}).Error; err != nil {
				return err
			}
		}

		event := eventRecord{
			TaskID:    taskID,
			Kind:      "approval",
			Message:   "用户已提交审批决定",
			CreatedAt: now,
		}
		return tx.Create(&event).Error
	})
}

func (s *Store) UpdateResult(ctx context.Context, id string, result map[string]any) error {
	return s.db.WithContext(ctx).
		Model(&taskRecord{}).
		Where("id = ?", id).
		Select("result_json", "updated_at").Updates(taskRecord{
		Result:    result,
		UpdatedAt: time.Now().UTC(),
	}).Error
}

func (s *Store) SaveMissingApifoxOverview(ctx context.Context, id string, index int, summary string, endpoints json.RawMessage) error {
	path := fmt.Sprintf("$.releaseSteps[%d]", index)
	return s.db.WithContext(ctx).Model(&taskRecord{}).
		Where("id = ? AND JSON_UNQUOTE(JSON_EXTRACT(result_json, ?)) = ? AND JSON_UNQUOTE(JSON_EXTRACT(result_json, ?)) = ?", id, path+".id", "update_apifox", path+".status", "success").
		Where("COALESCE(JSON_UNQUOTE(JSON_EXTRACT(result_json, ?)), '') IN ('', 'null')", path+".summary").
		UpdateColumn("result_json", gorm.Expr("JSON_SET(result_json, ?, ?, ?, JSON_EXTRACT(?, '$'))", path+".summary", summary, path+".endpoints", string(endpoints))).Error
}

func taskRecordFromDomain(task domain.Task) taskRecord {
	var threadID *string
	if task.CodexThreadID != "" {
		threadID = &task.CodexThreadID
	}
	return taskRecord{
		ID:                     task.ID,
		Title:                  task.Title,
		RepositoryPath:         task.RepositoryPath,
		Description:            task.Description,
		ImplementationApproach: task.ImplementationApproach,
		Phase:                  task.Phase,
		Status:                 task.Status,
		CodexThreadID:          threadID,
		Result:                 task.Result,
		ArchivedAt:             task.ArchivedAt,
		CreatedAt:              task.CreatedAt,
		UpdatedAt:              task.UpdatedAt,
	}
}

func taskRecordToDomain(record taskRecord) domain.Task {
	threadID := ""
	if record.CodexThreadID != nil {
		threadID = *record.CodexThreadID
	}
	result := record.Result
	if result == nil {
		result = map[string]any{}
	}
	var archiveGroupID string
	if record.ArchivedAt != nil || record.Status == "archived" {
		archiveGroupID = domain.DefaultArchiveGroupID
		if record.ArchiveGroupID != nil {
			archiveGroupID = *record.ArchiveGroupID
		}
	}
	return domain.Task{
		ID:                     record.ID,
		Title:                  record.Title,
		RepositoryPath:         record.RepositoryPath,
		Description:            record.Description,
		ImplementationApproach: record.ImplementationApproach,
		Phase:                  record.Phase,
		Status:                 record.Status,
		CodexThreadID:          threadID,
		Result:                 result,
		ArchivedAt:             record.ArchivedAt,
		ArchiveGroupID:         archiveGroupID,
		CreatedAt:              record.CreatedAt,
		UpdatedAt:              record.UpdatedAt,
	}
}
