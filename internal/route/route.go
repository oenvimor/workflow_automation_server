package route

import (
	"net/http"

	"workflow-automation/internal/controller"
)

// New builds the HTTP route table. Handlers and business logic stay in the controller/service layers.
func New(workflow *controller.Workflow) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", workflow.Health)
	mux.HandleFunc("GET /api/stable-release", workflow.StableReleaseStatus)
	mux.HandleFunc("POST /api/stable-release", workflow.StartStableRelease)
	mux.HandleFunc("GET /api/status", workflow.Status)
	mux.HandleFunc("POST /api/codex/reload", workflow.ReloadCodex)
	mux.HandleFunc("GET /api/codex/models", workflow.Models)
	mux.HandleFunc("GET /api/codex/usage", workflow.AccountUsage)
	mux.HandleFunc("GET /api/codex/rate-limits", workflow.AccountRateLimits)
	mux.HandleFunc("GET /api/directories", workflow.BrowseDirectories)
	mux.HandleFunc("GET /api/archive-groups", workflow.ListArchiveGroups)
	mux.HandleFunc("POST /api/archive-groups", workflow.CreateArchiveGroup)
	mux.HandleFunc("PATCH /api/archive-groups/{id}", workflow.RenameArchiveGroup)
	mux.HandleFunc("DELETE /api/archive-groups/{id}", workflow.DeleteArchiveGroup)
	mux.HandleFunc("PUT /api/archive-groups/order", workflow.ReorderArchiveGroups)
	mux.HandleFunc("GET /api/tasks", workflow.ListTasks)
	mux.HandleFunc("POST /api/tasks", workflow.CreateTask)
	mux.HandleFunc("GET /api/tasks/{id}", workflow.GetTask)
	mux.HandleFunc("GET /api/tasks/{id}/deployment-logs/{log}", workflow.DeploymentLog)
	mux.HandleFunc("GET /api/tasks/{id}/conversation", workflow.Conversation)
	mux.HandleFunc("GET /api/tasks/{id}/conversation/images/{image}", workflow.MessageImage)
	mux.HandleFunc("GET /api/tasks/{id}/conversation/events", workflow.ConversationEvents)
	mux.HandleFunc("POST /api/tasks/{id}/messages", workflow.SendMessage)
	mux.HandleFunc("POST /api/tasks/{id}/user-input", workflow.AnswerUserInput)
	mux.HandleFunc("POST /api/tasks/{id}/stop", workflow.Stop)
	mux.HandleFunc("POST /api/tasks/{id}/release-session-lock", workflow.ReleaseSessionLock)
	mux.HandleFunc("GET /api/tasks/{id}/sql-migration", workflow.SQLMigrationPreview)
	mux.HandleFunc("POST /api/tasks/{id}/approvals", workflow.Approval)
	mux.HandleFunc("POST /api/tasks/{id}/archive", workflow.ArchiveTask)
	mux.HandleFunc("PATCH /api/tasks/{id}/archive", workflow.MoveArchivedTask)
	mux.HandleFunc("DELETE /api/tasks/{id}/archive", workflow.RestoreTask)
	mux.HandleFunc("GET /api/tasks/{id}/git", workflow.GitInfo)
	mux.HandleFunc("GET /api/tasks/{id}/git/repositories", workflow.GitRepositories)
	mux.HandleFunc("GET /api/tasks/{id}/git/diff", workflow.GitDiff)
	mux.HandleFunc("POST /api/tasks/{id}/git", workflow.GitOperation)
	return securityHeaders(mux)
}
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
