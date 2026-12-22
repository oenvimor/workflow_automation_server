package mysql

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"workflow-automation/internal/domain"
	"workflow-automation/migrations"
)

// Migrate creates missing tables, then applies the data-preserving workflow migrations.
func Migrate(ctx context.Context, db *gorm.DB) error {
	db = db.WithContext(ctx)
	if err := db.AutoMigrate(
		&migrationRecord{},
		&taskRecord{},
		&approvalRecord{},
		&eventRecord{},
		&sessionLockRecord{},
		&archiveGroupRecord{},
	); err != nil {
		return err
	}

	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&archiveGroupRecord{
		ID: domain.DefaultArchiveGroupID, Name: "默认分组",
	}).Error; err != nil {
		return err
	}

	// Version 2 removes stored Codex conversation text while retaining event metadata.
	if err := applyMigration(db, 2, func(tx *gorm.DB) error {
		var events []eventRecord
		if err := tx.Where("kind IN ?", []string{"user", "codex"}).Find(&events).Error; err != nil {
			return err
		}
		for i := range events {
			if events[i].Kind == "user" {
				events[i].Message = "用户提交了后续指令"
			} else {
				events[i].Message = "Codex 活动正文已改为通过会话 ID 查询"
			}
			if err := tx.Save(&events[i]).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}

	// AutoMigrate adds the implementation preference column before recording version 3.
	if err := applyMigration(db, 3, func(*gorm.DB) error {
		return nil
	}); err != nil {
		return err
	}

	// GORM does not remove obsolete columns during AutoMigrate, so version 4 drops rules_json explicitly.
	if err := applyMigration(db, 4, func(tx *gorm.DB) error {
		if tx.Migrator().HasColumn(&taskRecord{}, "rules_json") {
			return tx.Migrator().DropColumn(&taskRecord{}, "rules_json")
		}
		return nil
	}); err != nil {
		return err
	}
	if err := applyMigration(db, 5, func(tx *gorm.DB) error { return tx.Exec(migrations.CreateRequirements).Error }); err != nil {
		return err
	}
	if err := applyMigration(db, 6, func(tx *gorm.DB) error {
		var columns int
		if err := tx.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?", requirementTable, "images_json").Scan(&columns).Error; err != nil {
			return err
		}
		if columns > 0 {
			return nil
		}
		return tx.Exec(migrations.AddRequirementContent).Error
	}); err != nil {
		return err
	}
	if err := applyMigration(db, 7, func(tx *gorm.DB) error { return tx.Exec(migrations.CreateIterations).Error }); err != nil {
		return err
	}
	if err := applyMigration(db, 8, func(tx *gorm.DB) error {
		var columns int
		if err := tx.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?", requirementTable, "iteration_id").Scan(&columns).Error; err != nil {
			return err
		}
		if columns > 0 {
			return nil
		}
		return tx.Exec(migrations.LinkRequirementIterations).Error
	}); err != nil {
		return err
	}
	if err := applyMigration(db, 9, func(tx *gorm.DB) error {
		var columns int
		if err := tx.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?", requirementTable, "body_html").Scan(&columns).Error; err != nil {
			return err
		}
		if columns > 0 {
			return nil
		}
		return tx.Exec(migrations.AddRequirementRichContent).Error
	}); err != nil {
		return err
	}
	if err := applyMigration(db, 10, func(tx *gorm.DB) error {
		return tx.Transaction(func(tx *gorm.DB) error {
			for _, statement := range strings.Split(migrations.CreateArchiveTrash, ";") {
				if statement = strings.TrimSpace(statement); statement != "" {
					if err := tx.Exec(statement).Error; err != nil {
						return err
					}
				}
			}
			return nil
		})
	}); err != nil {
		return err
	}
	if err := applyMigration(db, 14, func(tx *gorm.DB) error {
		var columns int64
		if err := tx.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?", requirementTable, "ding_talk_project_url").Scan(&columns).Error; err != nil {
			return err
		}
		if columns > 0 {
			return nil
		}
		return tx.Exec(migrations.AddDingTalkProjectURL).Error
	}); err != nil {
		return err
	}
	return applyMigration(db, 15, func(tx *gorm.DB) error {
		if err := tx.Exec(migrations.CreateTurnUsage).Error; err != nil {
			return err
		}
		return tx.Exec(migrations.CreateThreadCheckpoint).Error
	})
}

// applyMigration skips completed versions and records a version only after its changes succeed.
func applyMigration(db *gorm.DB, version int, migrate func(*gorm.DB) error) error {
	var record migrationRecord
	err := db.First(&record, "version = ?", version).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	if err := migrate(db); err != nil {
		return err
	}
	return db.Create(&migrationRecord{
		Version:   version,
		AppliedAt: time.Now().UTC(),
	}).Error
}
