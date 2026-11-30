package service

import (
	"context"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

func TestSkipReleaseCompletesWithoutRunningRemainingSteps(t *testing.T) {
	ctx := context.Background()
	task := &domain.Task{ID: "task", Phase: "release", Status: "ready"}
	store := &recoveryStore{task: task, statuses: map[string]string{}}
	w := New(store)
	if err := w.Approve(ctx, task.ID, domain.ApprovalAction{Action: "skip_phase", ExpectedPhase: "release"}, codex.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if task.Status != "completed" || task.Result["releaseStatus"] != "skipped" {
		t.Fatalf("unexpected completed task: %s, %v", task.Status, task.Result)
	}
	for _, step := range releaseStepsFrom(task.Result["releaseSteps"]) {
		if step["status"] != "skipped" {
			t.Fatalf("unskipped release step: %v", step)
		}
	}
}

func TestInterruptedReleaseStepIsRetryableAfterRestart(t *testing.T) {
	ctx := context.Background()
	steps := initialReleaseSteps()
	steps[0]["status"], steps[1]["status"] = "skipped", "running"
	task := &domain.Task{ID: "task", Phase: "release", Status: "running", Result: map[string]any{"releaseSteps": steps}}
	store := &recoveryStore{task: task, tasks: []domain.Task{*task}, statuses: map[string]string{}}
	w := New(store)
	if err := w.RecoverPausedTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if task.Status != "release_failed" || releaseStepsFrom(task.Result["releaseSteps"])[1]["status"] != "failed" {
		t.Fatalf("interrupted release was not restored as a failed step: %s, %v", task.Status, task.Result)
	}
	action := domain.ApprovalAction{Action: "retry", ReleaseStepID: "deploy"}
	if err := w.Approve(ctx, task.ID, action, codex.TurnOptions{}); err == nil {
		t.Fatal("stale retry targeted the wrong step")
	}
}
