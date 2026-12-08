package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 任务会话与执行控制
func registerConversationRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/tasks/{id}/conversation", workflow.Conversation)                // 读取任务关联的 Codex 会话记录。
	mux.HandleFunc("GET /api/tasks/{id}/conversation/images/{image}", workflow.MessageImage) // 获取任务会话中的指定图片。
	mux.HandleFunc("GET /api/tasks/{id}/conversation/events", workflow.ConversationEvents)   // 通过 SSE 订阅任务会话的实时事件。
	mux.HandleFunc("POST /api/tasks/{id}/messages", workflow.SendMessage)                    // 向任务关联的 Codex 会话发送消息。
	mux.HandleFunc("POST /api/tasks/{id}/user-input", workflow.AnswerUserInput)              // 提交对 Codex 提问或确认请求的答复。
	mux.HandleFunc("POST /api/tasks/{id}/stop", workflow.Stop)                               // 停止任务当前的 Codex 执行。
	mux.HandleFunc("POST /api/tasks/{id}/release-session-lock", workflow.ReleaseSessionLock) // 释放任务关联的空闲 Codex 会话写入锁。
}
