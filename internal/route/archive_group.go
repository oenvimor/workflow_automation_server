package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 归档分组管理
func registerArchiveGroupRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/archive-groups", workflow.ListArchiveGroups)          // 列出任务归档分组。
	mux.HandleFunc("POST /api/archive-groups", workflow.CreateArchiveGroup)        // 创建任务归档分组。
	mux.HandleFunc("PATCH /api/archive-groups", workflow.RenameArchiveGroup)       // 重命名指定的归档分组。
	mux.HandleFunc("DELETE /api/archive-groups", workflow.DeleteArchiveGroup)      // 删除指定的归档分组。
	mux.HandleFunc("PUT /api/archive-groups/order", workflow.ReorderArchiveGroups) // 保存归档分组的显示顺序。
}
