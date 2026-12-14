package service

import (
	"context"
	"testing"
	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

type recoveryStore struct {
	data.WorkflowStore
	tasks    []domain.Task
	statuses map[string]string
	task     *domain.Task
}

func (s *recoveryStore) ListTasks(context.Context) ([]domain.Task, error) { return s.tasks, nil }
func (s *recoveryStore) SetPhase(_ context.Context, id, phase, status string) error {
	s.statuses[id] = status
	if s.task != nil && s.task.ID == id {
		s.task.Phase, s.task.Status = phase, status
	}
	return nil
}
func (s *recoveryStore) SetStatus(_ context.Context, id, status string) error {
	s.statuses[id] = status
	return nil
}
func (s *recoveryStore) SetPhaseAndResult(_ context.Context, id, phase, status string, result map[string]any) error {
	s.statuses[id] = status
	if s.task != nil && s.task.ID == id {
		s.task.Phase, s.task.Status, s.task.Result = phase, status, result
	}
	return nil
}
func (s *recoveryStore) UpdateResult(_ context.Context, id string, result map[string]any) error {
	if s.task != nil && s.task.ID == id {
		s.task.Result = result
	}
	return nil
}

func (s *recoveryStore) AppendEvent(context.Context, string, string, string) error { return nil }
func (s *recoveryStore) GetTask(_ context.Context, id string) (domain.Task, error) {
	if s.task != nil {
		return *s.task, nil
	}
	return domain.Task{ID: id, Phase: "development", Status: "running"}, nil
}

func TestDefaultQuestionAnswerDoesNotTriggerPlanReview(t *testing.T) {
	for _, status := range []string{"running", "waiting_approval"} {
		t.Run(status, func(t *testing.T) {
			store := &recoveryStore{
				statuses: map[string]string{},
				task: &domain.Task{
					ID:     "task",
					Phase:  "plan",
					Status: status,
				},
			}
			workflow := New(store)
			workflow.conversationStreams.markPlanTurn("task")
			_, updates, cancel := workflow.conversationStreams.subscribe("task")
			defer cancel()
			workflow.callbacks("task").OnTurnCompleted(codex.TurnResult{
				Phase:  planQAPhase,
				Status: "completed",
				Text:   "答复正文\nWORKFLOW_EVENT: {\"type\":\"plan_ready\"}",
			})
			if update := <-updates; update.Type != "turn_completed" {
				t.Fatalf("unexpected update: %+v", update)
			}
			want := ""
			if status == "running" {
				want = "waiting_user"
			}
			if got := store.statuses["task"]; got != want {
				t.Fatalf("stored status = %q, want %q", got, want)
			}
		})
	}
}

func TestRecoverOnlyOrphanedRunningCodexTasks(t *testing.T) {
	store := &recoveryStore{statuses: map[string]string{}, tasks: []domain.Task{
		{ID: "orphan", Status: "running", Phase: "development"},
		{ID: "release", Status: "running", Phase: "release"},
		{ID: "approval", Status: "waiting_approval", Phase: "plan_review"},
		{ID: "archive", Status: "archived", Phase: "development"},
	}}
	if err := New(store).RecoverPausedTasks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.statuses) != 1 || store.statuses["orphan"] != "paused" {
		t.Fatalf("unexpected changes: %+v", store.statuses)
	}
}

func TestActiveTurnOverridesStalePausedStatus(t *testing.T) {
	for _, status := range []string{"paused", "waiting_user", "codex_error"} {
		task := normalizeExecutionState(domain.Task{Status: status, CodexActive: true})
		if task.Status != "running" {
			t.Fatalf("active task still %q", task.Status)
		}
	}
	paused := normalizeExecutionState(domain.Task{Status: "paused", CodexActive: false})
	if paused.Status != "paused" {
		t.Fatal("idle paused task changed")
	}
	for _, status := range []string{"archived", "persistence_error", "waiting_approval"} {
		task := normalizeExecutionState(domain.Task{Status: status, CodexActive: true})
		if task.Status != status {
			t.Fatalf("overrode protected status %q", status)
		}
	}
}
func TestInterruptedTurnIsSavedBeforeCompletionNotification(t *testing.T) {
	store := &recoveryStore{statuses: map[string]string{}}
	workflow := New(store)
	_, updates, cancel := workflow.conversationStreams.subscribe("task")
	defer cancel()
	workflow.callbacks("task").OnTurnCompleted(codex.TurnResult{Status: "interrupted"})
	update := <-updates
	if update.Type != "turn_completed" || store.statuses["task"] != "paused" {
		t.Fatalf("status not saved before completion: %+v %+v", update, store.statuses)
	}
}

func TestDevelopmentReplyWithoutCompletionEventWaitsForUser(t *testing.T) {
	store := &recoveryStore{statuses: map[string]string{}}
	workflow := New(store)
	workflow.handleTurn("task", codex.TurnResult{
		Phase:  "development",
		Status: "completed",
		Text:   "请提供内部 AID 名单。",
	})
	if got := store.statuses["task"]; got != "waiting_user" {
		t.Fatalf("stored status = %q, want waiting_user", got)
	}
}

func TestDevelopmentPlanDiscussionDoesNotCompleteDevelopment(t *testing.T) {
	store := &recoveryStore{statuses: map[string]string{}}
	New(store).handleTurn("task", codex.TurnResult{
		Phase:  developmentPlanPhase,
		Status: "completed",
		Text:   "边界讨论\nWORKFLOW_EVENT: {\"type\":\"development_complete\"}",
	})
	if got := store.statuses["task"]; got != "waiting_user" {
		t.Fatalf("stored status = %q, want waiting_user", got)
	}
}

func TestDevelopmentCompletionUsesActualAPIChange(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		field     string
		changes   string
		planned   bool
		wantAPI   bool
		wantPhase string
	}{
		{"missing apiChange", "", "", false, false, "development"},
		{"null apiChange", `,"apiChange":null`, "", false, false, "development"},
		{"missing changes", `,"apiChange":true`, "", false, false, "development"},
		{"changed", `,"apiChange":true`, `,"changes":[{"file":"workflow.go","summary":"更新流程"}]`, false, true, "dev_review"},
		{"unchanged", `,"apiChange":false`, `,"changes":[{"file":"workflow.go","summary":"更新流程"}]`, true, false, "dev_review"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			task := &domain.Task{ID: "task", Phase: "development", Status: "running", Result: map[string]any{"apiChange": scenario.planned}}
			store := &recoveryStore{statuses: map[string]string{}, task: task}
			New(store).handleTurn(task.ID, codex.TurnResult{
				Phase: "development", Status: "completed",
				Text: "开发结果\nWORKFLOW_EVENT: " + `{"type":"development_complete","summary":"开发完成"` + scenario.field + scenario.changes + "}",
			})
			if task.Phase != scenario.wantPhase || task.Result["apiChange"] != scenario.wantAPI {
				t.Fatalf("phase=%q apiChange=%v, want %q and %v", task.Phase, task.Result["apiChange"], scenario.wantPhase, scenario.wantAPI)
			}
			if scenario.wantPhase == "dev_review" && len(releaseValue[[]change](task.Result["releaseChanges"])) != 1 {
				t.Fatalf("completion lost its release file manifest: %+v", task.Result["releaseChanges"])
			}
		})
	}
}

func TestNoChangeSplitDevelopmentCanEnterReviewWhenRepositoryIsClean(t *testing.T) {
	repo := t.TempDir()
	gitTestInit(t, repo, true)
	gitTestRun(t, repo, "switch", "-c", "feat-split")
	split := sampleSplit()
	task := &domain.Task{
		ID: "task", RepositoryPath: repo, Phase: "development", Status: "running",
		Result: map[string]any{splitKey: split, "developmentBranch": "feat-split"},
	}
	store := &recoveryStore{statuses: map[string]string{}, task: task}
	New(store).handleTurn(task.ID, codex.TurnResult{
		Phase: "development", Status: "completed",
		Text: "本项复用现有实现，无代码改动。\nWORKFLOW_EVENT: {\"type\":\"development_complete\",\"summary\":\"本项无需修改\",\"apiChange\":false,\"changes\":[]}",
	})
	if task.Phase != "dev_review" || len(releaseValue[[]change](task.Result["changes"])) != 0 {
		t.Fatalf("clean no-change split item should enter review with an empty manifest: phase=%q changes=%v", task.Phase, task.Result["changes"])
	}
}

func TestTerminatedApifoxReleaseCanBeRetried(t *testing.T) {
	for _, trigger := range []string{"startup", "process exit", "interrupted turn"} {
		t.Run(trigger, func(t *testing.T) {
			steps := initialReleaseSteps()
			steps[0]["status"] = "running"
			steps[0]["progress"] = []releaseProgress{{Label: "更新已有接口文档", Status: "running"}}
			task := &domain.Task{ID: "task", Phase: "release", Status: "running", Result: map[string]any{"releaseSteps": steps}}
			if trigger == "startup" {
				task.Status = "paused"
			}
			store := &recoveryStore{statuses: map[string]string{}, task: task, tasks: []domain.Task{*task}}
			workflow := New(store)
			switch trigger {
			case "startup":
				if err := workflow.RecoverPausedTasks(context.Background()); err != nil {
					t.Fatal(err)
				}
			case "process exit":
				workflow.callbacks(task.ID).OnExited()
			case "interrupted turn":
				workflow.handleTurn(task.ID, codex.TurnResult{Phase: releaseApifoxPhase, Status: "interrupted"})
			}
			step := releaseStepsFrom(task.Result["releaseSteps"])[0]
			if task.Status != "release_failed" || step["status"] != "failed" || step["finishedAt"] == nil {
				t.Fatalf("unexpected release state: %s, %+v", task.Status, step)
			}
			if progress := releaseValue[[]releaseProgress](step["progress"]); len(progress) != 1 || progress[0].Status != "failed" {
				t.Fatalf("unexpected Apifox progress: %+v", progress)
			}
		})
	}
}

func TestLegacyDeploymentChoiceValidatesManualArguments(t *testing.T) {
	t.Setenv("WORKFLOW_RELEASE_DEPLOY_CMD", "")
	steps := initialReleaseSteps()
	steps[0]["status"], steps[1]["status"] = "success", "success"
	task := &domain.Task{ID: "task", Phase: "release", Status: "running", Result: map[string]any{"releaseSteps": steps}}
	store := &recoveryStore{statuses: map[string]string{}, task: task}
	workflow := New(store)
	if err := workflow.waitForDeployment(context.Background(), task.ID, task.Result, steps, 2); err != nil {
		t.Fatal(err)
	}
	deploy := releaseStepsFrom(task.Result["releaseSteps"])[2]
	if task.Status != "waiting_user" || deploy["status"] != "waiting_input" || deploy["error"] != "" {
		t.Fatalf("unexpected deployment gate: %s, %+v", task.Status, deploy)
	}
	if err := workflow.approveDeployment(context.Background(), *task, domain.ApprovalAction{Action: "deploy_with_args"}); err == nil {
		t.Fatal("parameterized deployment accepted without parameters")
	}
	if err := workflow.approveDeployment(context.Background(), *task, domain.ApprovalAction{Action: "deploy_default"}); err == nil {
		t.Fatal("deployment accepted without a configured command")
	}
	if task.Status != "waiting_user" {
		t.Fatalf("invalid input changed the task status: %s", task.Status)
	}
}

func TestReleaseQAPreservesDeploymentGate(t *testing.T) {
	task := &domain.Task{ID: "task", Phase: "release", Status: "waiting_user", CodexActive: true}
	if !canDiscussRelease(*task) || normalizeExecutionState(*task).Status != "waiting_user" {
		t.Fatal("release question must not change the visible deployment gate")
	}
	store := &recoveryStore{statuses: map[string]string{}, task: task}
	w := New(store)
	for _, status := range []string{"completed", "interrupted", "failed"} {
		w.handleTurn(task.ID, codex.TurnResult{Phase: releaseQAPhase, Status: status, Text: "WORKFLOW_EVENT: {\"type\":\"apifox_updated\"}"})
	}
	if len(store.statuses) != 0 {
		t.Fatalf("release question changed workflow state: %+v", store.statuses)
	}
	task.CodexThreadID, task.Status = "test-thread", "running"
	if err := w.Send(context.Background(), task.ID, "发布进度？", codex.TurnOptions{}); err == nil {
		t.Fatal("normal questions should wait while a release operation runs")
	}
}

func TestCompletedTaskCanDiscussReleaseWithoutChangingStatus(t *testing.T) {
	task := domain.Task{Phase: "done", Status: "completed", CodexActive: true}
	if !canDiscussRelease(task) || normalizeExecutionState(task).Status != "completed" {
		t.Fatal("completed task should allow release questions and retain its completed status")
	}
	task.Status = "archived"
	if canDiscussRelease(task) {
		t.Fatal("archived task should require restoration before sending questions")
	}
}

func TestConversationCannotBypassActiveReleaseState(t *testing.T) {
	task := &domain.Task{ID: "task", Phase: "release", Status: "running", CodexThreadID: "test-thread"}
	w := New(&recoveryStore{task: task})
	err := w.Send(context.Background(), task.ID, "检查测试服", codex.TurnOptions{})
	if err == nil || task.Status != "running" {
		t.Fatalf("conversation bypassed release state: status=%q, err=%v", task.Status, err)
	}
}

func TestManuallySkippingLastReleaseStepCompletesTask(t *testing.T) {
	steps := initialReleaseSteps()
	steps[0]["status"], steps[1]["status"], steps[2]["status"] = "skipped", "success", "waiting_input"
	task := &domain.Task{ID: "task", Phase: "release", Status: "waiting_user", Result: map[string]any{"releaseSteps": steps}}
	w := New(&recoveryStore{task: task, statuses: map[string]string{}})
	action := domain.ApprovalAction{Action: "skip_release_step", ReleaseStepID: "git"}
	if err := w.Approve(context.Background(), task.ID, action, codex.TurnOptions{}); err == nil || task.Status != "waiting_user" {
		t.Fatal("a stale confirmation must not skip the current step")
	}
	action.ReleaseStepID = "deploy"
	if err := w.Approve(context.Background(), task.ID, action, codex.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	deploy := releaseStepsFrom(task.Result["releaseSteps"])[2]
	if task.Phase != "done" || task.Status != "completed" || deploy["status"] != "skipped" || deploy["skipReason"] == nil {
		t.Fatalf("unexpected completion: phase=%q status=%q step=%v", task.Phase, task.Status, deploy)
	}
}

func TestCompletedTaskReopensOnlyForAnExplicitRevisionEvent(t *testing.T) {
	steps := initialReleaseSteps()
	steps[0]["status"], steps[1]["status"], steps[2]["status"] = "skipped", "success", "success"
	steps[2]["output"] = "部署日志"
	task := domain.Task{Phase: "done", Status: "completed", Result: map[string]any{
		"deploymentRepairReviewSkipped": true, "deploymentArgs": []string{"system-tag-backfill"},
		"releaseGitRepositories": []string{"old"}, "releaseStatus": "success",
		"deploymentLogID": "log", "apiChange": true, "releaseSteps": steps,
	}}
	prose := codex.TurnResult{Phase: completedQAPhase, Status: "completed", Text: "这里是排查说明。"}
	if summary := completedRevisionRequest(task, prose); summary != "" {
		t.Fatalf("ordinary question reopened development: %q", summary)
	}
	turn := codex.TurnResult{Phase: completedQAPhase, Status: "completed", Text: `WORKFLOW_EVENT: {"type":"development_revision_requested","summary":"修复分页错误"}`}
	summary := completedRevisionRequest(task, turn)
	if summary != "修复分页错误" {
		t.Fatalf("explicit revision was not accepted: %q", summary)
	}
	turn.Status = "interrupted"
	if completedRevisionRequest(task, turn) != "" {
		t.Fatal("an interrupted turn must not reopen development")
	}
	result := developmentRevisionResult(task, summary)
	for _, key := range []string{"deploymentRepairReviewSkipped", "deploymentArgs", "releaseGitRepositories", "releaseStatus"} {
		if result[key] != nil {
			t.Fatalf("reopened development reused old release state: %s", key)
		}
	}
	if result["postCompletionRevision"] != true || result["apiChange"] != false || result["deploymentLogID"] != nil {
		t.Fatalf("unexpected new development result: %+v", result)
	}
	archiveReleaseRound(result)
	rounds := releaseValue[[]releaseRound](result["releaseRounds"])
	if len(rounds) != 1 || rounds[0].LogID != "log" || len(rounds[0].Steps) != 3 || rounds[0].Steps[2]["output"] != "部署日志" {
		t.Fatalf("unexpected archived release rounds: %+v", rounds)
	}
}
