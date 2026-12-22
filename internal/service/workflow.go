package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/diagnostics"
	"workflow-automation/internal/domain"
)

type Workflow struct {
	usage               *diagnostics.Queue
	repo                data.WorkflowStore
	conversationStreams *conversationHub
}

type PersistenceError struct {
	Err error
}

func (e *PersistenceError) Error() string { return "MySQL persistence failed: " + e.Err.Error() }
func (e *PersistenceError) Unwrap() error { return e.Err }

func New(repo data.WorkflowStore) *Workflow {
	w := &Workflow{
		repo:                repo,
		conversationStreams: newConversationHub(),
	}
	if store, ok := repo.(diagnostics.Store); ok {
		w.usage = diagnostics.NewQueue(store, func(id string) { w.conversationStreams.publish(id, ConversationUpdate{Type: "usage_changed"}) })
	}
	return w
}

// RecoverPausedTasks runs at startup, before accepting new task requests.
func (w *Workflow) RecoverPausedTasks(ctx context.Context) error {
	tasks, err := w.repo.ListTasks(ctx)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if store, ok := w.repo.(data.SessionLockStore); !ok {
		} else if lock, exists, lockErr := store.GetSessionLock(ctx, task.ID, time.Now().UTC()); lockErr != nil {
			return lockErr
		} else if exists && lock.Environment == workbenchEnvironment() {
			continue
		}
		if task.Result["sqlMigrationInProgress"] != nil && task.ArchivedAt == nil &&
			!codex.IsActive(task.CodexThreadID) {
			result := copyMap(task.Result)
			delete(result, "sqlMigrationInProgress")
			if err := w.repo.SetPhaseAndResult(ctx, task.ID, task.Phase, "waiting_user", result); err != nil {
				return err
			}
			_ = w.repo.AppendEvent(ctx, task.ID, "system", "工作台重启中断 SQL 迁移，请查看已有执行结果后重新确认")
			continue
		}
		if task.Phase == "release" && task.Status == "running" && task.ArchivedAt == nil &&
			task.Result["releaseConflict"] != nil && !codex.IsActive(task.CodexThreadID) {
			w.waitForReleaseConflict(ctx, task, "服务重启中断了冲突处理，可重试自动解决冲突")
			continue
		}
		if task.Status == "paused" && apifoxReleaseInProgress(task) && !codex.IsActive(task.CodexThreadID) {
			if err := w.failApifoxRelease(ctx, task, "Codex 会话已终止，Apifox 文档更新中断"); err != nil {
				return err
			}
			continue
		}
		if task.Phase == "release" && task.Status == "release_failed" && task.ArchivedAt == nil {
			steps := releaseStepsFrom(task.Result["releaseSteps"])
			if completedTalkinRolloutWithLegacyBackfillFailure(task, steps) {
				result := copyMap(task.Result)
				step := steps[2]
				step["status"], step["activity"], step["error"] = "success", "构建与部署完成", ""
				step["oneOffNotice"] = "本次回填曾返回错误，部署已完成，回填结果由用户验证"
				finishReleaseActivity(step, "success")
				appendDeploymentMilestone(step, step["oneOffNotice"].(string))
				if err := w.completeRelease(ctx, task, result, steps); err != nil {
					return err
				}
				continue
			}
			for index, step := range steps {
				if step["id"] != "deploy" || step["status"] != "failed" ||
					step["error"] != "缺少本机部署配置：WORKFLOW_RELEASE_DEPLOY_CMD" || step["executionRequested"] == true {
					continue
				}
				if err := w.waitForDeployment(ctx, task.ID, copyMap(task.Result), steps, index); err != nil {
					return err
				}
				break
			}
		}
		if task.Phase == "release" && task.Status == "running" && task.ArchivedAt == nil {
			result := copyMap(task.Result)
			steps := releaseStepsFrom(result["releaseSteps"])
			for _, step := range steps {
				if step["status"] != "running" && !(step["status"] == "pending" && step["executionRequested"] == true) {
					continue
				}
				finishReleaseActivity(step, "failed")
				step["status"], step["error"] = "failed", "工作台重启中断执行，请检查当前进度后重试"
				step["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
				result["releaseSteps"], result["releaseStatus"] = steps, "failed"
				delete(result, "deploymentApproved")
				if err := w.repo.SetPhaseAndResult(ctx, task.ID, "release", "release_failed", result); err != nil {
					return err
				}
				break
			}
			continue
		}
		if task.Status != "running" || task.Phase == "release" || task.Phase == "done" || codex.IsActive(task.CodexThreadID) {
			continue
		}
		if err := w.repo.SetStatus(ctx, task.ID, "paused"); err != nil {
			return err
		}
		if err := w.repo.AppendEvent(ctx, task.ID, "system", "服务重启后 Codex 未继续执行，任务已暂停，可发送消息继续"); err != nil {
			return err
		}
	}
	return nil
}

func (w *Workflow) Health(ctx context.Context) error {
	return w.repo.Ping(ctx)
}

func (w *Workflow) Status(ctx context.Context) (domain.SystemStatus, error) {
	session, tools := codex.CheckConnections(ctx, "mysql_tool", "apifox_tool")
	state := func(available bool) string {
		if available {
			return "available"
		}
		return "unavailable"
	}
	return domain.SystemStatus{
		Connections: domain.ConnectionStatus{
			Apifox: state(tools["apifox_tool"]),
			Codex:  state(session),
			MySQL:  state(tools["mysql_tool"]),
		},
	}, nil
}

func (w *Workflow) Create(ctx context.Context, id, path, requirement, implementationApproach, requirementID string, options codex.TurnOptions, splitMode bool) (domain.Task, error) {
	return w.CreateWithStartup(ctx, id, path, requirement, implementationApproach, requirementID, options, splitMode, false)
}

func (w *Workflow) CreateWithStartup(ctx context.Context, id, path, requirement, implementationApproach, requirementID string, options codex.TurnOptions, splitMode, early bool) (domain.Task, error) {
	var requirementTitle string
	if requirementID != "" {
		item, err := w.repo.GetRequirement(ctx, requirementID)
		switch {
		case errors.Is(err, domain.ErrRequirementNotFound):
			return domain.Task{}, err
		case err != nil:
			return domain.Task{}, &PersistenceError{Err: err}
		case item.TaskID != "" && !item.TaskArchived:
			return domain.Task{}, &domain.RequirementConverted{TaskID: item.TaskID}
		}
		requirementTitle = item.Title
	}
	log.Printf("task create: stage=validate repository_path=%q", path)
	path = strings.TrimSpace(path)
	requirement = strings.TrimSpace(requirement)
	implementationApproach = strings.TrimSpace(implementationApproach)
	if path == "" || requirement == "" {
		log.Printf("task create: stage=validate failed reason=required_input_missing")
		return domain.Task{}, errors.New("仓库路径和需求均为必填项")
	}
	info, err := os.Stat(path)
	if err != nil {
		log.Printf("task create: stage=validate failed repository_path=%q err=%v", path, err)
		return domain.Task{}, errors.New("仓库路径不可访问或不是目录")
	}
	if !info.IsDir() {
		log.Printf("task create: stage=validate failed repository_path=%q reason=not_a_directory", path)
		return domain.Task{}, errors.New("仓库路径不可访问或不是目录")
	}
	log.Printf("task create: stage=validate complete repository_path=%q", path)
	var bases map[string]string
	if splitMode {
		bases = splitStartHeads(ctx, path)
	}
	title := fallbackTaskTitle(requirement)
	if requirementTitle != "" {
		title = requirementTitle
	}
	now := time.Now().UTC()
	result := map[string]any{"summary": "", "apiChange": false, "approvedPlan": "", "changes": []any{}, "checks": []any{}, "risks": []any{}, "releaseSteps": initialReleaseSteps(), "report": nil}
	if requirementID == "" {
		result["pendingTaskTitle"] = true
	}
	if splitMode {
		result[splitKey] = splitWorkflow{State: "planning", StartHeads: bases, Items: []splitItem{}}
	}
	if len(options.ImagePaths) > 0 {
		names := make([]string, 0, len(options.ImagePaths))
		for _, path := range options.ImagePaths {
			names = append(names, filepath.Base(path))
		}
		result["initialImageNames"] = names
	}
	task := domain.Task{
		ID:                     id,
		Title:                  title,
		RepositoryPath:         path,
		Description:            requirement,
		ImplementationApproach: implementationApproach,
		Phase:                  "plan",
		Status:                 "running",
		Result:                 result,
		Events:                 []domain.Event{},
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	// Persist the task before starting Codex so startup failures remain visible in the task list.
	log.Printf("task create: task_id=%s stage=persist_task started", task.ID)
	if err := w.persistTask(ctx, requirementID, task); err != nil {
		if isRequirementConflict(err) {
			return domain.Task{}, err
		}
		log.Printf("task create: task_id=%s stage=persist_task failed err=%v", task.ID, err)
		return domain.Task{}, &PersistenceError{
			Err: err,
		}
	}
	log.Printf("task create: task_id=%s stage=persist_task complete", task.ID)
	if early {
		go func() {
			_, _ = w.startCreatedTask(ctx, task, options)
			w.conversationStreams.publish(task.ID, ConversationUpdate{Type: "task_updated"})
		}()
		return task, nil
	}
	return w.startCreatedTask(ctx, task, options)
}

func (w *Workflow) startCreatedTask(ctx context.Context, task domain.Task, options codex.TurnOptions) (domain.Task, error) {
	if options.Model == "" {
		options.Model = "gpt-6.2-sol"
		if options.ReasoningEffort == "" {
			options.ReasoningEffort = "medium"
		}
	}
	path, requirement, implementationApproach := task.RepositoryPath, task.Description, task.ImplementationApproach
	// 已落库任务的启动不依赖浏览器连接。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	log.Printf("task create: task_id=%s stage=start_codex started repository_path=%q", task.ID, path)
	thread, err := codex.Start(path, w.callbacks(task.ID))
	if err != nil {
		log.Printf("task create: task_id=%s stage=start_codex failed err=%v", task.ID, err)
		if updateErr := w.repo.AppendEvent(ctx, task.ID, "error", "Codex 会话启动失败："+err.Error()); updateErr != nil {
			log.Printf("task create: task_id=%s stage=record_codex_start_error failed err=%v", task.ID, updateErr)
		}
		if updateErr := w.repo.SetStatus(ctx, task.ID, "codex_error"); updateErr != nil {
			log.Printf("task create: task_id=%s stage=mark_codex_error failed err=%v", task.ID, updateErr)
		}
	} else {
		log.Printf("task create: task_id=%s stage=start_codex complete thread_id=%s", task.ID, thread)
		task.CodexThreadID = thread
		log.Printf("task create: task_id=%s stage=persist_codex_thread started thread_id=%s", task.ID, thread)
		if err = w.repo.SetSession(ctx, task.ID, thread); err != nil {
			log.Printf("task create: task_id=%s stage=persist_codex_thread failed err=%v", task.ID, err)
			codex.CloseThread(thread)
			if updateErr := w.repo.SetStatus(ctx, task.ID, "persistence_error"); updateErr != nil {
				log.Printf("task create: task_id=%s stage=mark_persistence_error failed err=%v", task.ID, updateErr)
			}
			if updateErr := w.repo.AppendEvent(ctx, task.ID, "error", "会话 ID 未能写入 MySQL"); updateErr != nil {
				log.Printf("task create: task_id=%s stage=record_persistence_error failed err=%v", task.ID, updateErr)
			}
		} else {
			log.Printf("task create: task_id=%s stage=persist_codex_thread complete", task.ID)
			log.Printf("task create: task_id=%s stage=send_initial_prompt started thread_id=%s", task.ID, thread)
			w.conversationStreams.markPlanTurn(task.ID)
			prompt := taskPlanPrompt(task, initialPlanContext(requirement, implementationApproach))
			prompt = strings.Replace(prompt, userRequestHeader, "\n"+firstPlanQuestionInstruction+userRequestHeader, 1)
			if err = codex.SendWithOptions(thread, prompt, w.call(ctx, task, "user", "user_request", "task_created"), options); err != nil {
				w.conversationStreams.clearPlanTurn(task.ID)
				log.Printf("task create: task_id=%s stage=send_initial_prompt failed err=%v", task.ID, err)
				if updateErr := w.repo.SetStatus(ctx, task.ID, "codex_error"); updateErr != nil {
					log.Printf("task create: task_id=%s stage=mark_codex_error failed err=%v", task.ID, updateErr)
				}
				if updateErr := w.repo.AppendEvent(ctx, task.ID, "error", "Codex 首轮指令提交失败"); updateErr != nil {
					log.Printf("task create: task_id=%s stage=record_initial_prompt_error failed err=%v", task.ID, updateErr)
				}
			} else {
				log.Printf("task create: task_id=%s stage=send_initial_prompt complete", task.ID)
				_ = w.repo.AppendEvent(ctx, task.ID, "codex", "Codex 已开始分析需求")
			}
		}
	}
	createdTask, err := w.repo.GetTask(ctx, task.ID)
	if err != nil {
		log.Printf("task create: task_id=%s stage=load_created_task failed err=%v", task.ID, err)
		return task, err
	}
	log.Printf("task create: task_id=%s stage=complete status=%s", task.ID, createdTask.Status)
	return withExecutionState(createdTask), nil
}

func (w *Workflow) persistTask(ctx context.Context, requirementID string, task domain.Task) error {
	if requirementID != "" {
		return w.repo.CreateTaskForRequirement(ctx, requirementID, task)
	}
	return w.repo.CreateTask(ctx, task)
}

func fallbackTaskTitle(requirement string) string {
	title := strings.Join(strings.Fields(requirement), " ")
	for _, line := range strings.Split(requirement, "\n") {
		line = strings.Trim(strings.Join(strings.Fields(line), " "), " |#*->")
		heading := strings.TrimRight(line, " ：:")
		if strings.Trim(line, "-:| ") == "" || heading == "需求" || heading == "背景" {
			continue
		}
		title = line
		break
	}
	runes := []rune(title)
	if len(runes) > 30 {
		return string(runes[:29]) + "…"
	}
	return title
}

func proposedTaskTitle(result map[string]any, title string) string {
	if result["pendingTaskTitle"] != true {
		return ""
	}
	title = strings.TrimSpace(title)
	if title == "" || title == "新开发任务" || strings.ContainsAny(title, "\r\n\x00") || len([]rune(title)) > 80 {
		return ""
	}
	return title
}

func initialPlanContext(requirement, approach string) string {
	message := "需求：\n" + requirement
	if approach = strings.TrimSpace(approach); approach != "" {
		message += "\n\n用户期望的实现方式：\n" + approach
	}
	return message
}

func initialReleaseSteps() []map[string]any {
	ids := []string{"update_apifox", "git", "deploy"}
	names := []string{"更新 Apifox 文档", "Git 命令执行", "构建与部署"}
	out := make([]map[string]any, 0, len(ids))
	for i, id := range ids {
		out = append(out, map[string]any{"id": id, "name": names[i], "status": "pending", "startedAt": nil, "finishedAt": nil, "error": ""})
	}
	return out
}

func (w *Workflow) Stop(ctx context.Context, id string) error {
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
	if task.Phase == "development" && run.remaining > 0 && !codex.IsActive(task.CodexThreadID) {
		run.remaining = 0
		return w.repo.SetStatus(ctx, id, "paused")
	}
	run.remaining = 0
	return codex.Cancel(task.CodexThreadID)
}

func (w *Workflow) ReleaseSessionLock(ctx context.Context, id string) error {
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
	if task.CodexThreadID != "" && codex.IsActive(task.CodexThreadID) {
		return errors.New("Codex 正在执行，暂时不能释放会话写入锁")
	}
	if task.CodexThreadID != "" {
		if err := codex.ReleaseThread(task.CodexThreadID); err != nil {
			return err
		}
	}
	if apifoxReleaseInProgress(task) {
		if err := w.failApifoxRelease(ctx, task, "Codex 会话已关闭，Apifox 文档更新中断"); err != nil {
			return err
		}
	}
	w.conversationStreams.closeSubscribers(id)
	return w.releaseConversationSession(ctx, id)
}

func (w *Workflow) Conversation(ctx context.Context, id string) ([]codex.Message, error) {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.CodexThreadID == "" {
		return []codex.Message{}, nil
	}
	messages, err := codex.Read(ctx, task.CodexThreadID)
	if err != nil {
		return nil, err
	}
	for i, message := range messages {
		if message.Role == "user" && (strings.HasSuffix(message.Text, userRequestHeader+developmentContinuationPrompt) || strings.HasSuffix(message.Text, userRequestHeader+legacyDevelopmentContinuationPrompt)) {
			messages[i].Role = "system"
			messages[i].Text = "工作台自动续跑开发"
		}
	}
	return messages, nil
}
func (w *Workflow) List(ctx context.Context) ([]domain.Task, error) {
	tasks, err := w.repo.ListTasks(ctx)
	for i := range tasks {
		tasks[i] = withExecutionState(tasks[i])
		if occupancyErr := w.applySessionOccupancy(ctx, &tasks[i]); occupancyErr != nil && err == nil {
			err = occupancyErr
		}
	}
	return tasks, err
}
func (w *Workflow) Get(ctx context.Context, id string) (domain.Task, error) {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return domain.Task{}, err
	}
	task.DeploymentFailure = deploymentFailure(task)
	if (task.Phase == "release" || task.Phase == "done") && task.Result["deploymentLogID"] == nil {
		steps := releaseStepsFrom(task.Result["releaseSteps"])
		for _, step := range steps {
			output, _ := step["output"].(string)
			if isDeploymentStep(step) && output != "" && step["outputMilestones"] == nil {
				recordDeploymentMilestones(step, output)
				task.Result["releaseSteps"] = steps
			}
		}
	}
	if task.Result["sqlMigrationApplied"] != nil && (task.Phase == "dev_review" || task.Phase == "risk_review") &&
		verifySQLMigration(task.RepositoryPath, task.Result) != nil {
		delete(task.Result, "sqlMigrationApplied")
	}
	task = withExecutionState(task)
	if err := w.applySessionOccupancy(ctx, &task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

func (w *Workflow) advanceAcceptedDevelopment(ctx context.Context, task domain.Task, options codex.TurnOptions, run *developmentRun) error {
	result := copyMap(task.Result)
	result["developmentReviewResult"] = map[string]any{
		"developmentSummary": result["developmentSummary"],
		"developmentReport":  result["developmentReport"],
		"changes":            result["changes"],
	}
	if result["deploymentRepairPendingReview"] == true {
		return w.beginRelease(ctx, task, deploymentRepairReleaseResult(result))
	}
	if err := w.repo.SetPhaseAndResult(ctx, task.ID, "code_review", "running", result); err != nil {
		return err
	}
	task.Phase, task.Status, task.Result = "code_review", "running", result
	return w.startCodexPhase(ctx, task, options, run)
}

func withExecutionState(task domain.Task) domain.Task {
	task.CodexActive = codex.IsActive(task.CodexThreadID)
	return normalizeExecutionState(task)
}

func canDiscussRelease(task domain.Task) bool {
	return task.ArchivedAt == nil &&
		((task.Phase == "release" && (task.Status == "waiting_user" || task.Status == "release_failed")) ||
			(task.Phase == "done" && task.Status == "completed"))
}

func normalizeExecutionState(task domain.Task) domain.Task {
	if task.CodexActive && !canDiscussRelease(task) && task.Status != "archived" && task.ArchivedAt == nil && task.Status != "persistence_error" && task.Approval == nil && task.Status != "waiting_approval" {
		task.Status = "running"
	}
	return task
}

// SubscribeConversation streams assistant output for a task without polling Codex.
func (w *Workflow) SubscribeConversation(ctx context.Context, id string) ([]ConversationUpdate, <-chan ConversationUpdate, func(), error) {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := w.acquireConversationSession(ctx, id); err != nil {
		return nil, nil, nil, err
	}
	replay, updates, cancel := w.conversationStreams.subscribe(id)
	if len(replay) > 0 {
		replay[0].Completed = !codex.IsActive(task.CodexThreadID)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			if w.conversationStreams.subscriberCount(id) == 0 {
				releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer releaseCancel()
				_ = w.releaseConversationSession(releaseCtx, id)
			}
		})
	}
	return replay, updates, release, nil
}

// SetArchived changes the workbench status without signaling Codex or interrupting its process.
func (w *Workflow) SetArchived(ctx context.Context, id string, archived bool, groupID string) error {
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
	if groupID == "" {
		groupID = domain.DefaultArchiveGroupID
	}
	if err := w.repo.SetArchived(ctx, id, archived, groupID); err != nil {
		return err
	}
	if archived {
		run.remaining = 0
	}
	return nil
}

func (w *Workflow) MoveArchivedTasks(ctx context.Context, ids []string, groupID string) error {
	if groupID == "" {
		groupID = domain.DefaultArchiveGroupID
	}
	return w.repo.MoveArchivedTasks(ctx, ids, groupID)
}

func (w *Workflow) Send(ctx context.Context, id, message string, options codex.TurnOptions) error {
	message = strings.TrimSpace(message)
	if message == "" && len(options.ImagePaths) == 0 && len(options.Documents) == 0 {
		return errors.New("请输入指令或添加附件")
	}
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
	if task.Status == "archived" {
		return errors.New("任务已归档，请先恢复后再发送指令")
	}
	if task.CodexThreadID != "" && codex.IsActive(task.CodexThreadID) {
		return codex.SteerActive(task.CodexThreadID, message, options)
	}
	if task.Result["sqlMigrationInProgress"] != nil {
		return errors.New("Codex 正在执行测试库 SQL 迁移，请等待本轮结束")
	}
	phase := task.Phase
	inPlan := phase == "plan" || phase == "plan_review"
	if options.Mode != "" && options.Mode != "plan" && options.Mode != "default" {
		return errors.New("工作模式仅支持 Plan 或默认问答")
	}
	inDevelopmentDiscussion := phase == "development" || phase == "dev_review"
	if options.Mode == "plan" && !inPlan && !inDevelopmentDiscussion {
		return errors.New("Plan 模式只可在方案讨论、开发和开发结果审核阶段使用")
	}
	if inPlan && options.Mode == "default" {
		phase = planQAPhase
	} else if inDevelopmentDiscussion && options.Mode == "plan" {
		phase = developmentPlanPhase
	}
	waitingApproval := task.Status == "waiting_approval" || task.Approval != nil
	if waitingApproval && phase != planQAPhase {
		return errors.New("任务等待方案审核，普通指令不能解除审批门禁")
	}
	if task.Status == "persistence_error" {
		return errors.New("任务状态未能可靠保存；请先恢复 MySQL 并重新加载任务")
	}
	if task.CodexThreadID == "" {
		return errors.New("任务没有可继续的 Codex 会话")
	}
	if phase == "release" || phase == "done" {
		if !canDiscussRelease(task) || codex.IsActive(task.CodexThreadID) {
			return errors.New("发布步骤或 Codex 正在执行，请等待后再发送消息")
		}
		callbacks := w.call(ctx, task, "user", "user_request", "follow_up")
		callbacks.OnTurnStarted = func() {
			w.conversationStreams.publish(id, ConversationUpdate{Type: "turn_started"})
		}
		callbacks.OnExited = func() {
			w.conversationStreams.publish(id, ConversationUpdate{Type: "process_exited", Text: "Codex 进程已退出，可再次发送问题"})
		}
		discussionPhase := releaseQAPhase
		if phase == "done" {
			discussionPhase = completedQAPhase
		}
		return codex.SendWithOptions(task.CodexThreadID, workflowPrompt(discussionPhase, message), callbacks, options)
	}
	if phase != "plan" && phase != planQAPhase && phase != "development" && phase != developmentPlanPhase && phase != "dev_review" && phase != "risk_review" {
		return errors.New("当前阶段不接受普通消息；可在方案讨论、开发、开发结果审核和风险审核阶段发送消息")
	}
	if phase == "plan" {
		w.conversationStreams.markPlanTurn(id)
	}
	previousStatus := task.Status
	updateStatus := previousStatus != "running" && !waitingApproval
	if updateStatus {
		if err := w.repo.SetStatus(ctx, id, "running"); err != nil {
			return err
		}
	}
	prompt := workflowPrompt(phase, message)
	if phase == "plan" {
		prompt = taskPlanPrompt(task, message)
	}
	var snapshot string
	if phase == "development" {
		prompt = developmentPrompt(task, message)
		snapshot = w.developmentSnapshot(id)
	}
	if err := codex.SendWithOptions(task.CodexThreadID, prompt, w.call(ctx, task, "user", "user_request", "follow_up"), options); err != nil {
		if phase == "plan" {
			w.conversationStreams.clearPlanTurn(id)
		}
		if updateStatus {
			_ = w.repo.SetStatus(ctx, id, previousStatus)
		}
		return err
	}
	if phase == "development" {
		run.start(snapshot)
	}
	_ = w.repo.AppendEvent(ctx, id, "system", "用户向 Codex 提交了后续指令")
	return nil
}

func (w *Workflow) Approve(ctx context.Context, id string, action domain.ApprovalAction, options codex.TurnOptions) error {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if err := w.ensureSessionAvailable(ctx, task); err != nil {
		return err
	}
	action.Action = strings.TrimSpace(action.Action)
	action.Comment = strings.TrimSpace(action.Comment)
	if task.CodexThreadID == "" && task.Phase != "release" && action.Action != "confirm" && action.Action != "skip_release_step" && action.Action != "skip_phase" && action.Action != "retry_phase" && action.Action != "start_release_step" && action.Action != "confirm_sql_migration" {
		return errors.New("任务没有可继续的 Codex 会话")
	}
	if task.Status == "archived" || task.ArchivedAt != nil {
		return errors.New("任务已归档，请先恢复后再审批")
	}
	if action.Action == "start_split_release" {
		return w.confirmSplitRelease(ctx, id, options)
	}
	if taskSplit(task).State == "ready_to_release" {
		return errors.New("请使用统一发布确认入口")
	}
	if action.Action == "confirm_sql_migration" {
		return w.confirmSQLMigration(ctx, id, action.SQLMigrationDigest, options)
	}
	if action.Action == "skip_phase" || action.Action == "retry_phase" {
		return w.controlPhase(ctx, id, action, options)
	}
	if task.Phase == "plan" && task.Status == "waiting_user" && action.PlanReply != "" &&
		(action.Action == "approve" || (action.Action == "request_changes" && action.Comment != "")) {
		if codex.IsActive(task.CodexThreadID) {
			return errors.New("Codex 正在生成方案，请等待本轮结束")
		}
		messages, readErr := codex.Read(ctx, task.CodexThreadID)
		if readErr != nil {
			return readErr
		}
		if len(messages) == 0 || messages[len(messages)-1].Role != "codex" || messages[len(messages)-1].Text != action.PlanReply {
			return errors.New("会话中的最新方案已变化，请重新打开任务后审核")
		}
		for i := len(messages) - 2; i >= 0; i-- {
			if messages[i].Role != "user" {
				continue
			}
			instructions, _, _ := strings.Cut(messages[i].Text, userRequestHeader)
			if strings.Contains(instructions, "\n工作流阶段："+workflowPhaseLabel(planQAPhase)+"。") {
				return errors.New("默认问答无法提交方案，请切回方案模式")
			}
			break
		}
		event, ok := parseWorkflowEvent(action.PlanReply)
		plan := visibleWorkflowText(action.PlanReply)
		if !ok || event.Type != "plan_ready" || plan == "" || plan == task.Result["summary"] {
			return errors.New("会话中的最新回复没有完整的待审核方案")
		}
		if err = w.savePlanForReview(ctx, task, event, plan); err != nil {
			return err
		}
		task, err = w.repo.GetTask(ctx, id)
		if err != nil {
			return err
		}
	}
	switch task.Phase {
	case "plan", "plan_review":
		if codex.IsActive(task.CodexThreadID) {
			return errors.New("请等待当前 Codex 回合结束后再审核方案")
		}
		approval, err := w.repo.PendingApproval(ctx, id)
		if err != nil {
			return errors.New("当前没有待处理的方案审核")
		}
		if action.ApprovalID != "" && action.ApprovalID != approval.ID {
			return errors.New("待确认方案已更新，请刷新任务后再继续")
		}
		switch action.Action {
		case "approve":
			run := w.conversationStreams.developmentRun(id)
			run.mu.Lock()
			defer run.mu.Unlock()
			task, err = w.repo.GetTask(ctx, id)
			if err != nil {
				return err
			}
			if task.Approval == nil || task.Approval.ID != approval.ID || task.ArchivedAt != nil || codex.IsActive(task.CodexThreadID) {
				return errors.New("待确认方案已变化，请刷新任务后再继续")
			}
			if draftingSplit(task) {
				return w.approveSplitPlan(ctx, task, approval, action, options, run)
			}
			branches, err := w.prepareSplitBranch(ctx, task, approval.Reason)
			if err != nil {
				return err
			}
			result := copyMap(task.Result)
			result["approvedPlan"] = result["summary"]
			if result["initialApprovedPlan"] == nil {
				result["initialApprovedPlan"] = result["summary"]
			}
			result["approvedPlanSummary"] = approval.Reason
			result["developmentBranches"] = branches
			delete(result, "developmentBranch")
			var branchLabels []string
			for path, branch := range branches {
				branchLabels = append(branchLabels, path+" · "+branch)
			}
			slices.Sort(branchLabels)
			if len(branches) == 1 {
				for _, branch := range branches {
					result["developmentBranch"] = branch
				}
			}
			if err := w.repo.CompleteApproval(ctx, approval.ID, id, "approved", action.Comment, "development", "running", result); err != nil {
				return err
			}
			_ = w.repo.AppendEvent(ctx, id, "system", "开发分支："+strings.Join(branchLabels, "、"))
			w.conversationStreams.publish(id, ConversationUpdate{Type: "task_updated"})
			task.Phase, task.Status, task.Result = "development", "running", result
			if err := w.startCodexPhase(ctx, task, options, run); err != nil {
				_ = w.repo.AppendEvent(context.WithoutCancel(ctx), id, "error", "Codex 未能启动开发："+err.Error())
				w.conversationStreams.publish(id, ConversationUpdate{Type: "task_updated"})
				return err
			}
			return nil
		case "request_changes":
			run := w.conversationStreams.developmentRun(id)
			run.mu.Lock()
			defer run.mu.Unlock()
			if action.Comment == "" {
				return errors.New("请填写方案修改意见")
			}
			result := copyMap(task.Result)
			result["pendingPlanRevision"] = action.Comment
			if err = w.repo.CompleteApproval(ctx, approval.ID, id, "changes_requested", action.Comment, "plan", "running", result); err != nil {
				return err
			}
			w.conversationStreams.publish(id, ConversationUpdate{Type: "task_updated"})
			w.conversationStreams.markPlanTurn(id)
			prompt := taskPlanPrompt(task, "请根据以下审核意见调整方案：\n"+action.Comment+"\n\n调整完成后请输出完整新版方案，并在末尾发出 plan_ready 事件以重新提交审核。")
			if err = codex.SendWithOptions(task.CodexThreadID, prompt, w.call(ctx, task, "user", "approval", "plan_revision"), options); err != nil {
				w.conversationStreams.clearPlanTurn(id)
				_ = w.repo.SetStatus(ctx, id, "codex_error")
				return err
			}
			return nil
		default:
			return errors.New("方案审核操作仅支持 approve 或 request_changes")
		}
	case "dev_review":
		if action.Action != "accept" {
			return errors.New("开发结果审核阶段仅支持 accept 验收")
		}
		run := w.conversationStreams.developmentRun(id)
		run.mu.Lock()
		defer run.mu.Unlock()
		task, err = w.repo.GetTask(ctx, id)
		if err != nil {
			return err
		}
		if task.Phase != "dev_review" || task.Status != "waiting_user" || task.ArchivedAt != nil || codex.IsActive(task.CodexThreadID) {
			return errors.New("请等待开发结果审核回合结束后再验收")
		}
		if verifySQLMigration(task.RepositoryPath, task.Result) != nil {
			if task.Result["sqlMigrationPendingAcceptance"] == true {
				return nil
			}
			result := copyMap(task.Result)
			result["sqlMigrationPendingAcceptance"] = true
			return w.repo.UpdateResult(ctx, id, result)
		}
		return w.advanceAcceptedDevelopment(ctx, task, options, run)
	case "risk_review":
		run := w.conversationStreams.developmentRun(id)
		run.mu.Lock()
		defer run.mu.Unlock()
		task, err = w.repo.GetTask(ctx, id)
		if err != nil {
			return err
		}
		if task.Phase != "risk_review" || task.Status == "archived" || task.ArchivedAt != nil {
			return errors.New("任务已离开风险审核，请刷新后再操作")
		}
		if task.Status == "running" || codex.IsActive(task.CodexThreadID) {
			return errors.New("请等待当前 Codex 回合结束后再处理风险")
		}
		if split := taskSplit(task); (split.State == "executing" || split.State == "overall_review") && (action.SplitIndex == nil || *action.SplitIndex != split.Current) {
			return errors.New("当前子需求已变化，请刷新后再处理风险")
		}
		result := copyMap(task.Result)
		risks := risksFrom(result)
		switch action.Action {
		case "submit_risks":
			fixes, err := applyRiskDecisions(risks, action.RiskDecisions)
			if err != nil {
				return err
			}
			result["risks"] = risks
			if len(fixes) == 0 {
				return w.repo.UpdateResult(ctx, id, result)
			}
			if err := w.repo.SetPhaseAndResult(ctx, id, "development", "running", result); err != nil {
				return err
			}
			prompt := workflowPrompt("fix", splitScope(task)+"本轮风险整改意见：\n"+strings.Join(fixes, "\n\n"))
			if err := codex.SendWithOptions(task.CodexThreadID, prompt, w.call(ctx, task, "user", "approval", "risk_fix"), options); err != nil {
				return errors.Join(err, w.repo.SetPhaseAndResult(context.WithoutCancel(ctx), id, "risk_review", task.Status, task.Result))
			}
			return nil
		case "accept", "fix":
			if action.RiskID == "" {
				return errors.New("请指定风险项")
			}
			found := false
			for i := range risks {
				if risks[i].ID == action.RiskID {
					found = true
					if action.Action == "accept" {
						risks[i].Status = "accepted"
						risks[i].Comment = action.Comment
					} else {
						if action.Comment == "" {
							return errors.New("请填写整改意见")
						}
						risks[i].Status = "fixing"
						risks[i].Comment = action.Comment
						risks[i].Comment = action.Comment
					}
					break
				}
			}
			if !found {
				return errors.New("风险项不存在")
			}
			result["risks"] = risks
			if err = w.repo.UpdateResult(ctx, id, result); err != nil {
				return err
			}
			if action.Action == "fix" {
				if err = w.repo.SetPhase(ctx, id, "development", "running"); err != nil {
					return err
				}
				return codex.Send(task.CodexThreadID, workflowPrompt("fix", splitScope(task)+fmt.Sprintf("风险 %s：%s\n位置：%s\n影响：%s\n整改要求：%s", action.RiskID, riskTitle(risks, action.RiskID), riskLocation(risks, action.RiskID), riskImpact(risks, action.RiskID), action.Comment)), w.call(ctx, task, "user", "approval", "risk_fix"))
			}
			return nil
		case "confirm":
			if len(action.RiskDecisions) > 0 {
				for _, decision := range action.RiskDecisions {
					if decision.Action != "accept" {
						return errors.New("开始发布时仅可提交接受风险的决定")
					}
				}
				if _, err := applyRiskDecisions(risks, action.RiskDecisions); err != nil {
					return err
				}
				result["risks"] = risks
			}
			for _, risk := range risks {
				if risk.Status != "accepted" && risk.Status != "fixed" {
					return errors.New("仍有未接受或未完成整改的风险项")
				}
			}
			if split := taskSplit(task); split.State == "overall_review" {
				if err := verifySQLMigration(task.RepositoryPath, result); err != nil {
					return err
				}
				if task.Status != "waiting_user" || result["codeReviewResult"] == nil {
					return errors.New("请先完成总审查")
				}
				split.OverallApproved = true
				split.State = "ready_to_release"
				result[splitKey] = split
				return w.repo.TransitionSplitTask(ctx, task, "release", "waiting_user", result)
			}
			if split := taskSplit(task); split.State == "executing" {
				return w.completeSplitItem(ctx, task, result, action.SplitIndex, options, run)
			}
			if split := taskSplit(task); split.State == "releasing" && result["postCompletionRevision"] == true {
				return w.beginRelease(ctx, task, result)
			}
			if _, hasSplitWorkflow := task.Result[splitKey]; !hasSplitWorkflow {
				return w.beginRelease(ctx, task, result)
			}
			return errors.New("拆分任务状态已变化，请刷新任务")
		default:
			return errors.New("风险审核操作仅支持 submit_risks、accept、fix 或 confirm")
		}
	case "release":
		run := w.conversationStreams.developmentRun(id)
		run.mu.Lock()
		defer run.mu.Unlock()
		task, err = w.repo.GetTask(ctx, id)
		if err != nil {
			return err
		}
		if task.Phase != "release" || task.ArchivedAt != nil || codex.IsActive(task.CodexThreadID) {
			return errors.New("任务当前无法执行发布操作")
		}
		if action.Action == "resolve_conflict" {
			if task.Status != "waiting_user" || task.Result["releaseConflict"] == nil {
				return errors.New("当前没有可重试的合并冲突")
			}
			if err := w.startReleaseConflict(ctx, task, action.Comment); err != nil {
				w.waitForReleaseConflict(context.WithoutCancel(ctx), task, err.Error())
				return err
			}
			return nil
		}
		if action.Action == "fix_deployment" {
			return w.startDeploymentRepair(ctx, task, action.Comment, options, run)
		}
		if action.Action == "skip_release_step" {
			return w.skipReleaseStep(ctx, task, strings.TrimSpace(action.ReleaseStepID))
		}
		if action.Action == "start_release_step" {
			return w.startWaitingReleaseStep(ctx, task, action.ReleaseStepID)
		}
		if action.Action == "deploy_default" || action.Action == "deploy_with_args" {
			return w.approveDeployment(ctx, task, action)
		}
		if action.Action == "retry" {
			ctx = withTrigger(ctx, "user", "retry", "release_retry")
		}
		if action.Action == "retry" && task.Status == "waiting_user" && task.Result["releaseConflict"] != nil {
			if err := w.startReleaseConflict(ctx, task, action.Comment); err != nil {
				w.waitForReleaseConflict(context.WithoutCancel(ctx), task, err.Error())
				return err
			}
			return nil
		}
		if action.Action != "retry" || task.Status != "release_failed" {
			return errors.New("发布暂停时仅支持重试失败步骤")
		}
		result := copyMap(task.Result)
		steps := releaseStepsFrom(result["releaseSteps"])
		for index, step := range steps {
			if step["status"] != "failed" {
				continue
			}
			if action.ReleaseStepID != "" && step["id"] != action.ReleaseStepID {
				return errors.New("当前发布步骤已变化，请刷新后重试")
			}
			if isDeploymentStep(step) {
				if result["deploymentParameterCheckPending"] == true {
					return w.beginGitRelease(ctx, task, result)
				}
				return w.approveDeployment(ctx, task, action)
			}
			recordReleaseAttempt(result, []map[string]any{step})
			if index == 0 {
				// Existing tasks that stopped at Apifox can adopt the new SOP before any Git operation.
				if len(steps) > 3 {
					previous := steps
					steps = initialReleaseSteps()
					steps[0] = previous[0]
				}
				return w.startApifoxRelease(ctx, task, result, steps)
			}
			step["executionRequested"] = true
			step["status"], step["error"] = "pending", ""
			step["startedAt"], step["finishedAt"] = nil, nil
			result["releaseSteps"] = steps
			return w.beginGitRelease(ctx, task, result)
		}
		return errors.New("未找到失败的发布步骤")
	default:
		return errors.New("当前阶段不需要审批操作")
	}
}

func (w *Workflow) skipReleaseStep(ctx context.Context, task domain.Task, expectedID string) error {
	if task.Status != "waiting_user" && task.Status != "release_failed" {
		return errors.New("只有等待执行或失败的发布步骤可以手动跳过")
	}
	result := copyMap(task.Result)
	steps := releaseStepsFrom(result["releaseSteps"])
	for index, step := range steps {
		if step["status"] == "success" || step["status"] == "skipped" {
			continue
		}
		if expectedID == "" || step["id"] != expectedID || (step["status"] != "waiting_input" && step["status"] != "failed") {
			break
		}
		if expectedID == "git" {
			preserveSkippedReleaseConflict(result)
		}
		finishReleaseActivity(step, "skipped")
		step["status"], step["error"] = "skipped", ""
		step["activity"] = "用户选择跳过"
		step["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
		step["skipReason"] = "用户选择跳过"
		delete(result, "deploymentApproved")
		result["releaseSteps"] = steps
		name := fmt.Sprint(step["name"])
		for _, next := range steps[index+1:] {
			if next["status"] != "success" && next["status"] != "skipped" {
				if err := w.beginGitRelease(ctx, task, result); err != nil {
					return err
				}
				return w.repo.AppendEvent(ctx, task.ID, "release", "用户已跳过："+name)
			}
		}
		if err := w.completeRelease(ctx, task, result, steps); err != nil {
			return err
		}
		return w.repo.AppendEvent(ctx, task.ID, "release", "用户已跳过："+name)
	}
	return errors.New("当前发布步骤已变化，请刷新任务后再确认")
}

func copyMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}
func risksFrom(m map[string]any) []domain.Risk {
	b, _ := json.Marshal(m["risks"])
	var out []domain.Risk
	_ = json.Unmarshal(b, &out)
	return out
}
func applyRiskDecisions(risks []domain.Risk, decisions []domain.RiskDecision) ([]string, error) {
	pending := make(map[string]int)
	for i, risk := range risks {
		if risk.Status != "accepted" && risk.Status != "fixed" {
			pending[risk.ID] = i
		}
	}
	if len(decisions) == 0 {
		return nil, errors.New("请填写整改意见或接受全部待处理风险")
	}

	var fixes []string
	for _, decision := range decisions {
		index, ok := pending[decision.RiskID]
		if !ok {
			return nil, errors.New("存在重复、已处理或不存在的风险项")
		}
		delete(pending, decision.RiskID)
		risk := &risks[index]
		comment := strings.TrimSpace(decision.Comment)
		switch decision.Action {
		case "accept":
			risk.Status = "accepted"
		case "fix":
			if comment == "" {
				return nil, fmt.Errorf("请填写「%s」的整改意见", risk.Title)
			}
			risk.Status = "fixing"
			fixes = append(fixes, fmt.Sprintf("风险 %s：%s\n位置：%s\n影响：%s\n整改要求：%s", risk.ID, risk.Title, risk.Location, risk.Impact, comment))
		default:
			return nil, errors.New("请选择接受风险或要求整改")
		}
		risk.Comment = comment
	}
	if len(fixes) == 0 && len(pending) > 0 {
		return nil, errors.New("请填写整改意见或接受全部待处理风险")
	}
	return fixes, nil
}

func riskTitle(rs []domain.Risk, id string) string {
	for _, r := range rs {
		if r.ID == id {
			return r.Title
		}
	}
	return ""
}
func riskLocation(rs []domain.Risk, id string) string {
	for _, r := range rs {
		if r.ID == id {
			return r.Location
		}
	}
	return ""
}
func riskImpact(rs []domain.Risk, id string) string {
	for _, r := range rs {
		if r.ID == id {
			return r.Impact
		}
	}
	return ""
}

func releaseStepsFrom(value any) []map[string]any {
	b, _ := json.Marshal(value)
	var out []map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		return initialReleaseSteps()
	}
	return out
}

func (w *Workflow) callbacks(taskID string) codex.Callbacks {
	return codex.Callbacks{
		OnExited: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			run := w.conversationStreams.developmentRun(taskID)
			run.mu.Lock()
			defer run.mu.Unlock()
			task, err := w.repo.GetTask(ctx, taskID)
			if err != nil || codex.IsActive(task.CodexThreadID) {
				return
			}
			message := "Codex 进程已退出，发送消息以恢复"
			if apifoxReleaseInProgress(task) {
				_ = w.failApifoxRelease(ctx, task, "Codex 会话已终止，Apifox 文档更新中断")
				message = "Codex 会话已终止，可重试 Apifox 文档更新"
			} else if task.Phase == "release" && task.Status == "running" && task.Result["releaseConflict"] != nil {
				w.waitForReleaseConflict(ctx, task, "Codex 会话已终止，可重试自动解决冲突")
				message = "Codex 会话已终止，可重试自动解决冲突"
			} else if task.Phase != "release" {
				if task.Status == "running" {
					_ = w.repo.SetStatus(ctx, taskID, "paused")
				}
				_ = w.repo.AppendEvent(ctx, taskID, "system", message)
			} else {
				return
			}
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "process_exited", Text: message})
		},
		OnRestarting: func(restarting bool) {
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "restarting", Restarting: restarting})
		},
		OnStep: func(step codex.Step) {
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "step", Step: &step})
		},
		OnUserInput: func(request codex.UserInputRequest) {
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "user_input_requested", UserInput: &request})
		},
		OnUserInputResolved: func(requestID string) {
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "user_input_resolved", RequestID: requestID})
		},
		OnTurnStarted: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := w.repo.SetStatus(ctx, taskID, "running"); err != nil {
				log.Printf("save turn-start status task_id=%s: %v", taskID, err)
			}
			cancel()
			w.conversationStreams.publish(taskID, ConversationUpdate{
				Type: "turn_started",
			})
		},
		OnReconnect: func(reconnect codex.Reconnect) {
			reconnect.Reason = redactDeploymentText(reconnect.Reason)
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "reconnect", Reconnect: &reconnect})
		},
		OnFinalAnswer: func() {
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "final_answer"})
		},
		OnCommentaryDone: func() {
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "commentary_done"})
		},
		OnMessageDelta: func(text string) {
			w.conversationStreams.publish(taskID, ConversationUpdate{
				Type: "delta",
				Text: text,
			})
		},
		OnEvent: func(e codex.Event) {
			log.Printf("task workflow: task_id=%s stage=codex_event summary=%q", taskID, e.Summary)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = w.repo.AppendEvent(ctx, taskID, "codex", e.Summary)
		},
		OnTurnCompleted: func(turn codex.TurnResult) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			task, err := w.repo.GetTask(ctx, taskID)
			cancel()
			if err == nil && codex.IsActive(task.CodexThreadID) {
				return
			}
			if err == nil && task.Phase == "plan" && turn.Phase != planQAPhase && turn.Status == "completed" {
				historyCtx, historyCancel := context.WithTimeout(context.Background(), 15*time.Second)
				messages, historyErr := codex.Read(historyCtx, task.CodexThreadID)
				historyCancel()
				if historyErr == nil {
					lastUserIndex, lastCodexIndex := -1, -1
					latestCodexText := ""
					for index, message := range messages {
						switch message.Role {
						case "user":
							lastUserIndex = index
						case "codex":
							lastCodexIndex = index
							latestCodexText = message.Text
						}
					}
					if lastCodexIndex > lastUserIndex && latestCodexText != "" {
						currentPlan := visibleWorkflowText(turn.Text)
						historyPlan := visibleWorkflowText(latestCodexText)
						_, currentHasEvent := parseWorkflowEvent(turn.Text)
						_, historyHasEvent := parseWorkflowEvent(latestCodexText)
						if (historyHasEvent && !currentHasEvent) || len(historyPlan) > len(currentPlan) {
							turn.Text = latestCodexText
							turn.Summary = latestCodexText
							log.Printf("task workflow: task_id=%s stage=plan_output_recovered_from_history plan_length=%d", taskID, len(historyPlan))
						}
					}
				} else if historyErr != nil {
					log.Printf("task workflow: task_id=%s stage=plan_output_history_read_failed err=%v", taskID, historyErr)
				}
			}
			if (turn.Phase == "development" || turn.Phase == "dev_review" || turn.Phase == "risk_review" || turn.Phase == releaseApifoxPhase || turn.Phase == releaseConflictPhase || turn.Phase == completedQAPhase) && turn.Status == "completed" {
				if _, ok := parseWorkflowEvent(turn.Text); !ok {
					if streamed := w.conversationStreams.currentTurnText(taskID); streamed != "" {
						turn.Text = streamed
					}
				}
			}
			event, hasEvent := parseWorkflowEvent(turn.Text)
			readyPlan := err == nil && task.Phase == "plan" && turn.Phase != planQAPhase && turn.Status == "completed" && turn.Error == "" &&
				hasEvent && event.Type == "plan_ready" && visibleWorkflowText(turn.Text) != ""
			if turn.Status == "interrupted" || readyPlan || turn.Phase == planQAPhase {
				w.handleTurn(taskID, turn)
			}
			if readyPlan {
				turn.Summary = turn.Text
			}
			w.conversationStreams.publish(taskID, ConversationUpdate{
				Type:              "turn_completed",
				TurnID:            turn.TurnID,
				Tokens:            turn.Tokens,
				CachedInputTokens: turn.CachedInputTokens,
				QuotaPercent:      turn.QuotaPercent,
				Status:            turn.Status,
				Failure:           turn.Failure,
				Text:              turn.Summary,
			})
			if turn.Status != "interrupted" && !readyPlan && turn.Phase != planQAPhase {
				w.handleTurn(taskID, turn)
			}
		},
	}
}

func (w *Workflow) handleTurn(taskID string, turn codex.TurnResult) {
	if turn.Phase == releaseQAPhase || turn.Phase == sqlMigrationPhase {
		return
	}
	log.Printf("task workflow: task_id=%s stage=codex_turn_completed status=%s has_error=%t", taskID, turn.Status, turn.Error != "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	run := w.conversationStreams.developmentRun(taskID)
	run.mu.Lock()
	defer run.mu.Unlock()
	task, err := w.repo.GetTask(ctx, taskID)
	if err != nil || task.Status == "archived" || task.Status == "paused" {
		return
	}
	if turn.Phase == completedQAPhase {
		if summary := completedRevisionRequest(task, turn); summary != "" {
			w.beginDevelopmentRevision(ctx, task, run, summary)
		}
		return
	}
	if (task.Phase == "plan" || task.Phase == "plan_review") && (task.Approval != nil || task.Status == "waiting_approval") {
		return
	}
	if codex.IsActive(task.CodexThreadID) {
		log.Printf("ignore earlier turn completion while new turn is active: task_id=%s", taskID)
		return
	}
	if task.Phase == "release" && task.Status == "running" && turn.Phase == releaseConflictPhase {
		w.finishReleaseConflict(ctx, task, turn)
		return
	}
	if turn.Error != "" || turn.Status != "completed" {
		if turn.Status == "interrupted" && apifoxReleaseInProgress(task) {
			_ = w.failApifoxRelease(ctx, task, "Codex 会话已终止，Apifox 文档更新中断")
			return
		}
		run.remaining = 0
		if task.Phase == "plan" {
			w.conversationStreams.clearPlanTurn(taskID)
		}
		if turn.Status == "interrupted" && task.Phase != "release" {
			_ = w.repo.SetStatus(ctx, taskID, "paused")
			_ = w.repo.AppendEvent(ctx, taskID, "system", "用户已终止 Codex 本轮执行，已有改动保留")
			return
		}
		if task.Phase == "release" {
			w.failApifoxRelease(ctx, task, "Codex Apifox 更新未正常完成")
			return
		}
		_ = w.repo.SetStatus(ctx, taskID, "codex_error")
		message := "Codex 本轮执行未正常完成"
		detail := strings.ToLower(turn.Error)
		if strings.Contains(detail, "usage limit") || strings.Contains(detail, "usage_limit_reached") {
			message = "已达到用量上限"
		}
		_ = w.repo.AppendEvent(ctx, taskID, "error", message)
		return
	}
	if turn.Phase == planQAPhase {
		w.conversationStreams.clearPlanTurn(taskID)
		_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
		return
	}
	if turn.Phase == developmentPlanPhase {
		_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
		return
	}
	event, ok := parseWorkflowEvent(turn.Text)
	if !ok {
		if task.Phase == "release" {
			w.failApifoxRelease(ctx, task, "Apifox 发布阶段未收到成功事件")
			return
		}
		if task.Phase == "plan" || task.Phase == "dev_review" || task.Phase == "risk_review" {
			if task.Phase == "plan" && w.conversationStreams.beginPlanContinuation(taskID) {
				prompt := "请完成方案讨论并给出方案。优先使用用户已提供的信息和合理、明确标注的假设，不要继续泛泛分析、只复述当前进度或承诺稍后调查；必要的仓库检查请现在完成。通常此时应在可见回复中写出完整开发方案（现状与依据、推荐设计、实施步骤、取舍和风险），并以 plan_ready 事件结束。只有缺少会改变方案的关键事实且无法安全作出假设时，才使用原生 request_user_input 工具提出具体问题。需要用户回答时，必须先调用该工具并暂停本轮；不得把问题或选项写入普通回复，也不得在等待回答前输出方案或 plan_ready。"
				if sendErr := codex.Send(task.CodexThreadID, taskPlanPrompt(task, prompt), w.call(ctx, task, "automatic", "plan_continuation", "missing_workflow_event")); sendErr != nil {
					w.conversationStreams.clearPlanTurn(taskID)
					_ = w.repo.SetStatus(ctx, taskID, "codex_error")
					_ = w.repo.AppendEvent(ctx, taskID, "error", "Codex 收到回答后未能继续完成方案："+sendErr.Error())
				}
				return
			}
			if task.Phase == "plan" {
				w.conversationStreams.clearPlanTurn(taskID)
				_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
				_ = w.repo.AppendEvent(ctx, taskID, "system", "Codex 本轮已结束，但方案仍未完成；请补充指令后继续")
				return
			}
			_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
			return
		}
		if task.Phase == "development" {
			if turn.Phase == "development" && task.Status == "running" {
				w.continueDevelopment(ctx, task, run)
			} else {
				_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
			}
			return
		}
		_ = w.repo.SetStatus(ctx, taskID, "needs_review")
		_ = w.repo.AppendEvent(ctx, taskID, "error", "自动阶段未返回有效工作流事件，已暂停等待检查")
		return
	}
	switch event.Type {
	case "plan_ready":
		if task.Phase != "plan" {
			w.invalidEvent(ctx, taskID)
			return
		}
		planText := visibleWorkflowText(turn.Text)
		if planText == "" {
			result := copyMap(task.Result)
			delete(result, "planOutputRetry")
			if err = w.repo.UpdateResult(ctx, taskID, result); err != nil {
				w.persistenceFailure(ctx, taskID)
				return
			}
			if w.conversationStreams.beginPlanContinuation(taskID) {
				prompt := "请继续当前方案分析。仓库检查或代码阅读可能尚未完成；先完成必要调查并整理结论，不要因为已输出状态标记就结束。若发现必须由用户决定的问题，调用原生 request_user_input 工具并暂停；不要把问题写入普通回复，也不要在等待回答前输出方案或 plan_ready。没有待用户决定的问题时，在普通可见回复中写出完整方案，包括现状与依据、推荐设计、实施步骤、取舍和风险，最后再输出 plan_ready 事件。"
				if err = codex.Send(task.CodexThreadID, taskPlanPrompt(task, prompt), w.call(ctx, task, "automatic", "plan_continuation", "empty_plan_body")); err != nil {
					w.conversationStreams.clearPlanTurn(taskID)
					_ = w.repo.SetStatus(ctx, taskID, "codex_error")
					_ = w.repo.AppendEvent(ctx, taskID, "error", "Codex 未能继续完成方案分析："+err.Error())
				}
				return
			}
			w.conversationStreams.clearPlanTurn(taskID)
			_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
			_ = w.repo.AppendEvent(ctx, taskID, "system", "Codex 本轮已结束，但尚未输出方案正文；请补充指令后继续")
			return
		}
		w.conversationStreams.clearPlanTurn(taskID)
		if draftingSplit(task) {
			if _, err := validateSplitProposal(event); err != nil {
				_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
				_ = w.repo.AppendEvent(ctx, taskID, "error", err.Error())
				return
			}
		} else if taskSplit(task).State == "executing" {
			if _, err := revisedSplitItem(taskSplit(task), event.SplitItems); err != nil {
				_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
				_ = w.repo.AppendEvent(ctx, taskID, "error", err.Error())
				return
			}
		}
		if err = w.savePlanForReview(ctx, task, event, planText); err != nil {
			_ = w.repo.AppendEvent(ctx, taskID, "error", "创建方案审批记录失败："+err.Error())
			w.persistenceFailure(ctx, taskID)
		}
	case "development_revision_requested":
		if (task.Phase != "dev_review" && task.Phase != "risk_review") || turn.Phase != task.Phase {
			w.invalidEvent(ctx, taskID)
			return
		}
		summary := strings.TrimSpace(event.Summary)
		if summary == "" {
			_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
			return
		}
		w.beginDevelopmentRevision(ctx, task, run, summary)
	case "development_checkpoint":
		if task.Phase != "development" || turn.Phase != "development" || task.Status != "running" {
			w.invalidEvent(ctx, taskID)
			return
		}
		summary, next := strings.TrimSpace(event.Summary), strings.TrimSpace(event.NextAction)
		if summary != "" && next != "" {
			result := copyMap(task.Result)
			checks := make([]any, len(event.Checks))
			for i, check := range event.Checks {
				checks[i] = check
			}
			result["developmentCheckpoint"] = map[string]any{"summary": summary, "nextAction": next, "checks": checks}
			if err := w.repo.UpdateResult(ctx, taskID, result); err != nil {
				run.remaining = 0
				log.Printf("save development checkpoint task_id=%s err=%v", taskID, err)
				w.persistenceFailure(ctx, taskID)
				return
			}
			task.Result = result
		}
		w.continueDevelopment(ctx, task, run)
	case "development_blocked":
		if task.Phase != "development" || turn.Phase != "development" {
			w.invalidEvent(ctx, taskID)
			return
		}
		if strings.TrimSpace(event.Summary) == "" || visibleWorkflowText(turn.Text) == "" {
			w.continueDevelopment(ctx, task, run)
			return
		}
		run.remaining = 0
		_ = w.repo.SetStatus(ctx, taskID, "waiting_user")
		_ = w.repo.AppendEvent(ctx, taskID, "system", "开发遇到阻塞，等待用户处理")
	case "development_complete":
		if task.Phase != "development" {
			w.invalidEvent(ctx, taskID)
			return
		}
		if event.APIChange == nil {
			_ = w.repo.AppendEvent(ctx, taskID, "system", "开发完成事件缺少 apiChange，请核对接口变更后重新提交")
			w.continueDevelopment(ctx, task, run)
			return
		}
		if len(event.Changes) == 0 {
			if taskSplit(task).State != "executing" || w.verifySplitNoChanges(ctx, task) != nil {
				_ = w.repo.AppendEvent(ctx, taskID, "system", "Development result is missing the release file manifest; inspect the Git diff and resubmit the complete changed file list.")
				w.continueDevelopment(ctx, task, run)
				return
			}
		}
		result := copyMap(task.Result)
		run.remaining = 0
		delete(result, "developmentCheckpoint")
		applyCompletedRevision(result, event.RevisedPlan)
		result["developmentSummary"] = event.Summary
		result["developmentReport"] = developmentReport(event)
		updateSQLMigration(result, event.SQLMigration, true)
		result["apiChange"] = *event.APIChange
		recordReleaseChanges(result, event.Changes)
		result["changes"] = event.Changes
		if err = w.repo.UpdateResult(ctx, taskID, result); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		if err = w.repo.SetPhase(ctx, taskID, "dev_review", "waiting_user"); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		_ = w.repo.AppendEvent(ctx, taskID, "system", "开发完成，等待人工审核")
	case "review_complete":
		if task.Phase != "code_review" {
			w.invalidEvent(ctx, taskID)
			return
		}
		result := copyMap(task.Result)
		result["reviewSummary"] = event.Summary
		updateSQLMigration(result, event.SQLMigration, false)
		result["checks"] = event.Checks
		for i := range event.Risks {
			if event.Risks[i].ID == "" {
				event.Risks[i].ID = uuid.NewString()
			}
			event.Risks[i].Status = "pending"
		}
		result["risks"] = event.Risks
		result["codeReviewResult"] = map[string]any{"summary": event.Summary, "checks": event.Checks, "risks": event.Risks}
		if err = w.repo.UpdateResult(ctx, taskID, result); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		if err = w.repo.SetPhase(ctx, taskID, "risk_review", "waiting_user"); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		_ = w.repo.AppendEvent(ctx, taskID, "system", "Code Review 完成，等待处理风险")
	case "fix_complete":
		if task.Phase != "development" {
			w.invalidEvent(ctx, taskID)
			return
		}
		if event.APIChange == nil {
			_ = w.repo.AppendEvent(ctx, taskID, "system", "修复完成事件缺少 apiChange，请核对接口变更后重新提交")
			w.continueDevelopment(ctx, task, run)
			return
		}
		result := copyMap(task.Result)
		result["apiChange"] = *event.APIChange
		result["developmentSummary"] = event.Summary
		result["developmentReport"] = developmentReport(event)
		updateSQLMigration(result, event.SQLMigration, true)
		if event.Changes != nil {
			recordReleaseChanges(result, event.Changes)
			result["changes"] = event.Changes
		}
		result["fixSummary"] = event.Summary
		risks := risksFrom(result)
		for i := range risks {
			if risks[i].Status == "fixing" {
				risks[i].Status = "fixed"
			}
		}
		result["risks"] = risks
		if err = w.repo.UpdateResult(ctx, taskID, result); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		if err = w.repo.SetPhase(ctx, taskID, "dev_review", "waiting_user"); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		_ = w.repo.AppendEvent(ctx, taskID, "system", "风险整改完成，返回开发结果审核")
	case "apifox_failed", "apifox_updated":
		result := copyMap(task.Result)
		steps := releaseStepsFrom(result["releaseSteps"])
		if task.Phase != "release" || turn.Phase != releaseApifoxPhase || len(steps) == 0 || steps[0]["status"] != "running" {
			w.invalidEvent(ctx, taskID)
			return
		}
		if event.Type == "apifox_failed" || strings.TrimSpace(event.Summary) == "" {
			w.failApifoxRelease(ctx, task, "Apifox CLI 文档更新或回读验证未完成，请查看 Codex 会话")
			return
		}
		finishReleaseActivity(steps[0], "success")
		steps[0]["summary"] = event.Summary
		steps[0]["endpoints"] = event.Endpoints
		steps[0]["status"] = "success"
		steps[0]["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
		result["releaseSteps"] = steps
		_ = w.repo.AppendEvent(ctx, taskID, "release", "Apifox 文档已通过 CLI 更新并回读验证")
		if err = w.beginGitRelease(ctx, task, result); err != nil {
			w.persistenceFailure(ctx, taskID)
		}
	default:
		w.invalidEvent(ctx, taskID)
	}
}

func (w *Workflow) savePlanForReview(ctx context.Context, task domain.Task, event workflowEvent, plan string) error {
	result := copyMap(task.Result)
	if draftingSplit(task) {
		items, err := validateSplitProposal(event)
		if err != nil {
			return err
		}
		result[splitKey] = splitWorkflow{State: "review", StartHeads: taskSplit(task).StartHeads, Items: items, Repositories: event.Repositories, GlobalAnalysis: strings.TrimSpace(event.GlobalAnalysis)}
	} else if split := taskSplit(task); split.State == "executing" {
		updated, err := revisedSplitItem(split, event.SplitItems)
		if err != nil {
			return err
		}
		result[splitKey] = updated
	}
	delete(result, "planOutputRetry")
	delete(result, "pendingPlanRevision")
	result["summary"] = plan
	if taskSplit(task).State != "executing" {
		delete(result, "planRepositories")
		if event.Repositories != nil {
			result["planRepositories"] = event.Repositories
		}
	}
	if event.APIChange != nil {
		result["apiChange"] = *event.APIChange
	}
	title := proposedTaskTitle(result, event.TaskTitle)
	delete(result, "pendingTaskTitle")
	return w.repo.CreateApproval(ctx, domain.Approval{
		TaskTitle: title,
		ID:        uuid.NewString(),
		TaskID:    task.ID,
		Phase:     "plan",
		Type:      "plan",
		Status:    "pending",
		Reason:    event.Summary,
	}, result, task.Status)
}

func (w *Workflow) beginRelease(ctx context.Context, task domain.Task, result map[string]any) error {
	if err := validateSplitRelease(result); err != nil {
		return err
	}
	for _, item := range releaseValue[splitWorkflow](result[splitKey]).Items {
		if err := verifySQLMigration(task.RepositoryPath, item.Review); err != nil {
			return fmt.Errorf("子需求 %s 的 SQL 迁移校验失败：%w", item.Title, err)
		}
	}
	if err := verifySQLMigration(task.RepositoryPath, result); err != nil {
		return err
	}
	checks := []struct {
		env   string
		label string
	}{
		{"WORKFLOW_RELEASE_SQL_CHECK_CMD", "SQL 迁移"},
		{"WORKFLOW_RELEASE_CONFIG_CHECK_CMD", "配置文件"},
	}
	for _, check := range checks {
		command := strings.TrimSpace(os.Getenv(check.env))
		if command == "" {
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := runReleaseCommand(checkCtx, task.RepositoryPath, command)
		cancel()
		if err != nil {
			return fmt.Errorf("发布前检查未通过：%s。请核对目标环境后重试", check.label)
		}
		if err := w.repo.AppendEvent(ctx, task.ID, "release", "发布前检查通过："+check.label); err != nil {
			return err
		}
	}
	delete(result, "postCompletionRevision")
	delete(result, "deploymentParameterCheck")
	delete(result, "deploymentParameterCheckPending")
	archiveReleaseRound(result)
	steps := initialReleaseSteps()
	apiChange, _ := result["apiChange"].(bool)
	delete(result, "releaseStepGates")
	if apiChange {
		return w.startApifoxRelease(ctx, task, result, steps)
	}
	steps[0]["status"] = "skipped"
	steps[0]["skipReason"] = "本次发布无接口变更"
	steps[0]["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
	result["releaseSteps"] = steps
	return w.beginGitRelease(ctx, task, result)
}

func (w *Workflow) startApifoxRelease(ctx context.Context, task domain.Task, result map[string]any, steps []map[string]any) error {
	steps[0]["status"] = "running"
	steps[0]["error"] = ""
	steps[0]["startedAt"] = time.Now().UTC().Format(time.RFC3339)
	steps[0]["finishedAt"] = nil
	steps[0]["activity"] = "等待 Apifox CLI 执行"
	result["releaseSteps"] = steps
	result["releaseStatus"] = "running"
	if err := w.persistReleaseStart(ctx, task, result); err != nil {
		return err
	}
	task.Result = result
	prompt := workflowPrompt(releaseApifoxPhase, "工作台自动发布指令：请使用 Apifox 命令行工具更新本次改动涉及的接口文档，并回读验证。\n\n需求：\n"+task.Description+"\n\n已审核方案：\n"+fmt.Sprint(result["approvedPlan"]))
	err := w.ensureStageSession(ctx, &task)
	if err == nil {
		err = codex.Send(task.CodexThreadID, prompt, w.observeCall(ctx, task, w.apifoxReleaseCallbacks(task.ID), "user", "approval", "release_apifox"))
	}
	if err != nil {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		w.failApifoxRelease(saveCtx, task, "无法启动 Apifox CLI 文档更新回合")
		return err
	}
	return w.repo.AppendEvent(ctx, task.ID, "release", "等待 Apifox CLI 文档更新和回读验证")
}

func (w *Workflow) beginGitRelease(ctx context.Context, task domain.Task, result map[string]any) error {
	steps := releaseStepsFrom(result["releaseSteps"])
	if taskSplit(task).State == "ready_to_release" && len(steps) > 1 {
		steps[1]["executionRequested"] = true
	}
	result["releaseSteps"] = steps
	result["releaseStatus"] = "running"
	if err := w.persistReleaseStart(ctx, task, result); err != nil {
		return err
	}
	go w.executeConfiguredRelease(task.ID)
	return nil
}

func (w *Workflow) executeConfiguredRelease(taskID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	task, err := w.repo.GetTask(ctx, taskID)
	cancel()
	if err != nil {
		return
	}
	result := copyMap(task.Result)
	steps := releaseStepsFrom(result["releaseSteps"])
	commands := map[string]string{"git_commit": "WORKFLOW_RELEASE_GIT_COMMIT_CMD", "git_push": "WORKFLOW_RELEASE_GIT_PUSH_CMD", "git_merge": "WORKFLOW_RELEASE_GIT_MERGE_CMD", "build": "WORKFLOW_RELEASE_BUILD_CMD", "deploy": "WORKFLOW_RELEASE_DEPLOY_CMD", "notify": "WORKFLOW_RELEASE_NOTIFY_CMD"}
	for i := 1; i < len(steps); i++ {
		step := steps[i]
		if step["status"] == "success" || step["status"] == "skipped" {
			continue
		}
		id, _ := step["id"].(string)
		if isDeploymentStep(step) {
			if result["deploymentApproved"] != true {
				prepareAutomaticDeployment(result)
			}
			if result["deploymentLogID"] == nil {
				result["deploymentLogID"] = uuid.NewString()
			}
		}
		raw := strings.TrimSpace(os.Getenv(commands[id]))
		step["status"] = "running"
		step["startedAt"] = time.Now().UTC().Format(time.RFC3339)
		result["releaseSteps"] = steps
		if err := w.updateReleaseResult(taskID, result); err != nil {
			return
		}
		_ = w.appendReleaseEvent(taskID, "开始发布步骤："+fmt.Sprint(step["name"]))
		var operationErr error
		switch {
		case id == "git":
			var waiting bool
			waiting, operationErr = w.executeGitRelease(context.Background(), task, result, step)
			if waiting {
				task.Result = result
				saveCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := w.startReleaseConflict(withTrigger(saveCtx, "automatic", "workflow_advance", "release_conflict"), task, ""); err != nil {
					retryCtx, cancelRetry := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancelRetry()
					w.waitForReleaseConflict(retryCtx, task, err.Error())
				}
				return
			}
		case id == "deploy" && len(steps) == 3:
			task.Result = result
			operationErr = w.buildAndDeploy(task, result, step)
		case raw == "":
			operationErr = errors.New("缺少本机安全配置：" + commands[id])
		default:
			var args []string
			if id == "deploy" {
				args = releaseValue[[]string](result["deploymentArgs"])
			}
			run := runReleaseCommand
			if isDeploymentStep(step) || id == "notify" {
				run = func(ctx context.Context, cwd, command string, args ...string) error {
					return w.runDeploymentCommand(ctx, task.ID, result, step, cwd, command, args...)
				}
			}
			if err := run(context.Background(), task.RepositoryPath, raw, args...); err != nil {
				operationErr = errors.New("命令执行失败（详情未写入事件，避免泄露凭证）")
			}
		}
		if operationErr != nil {
			if isDeploymentStep(step) {
				delete(result, "deploymentApproved")
			}
			finishReleaseActivity(step, "failed")
			step["status"], step["error"] = "failed", operationErr.Error()
		} else {
			if id == "deploy" {
				delete(result, "deploymentApproved")
			}
			finishReleaseActivity(step, "success")
			step["status"], step["error"] = "success", ""
		}
		step["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
		result["releaseSteps"] = steps
		if step["status"] == "failed" {
			result["releaseStatus"] = "failed"
			_ = w.updateReleaseResult(taskID, result)
			_ = w.repo.SetStatus(context.Background(), taskID, "release_failed")
			_ = w.appendReleaseEvent(taskID, "发布步骤失败并已暂停："+fmt.Sprint(step["name"]))
			w.publishReleaseRefresh(taskID)
			return
		}
		if err := w.updateReleaseResult(taskID, result); err != nil {
			return
		}
		_ = w.appendReleaseEvent(taskID, "发布步骤完成："+fmt.Sprint(step["name"]))
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := w.completeRelease(ctx, task, result, steps); err != nil {
		log.Printf("complete release task_id=%s err=%v", taskID, err)
	}
}

func (w *Workflow) completeRelease(ctx context.Context, task domain.Task, result map[string]any, steps []map[string]any) error {
	delete(result, "deploymentApproved")
	result["releaseSteps"] = steps
	result["releaseStatus"] = "success"
	message := "发布步骤全部处理完毕，任务报告已生成"
	for _, phase := range releaseValue[[]string](result["skippedPhases"]) {
		if phase == "release" {
			result["releaseStatus"] = "skipped"
			message = "用户已跳过发布阶段，任务报告已生成"
			break
		}
	}
	result["report"] = map[string]any{"requirement": task.Description, "approvedPlan": result["approvedPlan"], "developmentSummary": result["developmentSummary"], "developmentReport": result["developmentReport"], "changes": result["changes"], "checks": result["checks"], "reviewSummary": result["reviewSummary"], "risks": result["risks"], "releaseSteps": steps, "skippedPhases": result["skippedPhases"], "completedAt": time.Now().UTC().Format(time.RFC3339)}
	if err := w.repo.SetPhaseAndResult(ctx, task.ID, "done", "completed", result); err != nil {
		return err
	}
	w.publishReleaseRefresh(task.ID)
	return w.repo.AppendEvent(ctx, task.ID, "release", message)
}

func (w *Workflow) updateReleaseResult(taskID string, result map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return w.repo.UpdateResult(ctx, taskID, result)
}
func (w *Workflow) appendReleaseEvent(taskID, message string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return w.repo.AppendEvent(ctx, taskID, "release", message)
}

func isDeploymentStep(step map[string]any) bool {
	return step["id"] == "build" || step["id"] == "deploy"
}

func prepareAutomaticDeployment(result map[string]any) {
	delete(result, "deploymentParameterCheck")
	delete(result, "deploymentParameterCheckPending")
	result["deploymentArgs"] = []string{}
	result["deploymentApproved"] = true
}

func (w *Workflow) waitForDeployment(ctx context.Context, id string, result map[string]any, steps []map[string]any, index int) error {
	step := steps[index]
	step["status"], step["error"], step["activity"] = "waiting_input", "", "等待选择部署执行方式"
	step["startedAt"], step["finishedAt"] = nil, nil
	result["releaseSteps"] = steps
	result["releaseStatus"] = "waiting_input"
	return w.repo.SetPhaseAndResult(ctx, id, "release", "waiting_user", result)
}

func (w *Workflow) approveDeployment(ctx context.Context, task domain.Task, action domain.ApprovalAction) error {
	if task.Status != "waiting_user" && task.Status != "release_failed" {
		return errors.New("当前任务未在等待构建与部署")
	}
	result := copyMap(task.Result)
	steps := releaseStepsFrom(result["releaseSteps"])
	for _, step := range steps {
		if step["status"] == "success" || step["status"] == "skipped" {
			continue
		}
		if !isDeploymentStep(step) || (step["status"] != "waiting_input" && step["status"] != "failed") {
			break
		}
		args := []string{}
		switch action.Action {
		case "retry":
			if step["status"] != "failed" {
				return errors.New("仅可重试失败的构建与部署步骤")
			}
			args = releaseValue[[]string](result["deploymentArgs"])
		case "deploy_with_args":
			if action.DeploymentArgs == nil || len(*action.DeploymentArgs) == 0 || strings.TrimSpace((*action.DeploymentArgs)[0]) == "" {
				return errors.New("请先填写启动命令或参数")
			}
			args = *action.DeploymentArgs
		}
		if err := applyDeploymentArgs(result, &args); err != nil {
			return err
		}
		if strings.TrimSpace(os.Getenv("WORKFLOW_RELEASE_DEPLOY_CMD")) == "" {
			if len(steps) != 3 {
				return errors.New("尚未配置部署命令 WORKFLOW_RELEASE_DEPLOY_CMD，任务仍在等待执行")
			}
			if _, err := w.talkinTestServices(ctx, task, args); err != nil {
				return err
			}
		}
		if step["status"] == "failed" {
			recordReleaseAttempt(result, []map[string]any{step})
			delete(result, "deploymentLogID")
		}
		delete(result, "deploymentParameterCheckPending")
		result["deploymentApproved"] = true
		if result["deploymentLogID"] == nil {
			result["deploymentLogID"] = uuid.NewString()
		}
		for _, deploymentStep := range steps {
			if isDeploymentStep(deploymentStep) && deploymentStep["status"] != "success" {
				delete(deploymentStep, "output")
				delete(deploymentStep, "outputTruncated")
				delete(deploymentStep, "outputMilestones")
				delete(deploymentStep, "outputMilestoneAt")
				delete(deploymentStep, "detailLogIncomplete")
				delete(deploymentStep, "progress")
			}
		}
		step["executionRequested"] = true
		step["status"], step["error"], step["activity"] = "pending", "", ""
		step["startedAt"], step["finishedAt"] = nil, nil
		result["releaseSteps"] = steps
		return w.beginGitRelease(ctx, task, result)
	}
	return errors.New("请先完成前面的发布步骤")
}

func applyDeploymentArgs(result map[string]any, args *[]string) error {
	if args == nil {
		return nil
	}
	if len(*args) > 32 {
		return errors.New("启动参数最多支持 32 项")
	}
	for _, arg := range *args {
		if len(arg) > 2048 || strings.ContainsRune(arg, 0) {
			return errors.New("启动参数过长或含非法字符")
		}
	}
	result["deploymentArgs"] = *args
	return nil
}

func (w *Workflow) buildAndDeploy(task domain.Task, result, step map[string]any) error {
	deploy := strings.TrimSpace(os.Getenv("WORKFLOW_RELEASE_DEPLOY_CMD"))
	if deploy == "" {
		host := strings.TrimSpace(os.Getenv("WORKFLOW_TALKIN_TEST_SSH_HOST"))
		if host == "" {
			host = "testserver"
		}
		return w.deployTalkinTest(task, result, step, host)
	}
	build := strings.TrimSpace(os.Getenv("WORKFLOW_RELEASE_BUILD_CMD"))
	if build != "" && result["releaseBuildComplete"] != true {
		setReleaseActivity(step, "构建")
		if err := w.updateReleaseResult(task.ID, result); err != nil {
			return err
		}
		if err := w.runDeploymentCommand(context.Background(), task.ID, result, step, task.RepositoryPath, build); err != nil {
			return errors.New("构建命令执行失败")
		}
		result["releaseBuildComplete"] = true
	}
	setReleaseActivity(step, "部署并检查服务")
	if err := w.updateReleaseResult(task.ID, result); err != nil {
		return err
	}
	if err := w.runDeploymentCommand(context.Background(), task.ID, result, step, task.RepositoryPath, deploy, releaseValue[[]string](result["deploymentArgs"])...); err != nil {
		return errors.New("部署命令执行失败，请检查启动参数和服务状态")
	}
	step["activity"] = "构建与部署完成"
	return nil
}

func runReleaseCommand(ctx context.Context, cwd, raw string, extraArgs ...string) error {
	return runReleaseCommandOutput(ctx, cwd, raw, io.Discard, extraArgs...)
}

func runReleaseCommandOutput(ctx context.Context, cwd, raw string, output io.Writer, extraArgs ...string) error {
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil || len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return errors.New("release command must be a JSON string array")
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, argv[0], append(argv[1:], extraArgs...)...)
	cmd.Dir = cwd
	cmd.Stdout = output
	cmd.Stderr = output
	return cmd.Run()
}

func apifoxReleaseInProgress(task domain.Task) bool {
	if task.Phase != "release" || task.ArchivedAt != nil || (task.Status != "running" && task.Status != "paused") {
		return false
	}
	steps := releaseStepsFrom(task.Result["releaseSteps"])
	return len(steps) > 0 && steps[0]["id"] == "update_apifox" && steps[0]["status"] == "running"
}

func (w *Workflow) failApifoxRelease(ctx context.Context, task domain.Task, message string) error {
	result := copyMap(task.Result)
	steps := releaseStepsFrom(result["releaseSteps"])
	finishReleaseActivity(steps[0], "failed")
	steps[0]["status"] = "failed"
	steps[0]["error"] = message
	steps[0]["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
	result["releaseSteps"] = steps
	result["releaseStatus"] = "failed"
	if err := w.repo.SetPhaseAndResult(ctx, task.ID, "release", "release_failed", result); err != nil {
		w.persistenceFailure(ctx, task.ID)
		return err
	}
	_ = w.repo.AppendEvent(ctx, task.ID, "release", message+"，后续发布步骤已暂停")
	return nil
}

func (w *Workflow) invalidEvent(ctx context.Context, id string) {
	_ = w.repo.SetStatus(ctx, id, "needs_review")
	_ = w.repo.AppendEvent(ctx, id, "error", "收到不适用于当前阶段的工作流事件，任务已暂停")
}
func (w *Workflow) persistenceFailure(ctx context.Context, id string) {
	_ = w.repo.SetStatus(ctx, id, "persistence_error")
	_ = w.repo.AppendEvent(ctx, id, "error", "工作流结果未能保存到 MySQL，任务已暂停")
}
