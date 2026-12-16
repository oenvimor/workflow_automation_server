package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

func TestDevelopmentContinuationAllowsProgressUpToSafetyLimit(t *testing.T) {
	hub := newConversationHub()
	run := hub.developmentRun("develop")
	run.start("baseline")
	for want := 1; want <= maxDevelopmentContinuations+1; want++ {
		if got, progressed := run.takeContinuation(fmt.Sprint(want)); !progressed || got != 1 {
			t.Fatalf("continuation %d = %d, progress=%v", want, got, progressed)
		}
	}
	if got, _ := hub.developmentRun("other").takeContinuation("other"); got != 0 {
		t.Fatal("a different task inherited the budget")
	}
}

func TestDevelopmentContinuationStopsOnRepeatedWorktree(t *testing.T) {
	var run developmentRun
	run.start("baseline")
	for i, snapshot := range []string{"baseline", "implementation", "baseline"} {
		expected := i + 1
		if i > 0 {
			expected = i
		}
		if attempt, progress := run.takeContinuation(snapshot); attempt != expected || progress != (i == 1) {
			t.Fatalf("turn %d: continuation=%d progress=%v", i+1, attempt, progress)
		}
	}
	if attempt, progress := run.takeContinuation("implementation"); attempt != 3 || progress {
		t.Fatalf("repeating an earlier worktree should stop: continuation=%d progress=%v", attempt, progress)
	}
}

func TestDevelopmentSnapshotTracksEditsWithinNestedRepository(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "child")
	if err := os.Mkdir(repo, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, repo, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	w := New(&recoveryStore{task: &domain.Task{ID: "task", RepositoryPath: root}})
	original := w.developmentSnapshot("task")
	path := filepath.Join(repo, "source.go")
	if err := os.WriteFile(path, []byte("package a"), 0644); err != nil {
		t.Fatal(err)
	}
	first := w.developmentSnapshot("task")
	if err := os.WriteFile(path, []byte("package b"), 0644); err != nil {
		t.Fatal(err)
	}
	second := w.developmentSnapshot("task")
	if original == "" || first == "" || second == "" || original == first || first == second {
		t.Fatalf("snapshot failed to track nested and same-size edits: %q %q %q", original, first, second)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if restored := w.developmentSnapshot("task"); restored != original {
		t.Fatal("the same worktree should have the same snapshot")
	}
}

func TestDevelopmentBlockStopsContinuation(t *testing.T) {
	store := &recoveryStore{statuses: map[string]string{}}
	w := New(store)
	run := w.conversationStreams.developmentRun("task")
	run.remaining = maxDevelopmentContinuations
	w.handleTurn("task", codex.TurnResult{
		Phase: "development", Status: "completed",
		Text: "需要用户提供内部 AID 名单。\nWORKFLOW_EVENT: {\"type\":\"development_blocked\",\"summary\":\"缺少名单\"}",
	})
	if run.remaining != 0 || store.statuses["task"] != "waiting_user" {
		t.Fatalf("blocked development did not stop: remaining=%d status=%s", run.remaining, store.statuses["task"])
	}
}

func TestPausedDevelopmentIgnoresLateCompletion(t *testing.T) {
	store := &recoveryStore{
		statuses: map[string]string{},
		task:     &domain.Task{ID: "task", Phase: "development", Status: "paused"},
	}
	w := New(store)
	w.conversationStreams.developmentRun("task").remaining = maxDevelopmentContinuations
	w.handleTurn("task", codex.TurnResult{Phase: "development", Status: "completed", Text: "还没有完成"})
	if got := store.statuses["task"]; got != "" {
		t.Fatalf("late completion changed paused status to %s", got)
	}
}

type checkpointStore struct {
	recoveryStore
	result map[string]any
}

func (s *checkpointStore) UpdateResult(_ context.Context, _ string, result map[string]any) error {
	s.result = result
	return nil
}

func TestDevelopmentCheckpointPersistsAndFeedsResume(t *testing.T) {
	task := domain.Task{
		ID: "task", Phase: "development", Status: "running",
		Description: "Implement the user endpoint",
		Result:      map[string]any{"approvedPlan": "Add endpoint and tests", "apiChange": true},
	}
	store := &checkpointStore{recoveryStore: recoveryStore{statuses: map[string]string{}, task: &task}}
	w := New(store)
	w.handleTurn(task.ID, codex.TurnResult{
		Phase: "development", Status: "completed",
		Text: "第一步已完成。\nWORKFLOW_EVENT: {\"type\":\"development_checkpoint\",\"summary\":\"Handler implemented\",\"nextAction\":\"Add handler tests\",\"checks\":[\"go test ./internal/handler passed\"]}",
	})
	if store.result["approvedPlan"] != "Add endpoint and tests" || store.result["apiChange"] != true {
		t.Fatalf("checkpoint overwrote task metadata: %+v", store.result)
	}
	task.Result = store.result
	prompt := developmentPrompt(task, "继续")
	for _, want := range []string{task.Description, "Add endpoint and tests", "Handler implemented", "Add handler tests", "go test ./internal/handler passed", "every changed file", "empty list with unreported changes is rejected"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("resume prompt is missing %q", want)
		}
	}
	if !strings.HasSuffix(prompt, userRequestHeader+"继续") {
		t.Fatal("resume prompt does not preserve the visible user message")
	}
	if store.statuses[task.ID] != "waiting_user" {
		t.Fatal("workbench should wait when the continuation budget is exhausted")
	}
}

func TestApplyCompletedRevisionUpdatesCurrentPlan(t *testing.T) {
	result := map[string]any{"summary": "保留原方案", "approvedPlan": "旧方案", "developmentRevision": "新要求"}
	applyCompletedRevision(result, "完整新方案")
	if result["approvedPlan"] != "完整新方案" || result["summary"] != "保留原方案" || result["developmentRevision"] != nil {
		t.Fatalf("unexpected revised plan state: %+v", result)
	}
	applyCompletedRevision(result, "未授权覆盖")
	if result["approvedPlan"] != "完整新方案" {
		t.Fatal("development without a requested revision overwrote the plan")
	}
	result["developmentRevision"] = "下一轮变更"
	applyCompletedRevision(result, "")
	if plan, _ := result["approvedPlan"].(string); !strings.Contains(plan, "完整新方案") || !strings.Contains(plan, "下一轮变更") {
		t.Fatalf("fallback lost the current plan or the accepted change: %q", plan)
	}
}

func TestContinuationReusesLiveThread(t *testing.T) {
	task := domain.Task{CodexThreadID: "live", Description: "原始需求正文", Result: map[string]any{"approvedPlan": "完整执行方案", "developmentCheckpoint": map[string]any{"summary": "已更新服务", "nextAction": "补充测试"}}}
	prompt := developmentPrompt(task, developmentContinuationPrompt)
	if strings.Contains(prompt, task.Description) || strings.Contains(prompt, "完整执行方案") || !strings.Contains(prompt, "补充测试") || !strings.Contains(prompt, "development_complete") {
		t.Fatal(prompt)
	}
	task.CodexThreadID = ""
	if !strings.Contains(developmentPrompt(task, developmentContinuationPrompt), "完整执行方案") {
		t.Fatal("missing recovery context")
	}
}
