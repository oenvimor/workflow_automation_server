package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

func (w *Workflow) controlPhase(ctx context.Context, id string, action domain.ApprovalAction, options codex.TurnOptions) error {
	run := w.conversationStreams.developmentRun(id)
	run.mu.Lock()
	defer run.mu.Unlock()
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if err := w.ensureSessionAvailable(ctx, task); err != nil {
		return err
	}
	if action.ExpectedPhase != task.Phase || task.ArchivedAt != nil || task.Status == "archived" ||
		task.Status == "running" || task.Status == "persistence_error" || codex.IsActive(task.CodexThreadID) {
		return errors.New("当前阶段正在执行或已变化，请刷新后再操作")
	}
	if action.Action == "retry_phase" {
		if task.Status == "ready" {
			ctx = withTrigger(ctx, "user", "stage_control", "stage_start")
		} else {
			ctx = withTrigger(ctx, "user", "retry", "retry_phase")
		}
		return w.retryPhase(ctx, task, options, run)
	}

	if split := taskSplit(task); split.State != "" && split.State != "releasing" {
		return errors.New("需求拆分模式须完成当前子需求的开发和审核，不能跳过阶段")
	}
	result := copyMap(task.Result)
	skipped := releaseValue[[]string](result["skippedPhases"])
	phase := task.Phase
	next := ""
	status := "waiting_user"
	approval := task.Approval
	switch phase {
	case "plan", "plan_review":
		phase, next, status = "plan", "development", "ready"
		w.conversationStreams.clearPlanTurn(id)
	case "development":
		next = "dev_review"
		delete(result, "developmentCheckpoint")
	case "dev_review":
		next, status = "code_review", "ready"
		if result["deploymentRepairPendingReview"] == true {
			next, status = "release", "ready"
			result = deploymentRepairReleaseResult(result)
		}
	case "code_review":
		next = "risk_review"
		delete(result, "reviewSummary")
		delete(result, "checks")
		delete(result, "risks")
	case "risk_review":
		next, status = "release", "ready"
	case "release":
		steps := releaseStepsFrom(result["releaseSteps"])
		if task.Status == "ready" || task.Status == "stage_failed" {
			steps = initialReleaseSteps()
		}
		preserveSkippedReleaseConflict(result)
		for _, step := range steps {
			if step["status"] == "success" || step["status"] == "skipped" {
				continue
			}
			finishReleaseActivity(step, "skipped")
			step["status"], step["error"] = "skipped", ""
			step["skipReason"] = "用户跳过发布阶段"
			step["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
		}
		result["skippedPhases"] = append(skipped, phase)
		return w.completeRelease(ctx, task, result, steps)
	default:
		return errors.New("当前阶段无法跳过")
	}
	run.remaining = 0
	result["skippedPhases"] = append(skipped, phase)
	if phase == "plan" && approval != nil {
		if err := w.repo.CompleteApproval(ctx, approval.ID, id, "skipped", action.Comment, next, status, result); err != nil {
			return err
		}
	} else if err := w.repo.SetPhaseAndResult(ctx, id, next, status, result); err != nil {
		return err
	}
	eventErr := w.repo.AppendEvent(ctx, id, "system", "用户已跳过阶段："+action.Comment)
	if status == "ready" {
		task.Phase, task.Status, task.Result = next, status, result
		return errors.Join(eventErr, w.retryPhase(withTrigger(ctx, "user", "stage_control", "skip_then_start"), task, options, run))
	}
	return eventErr
}

func (w *Workflow) retryPhase(ctx context.Context, task domain.Task, options codex.TurnOptions, run *developmentRun) error {
	if task.Status != "ready" && task.Status != "codex_error" && task.Status != "needs_review" && task.Status != "paused" && task.Status != "stage_failed" {
		return errors.New("当前阶段没有等待启动或重试的操作")
	}
	if task.Phase == "release" {
		if err := w.beginRelease(ctx, task, copyMap(task.Result)); err != nil {
			latest, loadErr := w.repo.GetTask(ctx, task.ID)
			if loadErr == nil && latest.Status == task.Status {
				_ = w.repo.SetStatus(ctx, task.ID, "stage_failed")
			}
			return err
		}
		return nil
	}
	return w.startCodexPhase(ctx, task, options, run)
}

func (w *Workflow) startCodexPhase(ctx context.Context, task domain.Task, options codex.TurnOptions, run *developmentRun) error {
	phase := task.Phase
	request := "继续处理当前阶段。结合会话中此前的指令和已完成的工作。"
	// 同一会话自动推进子需求时已有完整原文。重试或新会话仍补齐上下文。
	reuseChildContext := task.CodexThreadID != "" && taskSplit(task).State == "executing" && (task.Status == "ready" || task.Status == "running")
	if !reuseChildContext && phase != "development" {
		request += "\n" + initialPlanContext(task.Description, task.ImplementationApproach)
	}
	switch phase {
	case "plan", "development", "dev_review", "code_review", "risk_review":
	default:
		return errors.New("当前阶段无法重试")
	}
	if err := w.ensureStageSession(ctx, &task); err != nil {
		return errors.Join(err, w.repo.SetStatus(context.WithoutCancel(ctx), task.ID, "codex_error"))
	}
	if task.Status != "running" {
		if err := w.repo.SetStatus(ctx, task.ID, "running"); err != nil {
			return err
		}
	}
	if phase == "plan" {
		w.conversationStreams.markPlanTurn(task.ID)
	}
	if phase == "development" {
		request = "用户已确认启动开发，按已审核方案实现。"
	}
	if phase == "code_review" {
		if taskSplit(task).State == "overall_review" {
			request = overallReviewScope(task) + "\n" + request
		} else {
			request = "请审查本任务当前代码差异。\n" + request
		}
	}
	if phase == "plan" {
		directory := os.Getenv("WORKFLOW_IMAGE_DIR")
		if filepath.IsAbs(directory) {
			for _, name := range releaseValue[[]string](task.Result["initialImageNames"]) {
				if strings.HasPrefix(name, "workbench-image-") && filepath.Base(name) == name {
					options.ImagePaths = append(options.ImagePaths, filepath.Join(directory, name))
				}
			}
		}
		if revision, _ := task.Result["pendingPlanRevision"].(string); revision != "" {
			request = "请根据以下审核意见调整方案：\n" + revision + "\n\n" + request
		}
	}
	prompt := workflowPrompt(phase, splitScope(task)+request)
	if phase == "plan" {
		prompt = taskPlanPrompt(task, request)
	}
	snapshot := ""
	autoContinue := phase == "development"
	if autoContinue {
		prompt = buildDevelopmentPrompt(task, request, reuseChildContext)
		var fixes []string
		for _, risk := range risksFrom(task.Result) {
			if risk.Status == "fixing" {
				fixes = append(fixes, fmt.Sprintf("风险 %s：%s\n位置：%s\n影响：%s\n整改要求：%s",
					risk.ID, risk.Title, risk.Location, risk.Impact, risk.Comment))
			}
		}
		if len(fixes) != 0 {
			prompt = workflowPrompt("fix", splitScope(task)+"重试本轮风险整改：\n"+strings.Join(fixes, "\n\n"))
			autoContinue = false
		} else {
			snapshot = w.developmentSnapshot(task.ID)
		}
	}
	if err := codex.SendWithOptions(task.CodexThreadID, prompt, w.call(ctx, task, "user", "approval", "phase_approved"), options); err != nil {
		if phase == "plan" {
			w.conversationStreams.clearPlanTurn(task.ID)
		}
		return errors.Join(err, w.repo.SetStatus(context.WithoutCancel(ctx), task.ID, "codex_error"))
	}
	if autoContinue {
		run.start(snapshot)
	}
	return nil
}

func (w *Workflow) ensureStageSession(ctx context.Context, task *domain.Task) error {
	if task.CodexThreadID != "" {
		return nil
	}
	thread, err := codex.Start(task.RepositoryPath, w.callbacks(task.ID))
	if err != nil {
		return err
	}
	if err := w.repo.SetSession(ctx, task.ID, thread); err != nil {
		codex.CloseThread(thread)
		return err
	}
	task.CodexThreadID = thread
	return nil
}

// Leave any partially resolved Git worktree in place for the user.
func preserveSkippedReleaseConflict(result map[string]any) {
	if conflict := result["releaseConflict"]; conflict != nil {
		result["skippedReleaseConflict"] = conflict
		delete(result, "releaseConflict")
	}
}

func (w *Workflow) startWaitingReleaseStep(ctx context.Context, task domain.Task, expectedID string) error {
	if task.Status != "waiting_user" {
		return errors.New("当前没有等待执行的发布步骤")
	}
	result := copyMap(task.Result)
	steps := releaseStepsFrom(result["releaseSteps"])
	for index, step := range steps {
		if step["status"] == "success" || step["status"] == "skipped" {
			continue
		}
		if step["id"] != expectedID || step["status"] != "waiting_input" || isDeploymentStep(step) {
			break
		}
		if index == 0 {
			return w.startApifoxRelease(ctx, task, result, steps)
		}
		step["executionRequested"] = true
		step["status"], step["activity"] = "pending", ""
		result["releaseSteps"] = steps
		return w.beginGitRelease(ctx, task, result)
	}
	return errors.New("当前发布步骤已变化，请刷新后再执行")
}
