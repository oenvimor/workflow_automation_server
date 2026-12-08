package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 任务归档
func registerArchiveRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("POST /api/tasks/{id}/archive", workflow.ArchiveTask)       // 将指定任务归档。
	mux.HandleFunc("PATCH /api/tasks/{id}/archive", workflow.MoveArchivedTask) // 调整已归档任务所属的分组。
	mux.HandleFunc("DELETE /api/tasks/{id}/archive", workflow.RestoreTask)     // 取消指定任务的归档。
}
