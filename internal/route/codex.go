package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// Codex 配置与账号
func registerCodexRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/codex/assistant/history", workflow.AssistantHistory)
	mux.HandleFunc("GET /api/codex/assistant/images/{session}/{name}", workflow.AssistantImage)
	mux.HandleFunc("POST /api/codex/assistant", workflow.AssistantTurn)
	mux.HandleFunc("DELETE /api/codex/assistant", workflow.ResetAssistant)
	mux.HandleFunc("POST /api/codex/assistant/answer", workflow.AnswerAssistant)
	mux.HandleFunc("POST /api/codex/reload", workflow.ReloadCodex)           // 重新加载 Codex 配置。
	mux.HandleFunc("GET /api/codex/models", workflow.Models)                 // 列出 Codex 可用模型。
	mux.HandleFunc("GET /api/codex/usage", workflow.AccountUsage)            // 查询 Codex 账号使用情况。
	mux.HandleFunc("GET /api/codex/rate-limits", workflow.AccountRateLimits) // 查询 Codex 账号的速率限制和剩余额度。
}
