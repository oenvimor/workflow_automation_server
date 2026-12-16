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

const maxDevelopmentContinuations = 100
const maxDevelopmentIdleTurns = 5

const legacyDevelopmentContinuationPrompt = "继续完成已审核方案。上一轮提前结束了，请从现有代码和执行结果接着做，立即实现下一个可执行的步骤并验证。还有可执行的工作时继续调用工具，不要只汇报剩余事项。只有存在明确且无法自行解决的阻塞时才结束并发出 development_blocked。"
const developmentContinuationPrompt = "继续已审核的开发任务。直接执行最近检查点中的下一项；保留已有改动。只读取修改该项所需的文件，然后在本轮用工具实际修改代码并做针对性验证。已完成的项目指令、工作树和差异检查无需从头重复，除非发现它们已变化。不要以新的排查清单或准备下轮编码作为本轮结束理由。一个子项有阻塞时先做其他可执行项；只有没有任何可执行项时，才报告明确阻塞并发出 development_blocked。提交 development_complete 时，先检查 Git diff 和状态，并在 changes 中逐项列出本次所有新增、修改和删除文件的准确工作区相对路径及改动摘要。该清单用于后续发布，必须非空且覆盖本次任务的全部实际改动文件。"

const developmentRevisionPrompt = "根据刚收到的审核意见继续开发。以用户原话为准，审核意见中明确变更的要求优先于旧方案。立即修改并验证，完成后发出 development_complete，返回结果审核。"

func developmentPrompt(task domain.Task, message string) string {
	return buildDevelopmentPrompt(task, message, false)
}

func buildDevelopmentPrompt(task domain.Task, message string, reuseChildContext bool) string {
	plan, _ := task.Result["approvedPlan"].(string)
	if strings.TrimSpace(plan) == "" {
		plan = "No approved plan is stored in the workbench. Recover the approved scope from this session."
	}
	var state strings.Builder
	if message == developmentContinuationPrompt && task.CodexThreadID != "" {
		state.WriteString("Resume the same approved scope and latest revisions in this conversation.\n")
	} else {
		state.WriteString(splitScope(task))
		if !reuseChildContext {
			state.WriteString("\n" + initialPlanContext(task.Description, task.ImplementationApproach))
		}
		fmt.Fprintf(&state, "\nApproved plan:\n%s", plan)
	}
	if repair, ok := task.Result["deploymentRepairInstructions"].(string); ok && repair != "" && repair != message {
		fmt.Fprintf(&state, "\nCurrent development scope is limited to repairing the failed deployment. Follow the user's approved repair instructions:\n%s\n", repair)
	}
	if revision, ok := task.Result["developmentRevision"].(string); ok && revision != "" {
		fmt.Fprintf(&state, "\nLatest requested revision (takes precedence over conflicting parts of the plan):\n%s", revision)
	}
	if task.Result["postCompletionRevision"] == true {
		state.WriteString("\nThis change reopens a completed task. Set apiChange in the development_complete event to true if this change requires API documentation updates.\n")
	}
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

func applyCompletedRevision(result map[string]any, revisedPlan string) {
	revision, _ := result["developmentRevision"].(string)
	if strings.TrimSpace(revision) == "" {
		return
	}
	plan := strings.TrimSpace(revisedPlan)
	if plan == "" {
		previousPlan, _ := result["approvedPlan"].(string)
		if previousPlan == "" {
			previousPlan, _ = result["summary"].(string)
		}
		// Older Codex responses can finish without a consolidated plan.
		// Preserve the accepted amendment and make its precedence explicit.
		plan = strings.TrimSpace(previousPlan + "\n\n## 最新审核修订\n\n以下要求优先于上文对应条款。\n\n" + revision)
	}
	result["approvedPlan"] = plan
	delete(result, "developmentRevision")
}

type developmentRun struct {
	mu        sync.Mutex
	remaining int
	idleTurns int
	snapshots map[string]struct{}
}

func (h *conversationHub) developmentRun(taskID string) *developmentRun {
	h.mu.Lock()
	defer h.mu.Unlock()
	return &h.state(taskID).development
}

// The caller holds the run lock while starting or advancing a development run.
func (r *developmentRun) start(snapshot string) {
	r.remaining = maxDevelopmentContinuations
	r.idleTurns = 0
	r.snapshots = make(map[string]struct{})
	if snapshot != "" {
		r.snapshots[snapshot] = struct{}{}
	}
}

func (r *developmentRun) takeContinuation(snapshot string) (attempt int, progressed bool) {
	if r.remaining <= 0 {
		return 0, false
	}
	if _, seen := r.snapshots[snapshot]; snapshot != "" && !seen && len(r.snapshots) > 0 {
		progressed = true
		r.idleTurns = 0
		r.remaining = maxDevelopmentContinuations
	} else {
		r.idleTurns++
	}
	if snapshot != "" && r.snapshots != nil {
		r.snapshots[snapshot] = struct{}{}
	}
	if r.idleTurns >= maxDevelopmentIdleTurns {
		r.remaining = 0
		return 0, false
	}
	r.remaining--
	return maxDevelopmentContinuations - r.remaining, progressed
}

func (w *Workflow) beginDevelopmentRevision(ctx context.Context, task domain.Task, run *developmentRun, summary string) {
	result := developmentRevisionResult(task, summary)
	if err := w.repo.SetPhaseAndResult(ctx, task.ID, "development", "running", result); err != nil {
		log.Printf("reopen development task_id=%s err=%v", task.ID, err)
		w.persistenceFailure(ctx, task.ID)
		return
	}
	task.Result = result
	if task.Phase == "done" {
		w.publishReleaseRefresh(task.ID)
	}
	snapshot := w.developmentSnapshot(task.ID)
	_ = w.repo.AppendEvent(ctx, task.ID, "system", "收到明确修改意见，重新进入开发")
	if err := codex.Send(task.CodexThreadID, developmentPrompt(task, developmentRevisionPrompt), w.callbacks(task.ID)); err != nil {
		run.remaining = 0
		log.Printf("start development revision task_id=%s err=%v", task.ID, err)
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = w.repo.SetStatus(saveCtx, task.ID, "codex_error")
		_ = w.repo.AppendEvent(saveCtx, task.ID, "error", "无法启动整改开发，可发送消息继续")
		return
	}
	run.start(snapshot)
}

func completedRevisionRequest(task domain.Task, turn codex.TurnResult) string {
	if task.Phase != "done" || !canDiscussRelease(task) || turn.Status != "completed" || turn.Error != "" {
		return ""
	}
	event, ok := parseWorkflowEvent(turn.Text)
	if !ok || event.Type != "development_revision_requested" {
		return ""
	}
	return strings.TrimSpace(event.Summary)
}

func developmentRevisionResult(task domain.Task, summary string) map[string]any {
	result := copyMap(task.Result)
	result["developmentRevision"] = summary
	delete(result, "developmentCheckpoint")
	if task.Phase == "done" {
		archiveReleaseRound(result)
		for _, key := range []string{
			"deploymentRepairPendingReview", "deploymentRepairReviewSkipped", "deploymentRepairInstructions", "deploymentRepairServices",
			"deploymentApproved", "deploymentArgs", "releaseStatus", "releaseGitRepositories", "releaseConflict",
			"releaseBuildComplete", "talkinTestRolloutComplete", "releaseChanges", "report", "fixSummary", "reviewSummary",
			"changes", "checks", "risks", "skippedPhases", "skippedReleaseConflict",
		} {
			delete(result, key)
		}
		result["releaseSteps"] = initialReleaseSteps()
		result["apiChange"] = false
		result["postCompletionRevision"] = true
	}
	return result
}

func (w *Workflow) continueDevelopment(ctx context.Context, task domain.Task, run *developmentRun) {
	var snapshot string
	if run.remaining > 0 {
		snapshot = w.developmentSnapshot(task.ID)
	}
	attempt, progressed := run.takeContinuation(snapshot)
	if attempt == 0 {
		_ = w.repo.SetStatus(ctx, task.ID, "waiting_user")
		message := "开发尚未完成，已达到自动续跑上限，可发送消息继续"
		if run.idleTurns >= maxDevelopmentIdleTurns {
			message = "连续两轮未检测到新的工作区改动，已停止自动续跑"
		}
		_ = w.repo.AppendEvent(ctx, task.ID, "system", message)
		return
	}
	message := fmt.Sprintf("开发尚未完成，Codex 自动续跑（%d/%d）", attempt, maxDevelopmentContinuations)
	if progressed {
		message += "，检测到新的工作区改动"
	} else {
		message += "，本轮未检测到新的工作区改动"
	}
	_ = w.repo.AppendEvent(ctx, task.ID, "system", message)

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
