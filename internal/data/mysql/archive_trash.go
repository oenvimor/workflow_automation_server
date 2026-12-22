package mysql

import (
	"context"
	"log"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"workflow-automation/internal/domain"
)

const archiveTrashRetention = 7 * 24 * time.Hour

// RunArchiveTrashCleanup checks for expired tasks at startup and once a minute thereafter.
func (s *Store) RunArchiveTrashCleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.purgeArchiveTrash(callCtx, time.Now().UTC().Add(-archiveTrashRetention))
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("clean up archive trash: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Store) purgeArchiveTrash(ctx context.Context, cutoff time.Time) error {
	const batchSize = 200
	for {
		var ids []string
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&taskRecord{}).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("archive_group_id = ? AND archived_at <= ?", domain.TrashArchiveGroupID, cutoff).
				Order("archived_at, id").Limit(batchSize).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
				return err
			}
			if err := tx.Where("task_id IN ?", ids).Delete(&approvalRecord{}).Error; err != nil {
				return err
			}
			if err := tx.Where("task_id IN ?", ids).Delete(&eventRecord{}).Error; err != nil {
				return err
			}
			for _, table := range []string{"codex_turn_usage", "codex_thread_usage_checkpoint"} {
				if err := tx.Exec("DELETE FROM "+table+" WHERE task_id IN ?", ids).Error; err != nil {
					return err
				}
			}
			return tx.Where("id IN ?", ids).Delete(&taskRecord{}).Error
		})
		if err != nil || len(ids) < batchSize {
			return err
		}
	}
}
