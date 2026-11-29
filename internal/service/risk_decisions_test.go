package service

import (
	"strings"
	"testing"

	"workflow-automation/internal/domain"
)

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
