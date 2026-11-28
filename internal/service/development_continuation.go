package service

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

const maxDevelopmentContinuations = 2

const developmentContinuationPrompt = "继续完成已审核方案。上一轮提前结束了，请从现有代码和执行结果接着做，立即实现下一个可执行的步骤并验证。还有可执行的工作时继续调用工具，不要只汇报剩余事项。只有存在明确且无法自行解决的阻塞时才结束并发出 development_blocked。"

func developmentPrompt(task domain.Task, message string) string {
	plan, _ := task.Result["approvedPlan"].(string)
	if strings.TrimSpace(plan) == "" {
		plan = "No approved plan is stored in the workbench. Recover the approved scope from this session."
	}
	var state strings.Builder
	fmt.Fprintf(&state, "\nTask context (verify against the working tree):\nRequirement: %s\nApproved plan:\n%s", task.Description, plan)
	if checkpoint, ok := task.Result["developmentCheckpoint"].(map[string]any); ok {
		fmt.Fprintf(&state, "\nPrevious checkpoint: %s\nSuggested next action: %s", checkpoint["summary"], checkpoint["nextAction"])
		if checks, ok := checkpoint["checks"].([]any); ok && len(checks) > 0 {
			fmt.Fprintf(&state, "\nPrevious verification: %v", checks)
		}
	}
	// Insert context before the request so the UI still shows the original user text.
	prompt, _, _ := strings.Cut(workflowPrompt("development", ""), userRequestHeader)
	return prompt + state.String() + userRequestHeader + message
}

type developmentRun struct {
	mu        sync.Mutex
	remaining int
}

func (h *conversationHub) developmentRun(taskID string) *developmentRun {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &h.state(taskID).development
}

// takeContinuation is called with the run locked.
func (r *developmentRun) takeContinuation() (int, bool) {
	if r.remaining <= 0 {
		return 0, false
	}
	r.remaining--
	return maxDevelopmentContinuations - r.remaining, true
}

func (w *Workflow) continueDevelopment(ctx context.Context, task domain.Task, run *developmentRun) {
	attempt, ok := run.takeContinuation()
	if !ok {
		_ = w.repo.SetStatus(ctx, task.ID, "waiting_user")
		_ = w.repo.AppendEvent(ctx, task.ID, "system", "开发尚未完成，已停止自动续跑，可发送消息继续")
		return
	}
	_ = w.repo.AppendEvent(ctx, task.ID, "system", fmt.Sprintf("开发尚未完成，Codex 自动续跑（%d/%d）", attempt, maxDevelopmentContinuations))

	if err := codex.Send(task.CodexThreadID, developmentPrompt(task, developmentContinuationPrompt), w.callbacks(task.ID)); err != nil {
		run.remaining = 0
		log.Printf("continue development task_id=%s attempt=%d err=%v", task.ID, attempt, err)
		// Sending can consume most of the completion callback's timeout.
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = w.repo.SetStatus(saveCtx, task.ID, "codex_error")
		_ = w.repo.AppendEvent(saveCtx, task.ID, "error", "无法启动开发续跑，可发送消息继续")
	}
}
