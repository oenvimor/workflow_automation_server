package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

type riskReleaseStore struct {
	recoveryStore
	releaseRisks  []domain.Risk
	releaseStatus string
	steps         []map[string]any
	stop          error
}

func (s *riskReleaseStore) SetPhaseAndResult(_ context.Context, _, phase, status string, result map[string]any) error {
	if phase == "release" {
		s.releaseRisks = risksFrom(result)
		s.releaseStatus = status
		s.steps = releaseStepsFrom(result["releaseSteps"])
	}
	return s.stop
}

func TestConfirmPendingRisksStartsReleaseInSameRequest(t *testing.T) {
	t.Setenv("WORKFLOW_RELEASE_SQL_CHECK_CMD", "")
	t.Setenv("WORKFLOW_RELEASE_CONFIG_CHECK_CMD", "")
	task := &domain.Task{
		ID: "task", Phase: "risk_review", Status: "waiting_user", CodexThreadID: "test-risk-confirm",
		Result: map[string]any{"risks": []domain.Risk{{ID: "a", Status: "pending"}, {ID: "b", Status: "pending"}}},
	}
	stop := errors.New("stop before launching release")
	store := &riskReleaseStore{recoveryStore: recoveryStore{task: task}, stop: stop}
	workflow := New(store)
	action := domain.ApprovalAction{Action: "confirm", RiskDecisions: []domain.RiskDecision{{RiskID: "a", Action: "accept"}}}
	if err := workflow.Approve(context.Background(), task.ID, action, codex.TurnOptions{}); err == nil || len(store.releaseRisks) != 0 {
		t.Fatalf("partial acceptance reached release: %v, %v", err, store.releaseRisks)
	}
	action.RiskDecisions = append(action.RiskDecisions, domain.RiskDecision{RiskID: "b", Action: "accept"})
	err := workflow.Approve(context.Background(), task.ID, action, codex.TurnOptions{})
	if !errors.Is(err, stop) || len(store.releaseRisks) != 2 || store.releaseRisks[0].Status != "accepted" || store.releaseRisks[1].Status != "accepted" {
		t.Fatalf("release did not receive the accepted risks: %v, %v", err, store.releaseRisks)
	}
}

func TestConfirmAutomaticallyStartsFirstReleaseStep(t *testing.T) {
	t.Setenv("WORKFLOW_RELEASE_SQL_CHECK_CMD", "")
	t.Setenv("WORKFLOW_RELEASE_CONFIG_CHECK_CMD", "")
	for _, apiChange := range []bool{true, false} {
		task := &domain.Task{
			ID: "task", Phase: "risk_review", Status: "waiting_user",
			Result: map[string]any{"apiChange": apiChange},
		}
		stop := errors.New("stop before external actions")
		store := &riskReleaseStore{recoveryStore: recoveryStore{task: task}, stop: stop}
		err := New(store).Approve(context.Background(), task.ID, domain.ApprovalAction{Action: "confirm"}, codex.TurnOptions{})
		want := "skipped"
		if apiChange {
			want = "running"
		}
		if !errors.Is(err, stop) || store.releaseStatus != "running" || store.steps[0]["status"] != want {
			t.Fatalf("apiChange=%t: release did not start automatically: %v, %v", apiChange, err, store.steps)
		}
	}
}

func TestApplyRiskDecisionsAllowsFixWithUnansweredRisk(t *testing.T) {
	risks := []domain.Risk{
		{ID: "a", Status: "pending"},
		{ID: "b", Title: "needs a fix", Status: "pending"},
		{ID: "c", Status: "pending"},
	}
	fixes, err := applyRiskDecisions(risks, []domain.RiskDecision{
		{RiskID: "a", Action: "accept"},
		{RiskID: "b", Action: "fix", Comment: "  add validation  "},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fixes) != 1 || !strings.Contains(fixes[0], "add validation") {
		t.Fatalf("expected one fix containing the comment, got %v", fixes)
	}
	if risks[0].Status != "accepted" || risks[1].Status != "fixing" || risks[2].Status != "pending" {
		t.Fatalf("unexpected risk statuses: %+v", risks)
	}
}

func TestApplyRiskDecisionsRequiresAllAcceptsWithoutFixes(t *testing.T) {
	newRisks := func() []domain.Risk {
		return []domain.Risk{{ID: "a", Status: "pending"}, {ID: "b", Status: "pending"}}
	}
	accepts := []domain.RiskDecision{{RiskID: "a", Action: "accept"}, {RiskID: "b", Action: "accept"}}
	if _, err := applyRiskDecisions(newRisks(), accepts[:1]); err == nil {
		t.Fatal("expected partial acceptance to require a fix comment")
	}
	if fixes, err := applyRiskDecisions(newRisks(), accepts); err != nil || len(fixes) != 0 {
		t.Fatalf("expected all accepts to succeed without fixes, got %v, %v", fixes, err)
	}
}
