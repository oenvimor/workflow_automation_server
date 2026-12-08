package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 本地目录
func registerDirectoryRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/directories", workflow.BrowseDirectories) // 浏览本机目录，供选择项目路径使用。
}
