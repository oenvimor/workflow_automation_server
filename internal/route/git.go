package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// Git 仓库操作
func registerGitRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/tasks/{id}/git", workflow.GitInfo)                      // 查询任务仓库的 Git 状态。
	mux.HandleFunc("GET /api/tasks/{id}/git/repositories", workflow.GitRepositories) // 列出任务目录下可用的 Git 仓库。
	mux.HandleFunc("GET /api/tasks/{id}/git/diff", workflow.GitDiff)                 // 读取指定文件的 Git 差异。
	mux.HandleFunc("POST /api/tasks/{id}/git", workflow.GitOperation)                // 对任务仓库执行指定的 Git 操作。
}
