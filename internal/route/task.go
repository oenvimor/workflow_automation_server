package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 任务与部署日志
func registerTaskRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/tasks", workflow.ListTasks)                     // 列出工作流任务。
	mux.HandleFunc("POST /api/tasks", workflow.CreateTask)                   // 创建工作流任务并启动初始分析。
	mux.HandleFunc("GET /api/tasks/detail", workflow.GetTask)                // 查询指定任务的详情。
	mux.HandleFunc("GET /api/tasks/deployment-logs", workflow.DeploymentLog) // 读取指定任务的部署日志。
}
