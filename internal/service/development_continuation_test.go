package service

import (
	"context"
	"strings"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

func TestDevelopmentContinuationBudget(t *testing.T) {
	hub := newConversationHub()
	run := hub.developmentRun("develop")
	run.remaining = maxDevelopmentContinuations
	for want := 1; want <= maxDevelopmentContinuations; want++ {
		if got, ok := run.takeContinuation(); !ok || got != want {
			t.Fatalf("continuation %d = %d, %v", want, got, ok)
		}
	}
	if _, ok := run.takeContinuation(); ok {
		t.Fatal("continuation ran past the limit")
	}
	if _, ok := hub.developmentRun("other").takeContinuation(); ok {
		t.Fatal("a different task inherited the budget")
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
	for _, want := range []string{task.Description, "Add endpoint and tests", "Handler implemented", "Add handler tests", "go test ./internal/handler passed"} {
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
