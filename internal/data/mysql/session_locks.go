package mysql

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"workflow-automation/internal/domain"
)

func (s *Store) AcquireSessionLock(ctx context.Context, taskID, environment string, expiresAt time.Time) (string, bool, error) {
	now := time.Now().UTC()
	owner := ""
	occupied := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lock sessionLockRecord
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lock, "task_id = ?", taskID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			candidate := sessionLockRecord{TaskID: taskID, Environment: environment, ExpiresAt: expiresAt, UpdatedAt: now}
			created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate)
			if created.Error != nil {
				return created.Error
			}
			if created.RowsAffected == 1 {
				return nil
			}
			err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lock, "task_id = ?", taskID).Error
		}
		if err != nil {
			return err
		}
		if lock.ExpiresAt.After(now) && lock.Environment != environment {
			owner, occupied = lock.Environment, true
			return nil
		}
		return tx.Model(&sessionLockRecord{}).Where("task_id = ?", taskID).Updates(map[string]any{
			"environment": environment, "expires_at": expiresAt, "updated_at": now,
		}).Error
	})
	return owner, occupied, err
}

func (s *Store) RenewSessionLock(ctx context.Context, taskID, environment string, expiresAt time.Time) error {
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&sessionLockRecord{}).
		Where("task_id = ? AND environment = ? AND expires_at > ?", taskID, environment, now).
		Updates(map[string]any{"expires_at": expiresAt, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("workflow session lock expired or changed owner")
	}
	return nil
}

func (s *Store) ReleaseSessionLock(ctx context.Context, taskID, environment string) error {
	return s.db.WithContext(ctx).Where("task_id = ? AND environment = ?", taskID, environment).
		Delete(&sessionLockRecord{}).Error
}

func (s *Store) GetSessionLock(ctx context.Context, taskID string, now time.Time) (domain.SessionLock, bool, error) {
	var record sessionLockRecord
	err := s.db.WithContext(ctx).Where("task_id = ? AND expires_at > ?", taskID, now).
		Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.SessionLock{}, false, nil
	}
	if err != nil {
		return domain.SessionLock{}, false, err
	}
	return domain.SessionLock{Environment: record.Environment, ExpiresAt: record.ExpiresAt}, true, nil
}
