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
func (s *recoveryStore) SetStatus(_ context.Context, id, status string) error {
	s.statuses[id] = status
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
