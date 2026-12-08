package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 任务审核与 SQL 迁移
func registerReviewRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("POST /api/tasks/{id}/approvals", workflow.Approval)               // 提交任务当前阶段的审核操作。
	mux.HandleFunc("GET /api/tasks/{id}/sql-migration", workflow.SQLMigrationPreview) // 预览任务待审核的 SQL 迁移内容。
}
