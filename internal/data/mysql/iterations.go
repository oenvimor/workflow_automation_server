package mysql

import (
	"context"
	"errors"

	driver "github.com/go-sql-driver/mysql"
	"workflow-automation/internal/domain"
)

const iterationTable = "workflow_iterations"

func (s *Store) ListIterations(ctx context.Context) ([]domain.Iteration, error) {
	items := []domain.Iteration{}
	err := s.db.WithContext(ctx).Table(iterationTable + " AS i").
		Select("i.id, i.name, i.created_at, COUNT(r.id) AS requirement_count").
		Joins("LEFT JOIN " + requirementTable + " AS r ON r.iteration_id = i.id").
		Group("i.id, i.name, i.created_at").Order("i.created_at DESC, i.id DESC").Scan(&items).Error
	return items, err
}

func (s *Store) CreateIteration(ctx context.Context, item domain.Iteration) error {
	err := s.db.WithContext(ctx).Table(iterationTable).
		Create(map[string]any{"id": item.ID, "name": item.Name, "created_at": item.CreatedAt}).Error
	var mysqlErr *driver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return domain.ErrIterationNameExists
	}
	return err
}

func (s *Store) DeleteIteration(ctx context.Context, id string) error {
	result := s.db.WithContext(ctx).Exec("DELETE FROM "+iterationTable+" WHERE id = ?", id)
	if result.Error == nil && result.RowsAffected == 0 {
		return domain.ErrIterationNotFound
	}
	return result.Error
}
