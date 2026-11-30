package service

import (
	"context"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

func TestSkipWorkflowPhasesWithoutRunningThem(t *testing.T) {
	ctx := context.Background()
	task := &domain.Task{ID: "task", Phase: "plan", Status: "paused"}
	store := &recoveryStore{task: task, statuses: map[string]string{}}
	w := New(store)
	phases := []string{"plan", "development", "dev_review", "code_review", "risk_review", "release", "done"}
	for i, phase := range phases[:len(phases)-1] {
		if err := w.Approve(ctx, task.ID, domain.ApprovalAction{Action: "skip_phase", ExpectedPhase: phase}, codex.TurnOptions{}); err != nil {
			t.Fatalf("skip %s: %v", phase, err)
		}
		if task.Phase != phases[i+1] || task.Status == "running" {
			t.Fatalf("skip %s advanced to %s/%s", phase, task.Phase, task.Status)
		}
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

func TestReleaseStepsCanBeSkippedBeforeAnyExecution(t *testing.T) {
	ctx := context.Background()
	task := &domain.Task{
		ID: "task", Phase: "release", Status: "ready",
		Result: map[string]any{"apiChange": true},
	}
	store := &recoveryStore{task: task, statuses: map[string]string{}}
	w := New(store)
	if err := w.Approve(ctx, task.ID, domain.ApprovalAction{Action: "retry_phase", ExpectedPhase: "release"}, codex.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"update_apifox", "git", "deploy"} {
		step := releaseStepsFrom(task.Result["releaseSteps"])[i]
		if task.Status != "waiting_user" || step["id"] != id || step["status"] != "waiting_input" {
			t.Fatalf("step %s was not gated: %s, %v", id, task.Status, step)
		}
		if err := w.Approve(ctx, task.ID, domain.ApprovalAction{Action: "skip_release_step", ReleaseStepID: id}, codex.TurnOptions{}); err != nil {
			t.Fatalf("skip %s: %v", id, err)
		}
	}
	if task.Status != "completed" {
		t.Fatalf("unexpected status after skipping final step: %s", task.Status)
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
