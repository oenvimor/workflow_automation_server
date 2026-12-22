package mysql

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
	"workflow-automation/internal/diagnostics"
)

type checkpointRow struct {
	ThreadID  string `gorm:"primaryKey"`
	TaskID    string
	Snapshot  diagnostics.Checkpoint `gorm:"serializer:json"`
	UpdatedAt time.Time
}

func (checkpointRow) TableName() string { return "codex_thread_usage_checkpoint" }

type usageRow struct {
	ID                       uint64
	TaskID, ThreadID, TurnID string
	Detail                   diagnostics.Turn `gorm:"serializer:json"`
	UpdatedAt                time.Time
}

func (usageRow) TableName() string { return "codex_turn_usage" }

func (s *Store) SaveUsage(ctx context.Context, e diagnostics.Event) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Match archive cleanup lock order and reject writes after permanent deletion.
		var task taskRecord
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").Take(&task, "id = ?", e.Task).Error; err != nil {
			return err
		}
		cp := checkpointRow{ThreadID: e.Thread, TaskID: e.Task}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&cp).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&cp).Error; err != nil {
			return err
		}
		if cp.TaskID != e.Task {
			return errors.New("thread ownership mismatch")
		}
		var row usageRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("thread_id=? AND turn_id=?", e.Thread, e.ID).Limit(1).Find(&row).Error; err != nil {
			return err
		}
		if row.ID == 0 {
			if e.Start == nil {
				return errors.New("unbound usage event")
			}
			row = usageRow{TaskID: e.Task, ThreadID: e.Thread, TurnID: e.ID}
		} else if row.TaskID != e.Task {
			return errors.New("turn ownership mismatch")
		}
		row.Detail.Apply(&cp.Snapshot, e)
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		return tx.Save(&cp).Error
	})
}

func (s *Store) ReadUsage(ctx context.Context, task string) ([]diagnostics.Turn, error) {
	var rows []usageRow
	if err := s.db.WithContext(ctx).Select("detail").Where("task_id=?", task).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	turns := make([]diagnostics.Turn, len(rows))
	for i := range rows {
		turns[i] = rows[i].Detail
	}
	return turns, nil
}
