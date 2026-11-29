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
	"strings"
	"time"

	"github.com/google/uuid"
	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

type Workflow struct {
	repo                data.WorkflowStore
	conversationStreams *conversationHub
}

type PersistenceError struct {
	Err error
}

func (e *PersistenceError) Error() string { return "MySQL persistence failed: " + e.Err.Error() }
func (e *PersistenceError) Unwrap() error { return e.Err }

func New(repo data.WorkflowStore) *Workflow {
	return &Workflow{
		repo:                repo,
		conversationStreams: newConversationHub(),
	}
}

// RecoverPausedTasks runs at startup, before accepting new task requests.
func (w *Workflow) RecoverPausedTasks(ctx context.Context) error {
	tasks, err := w.repo.ListTasks(ctx)
	if err != nil {
		return err
	}
	for _, task := range tasks {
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

func (w *Workflow) Status(ctx context.Context) (domain.SystemStatus, error) {
	mysqlState := "online"
	if err := w.repo.Ping(ctx); err != nil {
		mysqlState = "error"
	}
	codexState := "available"
	bin := os.Getenv("CODEX_BIN")
	if bin == "" {
		bin = "codex"
	}
	if _, err := exec.LookPath(bin); err != nil {
		codexState = "unavailable"
	}
	return domain.SystemStatus{
		Connections: domain.ConnectionStatus{
			Apifox: "codex_mcp",
			Codex:  codexState,
			MySQL:  mysqlState,
		},
	}, nil
}

func (w *Workflow) Create(ctx context.Context, path, requirement, implementationApproach string) (domain.Task, error) {
	log.Printf("task create: stage=validate repository_path=%q", path)
	path = strings.TrimSpace(path)
	requirement = strings.TrimSpace(requirement)
	implementationApproach = strings.TrimSpace(implementationApproach)
	if path == "" || requirement == "" || implementationApproach == "" {
		log.Printf("task create: stage=validate failed reason=required_input_missing")
		return domain.Task{}, errors.New("仓库路径、需求和期望实现方式均为必填项")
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
	now := time.Now().UTC()
	result := map[string]any{"summary": "", "apiChange": false, "approvedPlan": "", "changes": []any{}, "checks": []any{}, "risks": []any{}, "releaseSteps": initialReleaseSteps(), "report": nil}
	task := domain.Task{
		ID:                     uuid.NewString(),
		Title:                  titleFromRequirement(requirement),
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
	if err := w.repo.CreateTask(ctx, task); err != nil {
		log.Printf("task create: task_id=%s stage=persist_task failed err=%v", task.ID, err)
		return domain.Task{}, &PersistenceError{
			Err: err,
		}
	}
	log.Printf("task create: task_id=%s stage=persist_task complete", task.ID)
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
			if err = codex.Send(thread, workflowPrompt("plan", initialPlanContext(requirement, implementationApproach)), w.callbacks(task.ID)); err != nil {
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
			}
		}
	}
	createdTask, err := w.repo.GetTask(ctx, task.ID)
	if err != nil {
		log.Printf("task create: task_id=%s stage=load_created_task failed err=%v", task.ID, err)
		return domain.Task{}, err
	}
	log.Printf("task create: task_id=%s stage=complete status=%s", task.ID, createdTask.Status)
	return createdTask, nil
}

func titleFromRequirement(requirement string) string {
	for _, line := range strings.Split(requirement, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 80 {
			return string(runes[:79]) + "…"
		}
		return line
	}
	return "新开发任务"
}

func initialPlanContext(requirement, approach string) string {
	return "需求：\n" + requirement + "\n\n用户期望的实现方式：\n" + approach
}

func initialReleaseSteps() []map[string]any {
	ids := []string{"update_apifox", "git_commit", "git_push", "git_merge", "build", "deploy", "notify"}
	names := []string{"更新 Apifox 文档", "Git 提交", "Git 推送", "Git 合并", "构建", "部署", "钉钉通知"}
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
	if task.Phase == "development" && run.remaining > 0 && !codex.IsActive(task.CodexThreadID) {
		run.remaining = 0
		return w.repo.SetStatus(ctx, id, "paused")
	}
	run.remaining = 0
	return codex.Cancel(task.CodexThreadID)
}

func (w *Workflow) ReleaseSessionLock(ctx context.Context, id string) error {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if task.CodexThreadID == "" {
		return errors.New("任务没有关联的 Codex 会话")
	}
	if codex.IsActive(task.CodexThreadID) {
		return errors.New("Codex 正在执行，暂时不能释放会话写入锁")
	}
	return codex.ReleaseThread(task.CodexThreadID)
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
	}
	return tasks, err
}
func (w *Workflow) Get(ctx context.Context, id string) (domain.Task, error) {
	task, err := w.repo.GetTask(ctx, id)
	return withExecutionState(task), err
}

func withExecutionState(task domain.Task) domain.Task {
	task.CodexActive = codex.IsActive(task.CodexThreadID)
	return normalizeExecutionState(task)
}

func normalizeExecutionState(task domain.Task) domain.Task {
	if task.CodexActive && task.Status != "archived" && task.ArchivedAt == nil && task.Status != "persistence_error" && task.Approval == nil && task.Status != "waiting_approval" {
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
	replay, updates, cancel := w.conversationStreams.subscribe(id)
	if len(replay) > 0 {
		replay[0].Completed = !codex.IsActive(task.CodexThreadID)
	}
	return replay, updates, cancel, nil
}

// SetArchived changes the workbench status without signaling Codex or interrupting its process.
func (w *Workflow) SetArchived(ctx context.Context, id string, archived bool) error {
	run := w.conversationStreams.developmentRun(id)
	run.mu.Lock()
	defer run.mu.Unlock()
	if _, err := w.repo.GetTask(ctx, id); err != nil {
		return err
	}
	if err := w.repo.SetArchived(ctx, id, archived); err != nil {
		return err
	}
	if archived {
		run.remaining = 0
	}
	return nil
}

func (w *Workflow) Send(ctx context.Context, id, message string, options codex.TurnOptions) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("指令不能为空")
	}
	run := w.conversationStreams.developmentRun(id)
	run.mu.Lock()
	defer run.mu.Unlock()
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status == "archived" {
		return errors.New("任务已归档，请先恢复后再发送指令")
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
	if phase != "plan" && phase != planQAPhase && phase != "development" && phase != developmentPlanPhase && phase != "dev_review" {
		return errors.New("当前阶段不接受普通消息；可在方案讨论、开发和开发结果审核阶段发送引导")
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
	var snapshot string
	if phase == "development" {
		prompt = developmentPrompt(task, message)
		snapshot = w.developmentSnapshot(id)
	}
	if err := codex.SendWithOptions(task.CodexThreadID, prompt, w.callbacks(id), options); err != nil {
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
	action.Action = strings.TrimSpace(action.Action)
	action.Comment = strings.TrimSpace(action.Comment)
	if task.CodexThreadID == "" && action.Action != "confirm" {
		return errors.New("任务没有可继续的 Codex 会话")
	}
	if task.Status == "archived" || task.ArchivedAt != nil {
		return errors.New("任务已归档，请先恢复后再审批")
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
			instructions, _, _ := strings.Cut(messages[i].Text, "\nUser request or context:\n")
			if strings.Contains(instructions, "\nPhase: "+planQAPhase+".") {
				return errors.New("默认问答无法提交方案，请切回 Plan 模式")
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
			result := copyMap(task.Result)
			result["approvedPlan"] = result["summary"]
			if err = w.repo.UpdateResult(ctx, id, result); err != nil {
				return err
			}
			if err = w.repo.CompleteApproval(ctx, approval.ID, id, "approved", action.Comment, "development", "running"); err != nil {
				return err
			}
			task.Result = result
			prompt := developmentPrompt(task, "请立即开始实现已审核方案。")
			snapshot := w.developmentSnapshot(id)
			if err = codex.SendWithOptions(task.CodexThreadID, prompt, w.callbacks(id), options); err != nil {
				_ = w.repo.SetStatus(ctx, id, "codex_error")
				_ = w.repo.AppendEvent(ctx, id, "error", "方案已通过，启动 Codex 开发回合失败，可发送消息继续")
				return err
			}
			run.start(snapshot)
			return nil
		case "request_changes":
			if action.Comment == "" {
				return errors.New("请填写方案修改意见")
			}
			if err = w.repo.CompleteApproval(ctx, approval.ID, id, "changes_requested", action.Comment, "plan", "running"); err != nil {
				return err
			}
			w.conversationStreams.markPlanTurn(id)
			prompt := workflowPrompt("plan", "请根据以下审核意见调整方案：\n"+action.Comment+"\n\n调整完成后请输出完整新版方案，并在末尾发出 plan_ready 事件以重新提交审核。")
			if err = codex.SendWithOptions(task.CodexThreadID, prompt, w.callbacks(id), options); err != nil {
				w.conversationStreams.clearPlanTurn(id)
				_ = w.repo.SetStatus(ctx, id, "waiting_user")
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
		if err = w.repo.SetPhase(ctx, id, "code_review", "running"); err != nil {
			return err
		}
		prompt := workflowPrompt("code_review", "请审查本任务当前代码差异。需求：\n"+task.Description)
		return codex.SendWithOptions(task.CodexThreadID, prompt, w.callbacks(id), options)
	case "risk_review":
		result := copyMap(task.Result)
		risks := risksFrom(result)
		switch action.Action {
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
				return codex.Send(task.CodexThreadID, workflowPrompt("fix", fmt.Sprintf("风险 %s：%s\n位置：%s\n影响：%s\n整改要求：%s", action.RiskID, riskTitle(risks, action.RiskID), riskLocation(risks, action.RiskID), riskImpact(risks, action.RiskID), action.Comment)), w.callbacks(id))
			}
			return nil
		case "confirm":
			for _, risk := range risks {
				if risk.Status != "accepted" && risk.Status != "fixed" {
					return errors.New("仍有未接受或未完成整改的风险项")
				}
			}
			if err = w.repo.SetPhase(ctx, id, "release", "running"); err != nil {
				return err
			}
			return w.beginRelease(ctx, task, result)
		default:
			return errors.New("风险审核操作仅支持 accept、fix 或 confirm")
		}
	case "release":
		if action.Action != "retry" || task.Status != "release_failed" {
			return errors.New("发布暂停时仅支持 retry")
		}
		result := copyMap(task.Result)
		steps := releaseStepsFrom(result["releaseSteps"])
		failed := -1
		for i := range steps {
			if steps[i]["status"] == "failed" {
				failed = i
				break
			}
		}
		if failed < 0 {
			return errors.New("未找到失败的发布步骤")
		}
		steps[failed]["status"] = "pending"
		steps[failed]["error"] = ""
		steps[failed]["startedAt"] = nil
		steps[failed]["finishedAt"] = nil
		result["releaseSteps"] = steps
		result["releaseStatus"] = "running"
		if err = w.repo.UpdateResult(ctx, id, result); err != nil {
			return err
		}
		if err = w.repo.SetStatus(ctx, id, "running"); err != nil {
			return err
		}
		if failed == 0 {
			if err = codex.Send(task.CodexThreadID, workflowPrompt("release_apifox", "工作台发布重试指令：\n"+fmt.Sprint(result["approvedPlan"])), w.callbacks(id)); err != nil {
				return err
			}
			return nil
		}
		go w.executeConfiguredRelease(id)
		return nil
	default:
		return errors.New("当前阶段不需要审批操作")
	}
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
			task, err := w.repo.GetTask(ctx, taskID)
			if err != nil || codex.IsActive(task.CodexThreadID) {
				return
			}
			if task.Status == "running" {
				_ = w.repo.SetStatus(ctx, taskID, "paused")
			}
			_ = w.repo.AppendEvent(ctx, taskID, "system", "Codex 进程已退出，发送消息以恢复")
			w.conversationStreams.publish(taskID, ConversationUpdate{Type: "process_exited", Text: "Codex 进程已退出，发送消息以恢复"})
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
			if (turn.Phase == "development" || turn.Phase == "dev_review") && turn.Status == "completed" {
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
				Type:   "turn_completed",
				Status: turn.Status,
				Text:   turn.Summary,
			})
			if turn.Status != "interrupted" && !readyPlan && turn.Phase != planQAPhase {
				w.handleTurn(taskID, turn)
			}
		},
	}
}

func (w *Workflow) handleTurn(taskID string, turn codex.TurnResult) {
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
	if (task.Phase == "plan" || task.Phase == "plan_review") && (task.Approval != nil || task.Status == "waiting_approval") {
		return
	}
	if codex.IsActive(task.CodexThreadID) {
		log.Printf("ignore earlier turn completion while new turn is active: task_id=%s", taskID)
		return
	}
	if turn.Error != "" || turn.Status != "completed" {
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
		if task.Phase == "plan" || task.Phase == "dev_review" {
			if task.Phase == "plan" && w.conversationStreams.beginPlanContinuation(taskID) {
				prompt := "请完成 Plan 讨论并给出方案。优先使用用户已提供的信息和合理、明确标注的假设，不要继续泛泛分析、只复述当前进度或承诺稍后调查；必要的仓库检查请现在完成。通常此时应在可见回复中写出完整开发方案（现状与依据、推荐设计、实施步骤、取舍和风险），并以 plan_ready 事件结束。只有缺少会改变方案的关键事实且无法安全作出假设时，才使用原生 request_user_input 提出具体问题。"
				if sendErr := codex.Send(task.CodexThreadID, workflowPrompt("plan", prompt), w.callbacks(taskID)); sendErr != nil {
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
				prompt := "请继续当前 Plan 分析。仓库检查或代码阅读可能尚未完成；先完成必要调查并整理结论，不要因为已输出状态标记就结束。调查完成后，在普通可见回复中写出完整方案，包括现状与依据、推荐设计、实施步骤、取舍和风险，最后再输出 plan_ready 事件。"
				if err = codex.Send(task.CodexThreadID, workflowPrompt("plan", prompt), w.callbacks(taskID)); err != nil {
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
		if err = w.savePlanForReview(ctx, task, event, planText); err != nil {
			_ = w.repo.AppendEvent(ctx, taskID, "error", "创建方案审批记录失败："+err.Error())
			w.persistenceFailure(ctx, taskID)
		}
	case "development_revision_requested":
		if task.Phase != "dev_review" || turn.Phase != "dev_review" {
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
		result := copyMap(task.Result)
		run.remaining = 0
		delete(result, "developmentCheckpoint")
		applyCompletedRevision(result, event.RevisedPlan)
		result["developmentSummary"] = event.Summary
		result["developmentReport"] = developmentReport(event)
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
		result["checks"] = event.Checks
		for i := range event.Risks {
			if event.Risks[i].ID == "" {
				event.Risks[i].ID = uuid.NewString()
			}
			if event.Risks[i].Status == "" {
				event.Risks[i].Status = "pending"
			}
		}
		result["risks"] = event.Risks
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
		result := copyMap(task.Result)
		result["fixSummary"] = event.Summary
		result["developmentSummary"] = event.Summary
		result["developmentReport"] = developmentReport(event)
		if event.Changes != nil {
			result["changes"] = event.Changes
		}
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
	case "apifox_updated":
		if task.Phase != "release" {
			w.invalidEvent(ctx, taskID)
			return
		}
		result := copyMap(task.Result)
		steps := releaseStepsFrom(result["releaseSteps"])
		if len(steps) > 0 {
			steps[0]["status"] = "success"
			steps[0]["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
		}
		result["releaseSteps"] = steps
		_ = w.repo.AppendEvent(ctx, taskID, "release", "Apifox 文档更新完成")
		if err = w.repo.UpdateResult(ctx, taskID, result); err != nil {
			w.persistenceFailure(ctx, taskID)
			return
		}
		if err = w.beginGitRelease(ctx, task, result); err != nil {
			w.persistenceFailure(ctx, taskID)
		}
	default:
		w.invalidEvent(ctx, taskID)
	}
}

func (w *Workflow) savePlanForReview(ctx context.Context, task domain.Task, event workflowEvent, plan string) error {
	result := copyMap(task.Result)
	delete(result, "planOutputRetry")
	result["summary"] = plan
	result["apiChange"] = event.APIChange
	return w.repo.CreateApproval(ctx, domain.Approval{
		ID:     uuid.NewString(),
		TaskID: task.ID,
		Phase:  "plan",
		Type:   "plan",
		Status: "pending",
		Reason: event.Summary,
	}, result, task.Status)
}

func (w *Workflow) beginRelease(ctx context.Context, task domain.Task, result map[string]any) error {
	steps := initialReleaseSteps()
	apiChange, _ := result["apiChange"].(bool)
	if apiChange {
		steps[0]["status"] = "running"
		steps[0]["startedAt"] = time.Now().UTC().Format(time.RFC3339)
		result["releaseSteps"] = steps
		if err := w.repo.UpdateResult(ctx, task.ID, result); err != nil {
			return err
		}
		if err := w.repo.SetStatus(ctx, task.ID, "running"); err != nil {
			return err
		}
		if err := codex.Send(task.CodexThreadID, workflowPrompt("release_apifox", "工作台自动发布指令：\n"+fmt.Sprint(result["approvedPlan"])), w.callbacks(task.ID)); err != nil {
			steps[0]["status"] = "failed"
			steps[0]["error"] = "Codex Apifox MCP 调用失败：" + err.Error()
			result["releaseSteps"] = steps
			_ = w.repo.UpdateResult(ctx, task.ID, result)
			_ = w.repo.SetStatus(ctx, task.ID, "release_failed")
			return err
		}
		return w.repo.AppendEvent(ctx, task.ID, "release", "等待 Codex 返回 Apifox 文档更新结果")
	}
	steps[0]["status"] = "skipped"
	result["releaseSteps"] = steps
	return w.beginGitRelease(ctx, task, result)
}

func (w *Workflow) beginGitRelease(ctx context.Context, task domain.Task, result map[string]any) error {
	steps := releaseStepsFrom(result["releaseSteps"])
	result["releaseSteps"] = steps
	result["releaseStatus"] = "running"
	if err := w.repo.UpdateResult(ctx, task.ID, result); err != nil {
		return err
	}
	if err := w.repo.SetStatus(ctx, task.ID, "running"); err != nil {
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
		raw := strings.TrimSpace(os.Getenv(commands[id]))
		step["status"] = "running"
		step["startedAt"] = time.Now().UTC().Format(time.RFC3339)
		result["releaseSteps"] = steps
		if err := w.updateReleaseResult(taskID, result); err != nil {
			return
		}
		_ = w.appendReleaseEvent(taskID, "开始发布步骤："+fmt.Sprint(step["name"]))
		if raw == "" {
			step["status"] = "failed"
			step["error"] = "缺少本机安全配置：" + commands[id]
		} else if err := runReleaseCommand(context.Background(), task.RepositoryPath, raw); err != nil {
			step["status"] = "failed"
			step["error"] = "命令执行失败（详情未写入事件，避免泄露凭证）"
		} else {
			step["status"] = "success"
			step["error"] = ""
		}
		step["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
		result["releaseSteps"] = steps
		if step["status"] == "failed" {
			result["releaseStatus"] = "failed"
			_ = w.updateReleaseResult(taskID, result)
			_ = w.repo.SetStatus(context.Background(), taskID, "release_failed")
			_ = w.appendReleaseEvent(taskID, "发布步骤失败并已暂停："+fmt.Sprint(step["name"]))
			return
		}
		if err := w.updateReleaseResult(taskID, result); err != nil {
			return
		}
		_ = w.appendReleaseEvent(taskID, "发布步骤完成："+fmt.Sprint(step["name"]))
	}
	result["releaseStatus"] = "success"
	result["report"] = map[string]any{"requirement": task.Description, "approvedPlan": result["approvedPlan"], "developmentSummary": result["developmentSummary"], "changes": result["changes"], "checks": result["checks"], "reviewSummary": result["reviewSummary"], "risks": result["risks"], "releaseSteps": steps, "completedAt": time.Now().UTC().Format(time.RFC3339)}
	if err := w.updateReleaseResult(taskID, result); err != nil {
		return
	}
	_ = w.repo.SetPhase(context.Background(), taskID, "done", "completed")
	_ = w.appendReleaseEvent(taskID, "发布步骤全部完成，任务报告已生成")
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

func runReleaseCommand(ctx context.Context, cwd, raw string) error {
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil || len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return errors.New("release command must be a JSON string array")
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func (w *Workflow) failApifoxRelease(ctx context.Context, task domain.Task, message string) {
	result := copyMap(task.Result)
	steps := releaseStepsFrom(result["releaseSteps"])
	steps[0]["status"] = "failed"
	steps[0]["error"] = message
	steps[0]["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
	result["releaseSteps"] = steps
	result["releaseStatus"] = "failed"
	if err := w.repo.UpdateResult(ctx, task.ID, result); err != nil {
		w.persistenceFailure(ctx, task.ID)
		return
	}
	_ = w.repo.SetStatus(ctx, task.ID, "release_failed")
	_ = w.repo.AppendEvent(ctx, task.ID, "release", message+"，后续发布步骤已暂停")
}

func (w *Workflow) invalidEvent(ctx context.Context, id string) {
	_ = w.repo.SetStatus(ctx, id, "needs_review")
	_ = w.repo.AppendEvent(ctx, id, "error", "收到不适用于当前阶段的工作流事件，任务已暂停")
}
func (w *Workflow) persistenceFailure(ctx context.Context, id string) {
	_ = w.repo.SetStatus(ctx, id, "persistence_error")
	_ = w.repo.AppendEvent(ctx, id, "error", "工作流结果未能保存到 MySQL，任务已暂停")
}
