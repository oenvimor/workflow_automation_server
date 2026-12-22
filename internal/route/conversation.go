package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// 任务会话与执行控制
func registerConversationRoutes(mux *http.ServeMux, workflow *controller.Workflow) {
	mux.HandleFunc("GET /api/tasks/usage", workflow.TaskUsage)
	mux.HandleFunc("GET /api/tasks/conversation", workflow.Conversation)                // 读取任务关联的 Codex 会话记录。
	mux.HandleFunc("GET /api/tasks/conversation/images", workflow.MessageImage)         // 获取任务会话中的指定图片。
	mux.HandleFunc("GET /api/tasks/conversation/events", workflow.ConversationEvents)   // 通过 SSE 订阅任务会话的实时事件。
	mux.HandleFunc("POST /api/tasks/messages", workflow.SendMessage)                    // 向任务关联的 Codex 会话发送消息。
	mux.HandleFunc("POST /api/tasks/user-input", workflow.AnswerUserInput)              // 提交对 Codex 提问或确认请求的答复。
	mux.HandleFunc("POST /api/tasks/stop", workflow.Stop)                               // 停止任务当前的 Codex 执行。
	mux.HandleFunc("POST /api/tasks/release-session-lock", workflow.ReleaseSessionLock) // 释放任务关联的空闲 Codex 会话写入锁。
}
