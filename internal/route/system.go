package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 服务状态与稳定版发布
func registerSystemRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/dashboard/summary", workflow.DashboardSummary)
	mux.HandleFunc("GET /api/health", workflow.Health)                      // 检查 MySQL 是否可用，供健康探针调用。
	mux.HandleFunc("GET /api/status", workflow.Status)                      // 查询工作台运行状态和依赖连接状态。
	mux.HandleFunc("GET /api/stable-release", workflow.StableReleaseStatus) // 查询稳定版发布的运行状态。
	mux.HandleFunc("POST /api/stable-release", workflow.StartStableRelease) // 启动稳定版发布。
}
