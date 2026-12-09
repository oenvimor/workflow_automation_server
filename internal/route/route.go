package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// New builds the HTTP route table. Handlers and business logic stay in the controller/service layers.
func New(workflow *controller.Workflow) http.Handler {
	mux := http.NewServeMux()

	registerSystemRoutes(mux, workflow)       // 服务状态与稳定版发布
	registerCodexRoutes(mux, workflow)        // Codex 配置与账号
	registerDirectoryRoutes(mux, workflow)    // 本地目录浏览
	registerTaskRoutes(mux, workflow)         // 任务与部署日志
	registerConversationRoutes(mux, workflow) // 任务会话与执行控制
	registerReviewRoutes(mux, workflow)       // 任务审核与 SQL 迁移
	registerArchiveRoutes(mux, workflow)      // 任务归档与恢复
	registerArchiveGroupRoutes(mux, workflow) // 归档分组管理
	registerGitRoutes(mux, workflow)          // Git 仓库操作

	registerRequirementRoutes(mux, workflow)

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
