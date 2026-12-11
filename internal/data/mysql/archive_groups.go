package mysql

import (
	"context"
	"errors"

	driver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"workflow-automation/internal/domain"
)

func (s *Store) ListArchiveGroups(ctx context.Context) ([]domain.ArchiveGroup, error) {
	var records []archiveGroupRecord
	if err := s.db.WithContext(ctx).Order("position, name, id").Find(&records).Error; err != nil {
		return nil, err
	}
	groups := make([]domain.ArchiveGroup, 0, len(records))
	for _, record := range records {
		groups = append(groups, domain.ArchiveGroup(record))
	}
	return groups, nil
}

func (s *Store) CreateArchiveGroup(ctx context.Context, group domain.ArchiveGroup) error {
	if group.ParentID == domain.TrashArchiveGroupID {
		return domain.ErrArchiveTrashProtected
	}
	return s.archiveGroupTransaction(ctx, func(tx *gorm.DB) error {
		if group.ParentID != "" {
			var parent archiveGroupRecord
			if err := tx.First(&parent, "id = ?", group.ParentID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return domain.ErrArchiveGroupNotFound
				}
				return err
			}
			if parent.ParentID != "" {
				return domain.ErrArchiveGroupDepth
			}
		}
		record := archiveGroupRecord(group)
		if err := tx.Model(&archiveGroupRecord{}).Where("parent_id = ?", group.ParentID).
			Select("COALESCE(MAX(position), 0) + 1").Scan(&record.Position).Error; err != nil {
			return err
		}
		return archiveGroupWriteError(tx.Create(&record).Error)
	})
}

func (s *Store) RenameArchiveGroup(ctx context.Context, id, name string) error {
	if id == domain.TrashArchiveGroupID {
		return domain.ErrArchiveTrashProtected
	}
	db := s.db.WithContext(ctx)
	var record archiveGroupRecord
	if err := db.First(&record, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrArchiveGroupNotFound
		}
		return err
	}
	return archiveGroupWriteError(db.Model(&record).Update("name", name).Error)
}

func lockArchiveGroup(tx *gorm.DB, id, strength string) error {
	err := tx.Clauses(clause.Locking{Strength: strength}).Select("id").Take(&archiveGroupRecord{}, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.ErrArchiveGroupNotFound
	}
	return err
}

func (s *Store) archiveGroupTransaction(ctx context.Context, operation func(*gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockArchiveGroup(tx, domain.DefaultArchiveGroupID, "UPDATE"); err != nil {
			return err
		}
		return operation(tx)
	})
}

func (s *Store) DeleteArchiveGroup(ctx context.Context, id string) error {
	if id == domain.TrashArchiveGroupID {
		return domain.ErrArchiveTrashProtected
	}
	if id == domain.DefaultArchiveGroupID {
		return domain.ErrDeleteDefaultArchiveGroup
	}
	return s.archiveGroupTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockArchiveGroup(tx, id, "UPDATE"); err != nil {
			return err
		}
		var children []archiveGroupRecord
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("parent_id = ?", id).Find(&children).Error; err != nil {
			return err
		}
		ids := []string{id}
		for _, child := range children {
			ids = append(ids, child.ID)
		}
		if err := tx.Model(&taskRecord{}).Where("archive_group_id IN ?", ids).
			UpdateColumn("archive_group_id", domain.DefaultArchiveGroupID).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", ids).Delete(&archiveGroupRecord{}).Error
	})
}

func (s *Store) ReorderArchiveGroups(ctx context.Context, parentID string, ids []string) error {
	return s.archiveGroupTransaction(ctx, func(tx *gorm.DB) error {
		var siblings []string
		if err := tx.Model(&archiveGroupRecord{}).Where("parent_id = ?", parentID).Pluck("id", &siblings).Error; err != nil {
			return err
		}
		if len(siblings) != len(ids) {
			return domain.ErrArchiveGroupOrder
		}
		remaining := make(map[string]bool, len(siblings))
		for _, id := range siblings {
			remaining[id] = true
		}
		for i, id := range ids {
			if !remaining[id] {
				return domain.ErrArchiveGroupOrder
			}
			delete(remaining, id)
			if err := tx.Model(&archiveGroupRecord{}).Where("id = ?", id).Update("position", i+1).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func archiveGroupWriteError(err error) error {
	var mysqlError *driver.MySQLError
	if errors.As(err, &mysqlError) && mysqlError.Number == 1062 {
		return domain.ErrArchiveGroupNameExists
	}
	return err
}
