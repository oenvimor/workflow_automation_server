package bootstrap

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"gorm.io/gorm"
	"workflow-automation/internal/controller"
	"workflow-automation/internal/data/mysql"
	"workflow-automation/internal/route"
	"workflow-automation/internal/service"
)

// NewHandler assembles data, service, controller, and route dependencies.
func NewHandler(db *gorm.DB) (http.Handler, error) {
	store := mysql.New(db)
	workflowService := service.New(store)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := workflowService.RecoverPausedTasks(ctx); err != nil {
		return nil, fmt.Errorf("recover paused tasks: %w", err)
	}
	if err := workflowService.BackfillApifoxOverviews(ctx); err != nil {
		log.Printf("backfill Apifox overviews: %v", err)
	}
	workflowController := controller.NewWorkflow(workflowService)
	return route.New(workflowController), nil
}
