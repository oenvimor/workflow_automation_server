package service

import (
	"fmt"
	"testing"
	"time"

	"workflow-automation/internal/domain"
)

func TestSummarizeDashboard(t *testing.T) {
	local := time.FixedZone("UTC+8", 8*60*60)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, local)
	windowStart := time.Date(2026, 12, 4, 0, 0, 0, 0, local)
	requirements := []domain.Requirement{
		{ID: "late", CreatedAt: windowStart.UTC(), RequirementInput: domain.RequirementInput{DueDate: "2026-12-10T08:59"}},
		{ID: "converted", TaskID: "archived", CreatedAt: windowStart.Add(-time.Second), RequirementInput: domain.RequirementInput{DueDate: "2026-12-01T09:00"}},
		{ID: "future", CreatedAt: now, RequirementInput: domain.RequirementInput{DueDate: "2026-12-10T09:01"}},
		{ID: "no-deadline", CreatedAt: now},
	}
	tasks := []domain.Task{
		{ID: "archived", Status: "stage_failed", ArchivedAt: &now, CreatedAt: now},
		{ID: "failed", Status: "persistence_error", CodexActive: true, CreatedAt: windowStart},
		{ID: "done", Phase: "done", Status: "needs_review", CreatedAt: now},
		{ID: "running", Status: "needs_review", CodexActive: true, CreatedAt: now},
		{ID: "waiting-user", Phase: "release", Status: "waiting_user", UpdatedAt: now},
	}
	for i := range 6 {
		tasks = append(tasks, domain.Task{ID: fmt.Sprintf("review-%d", i), Status: "waiting_approval", UpdatedAt: now.Add(time.Duration(i) * time.Minute)})
	}
	got := summarizeDashboard(requirements, tasks, now)
	if got.Requirements != (domain.DashboardRequirements{Total: 4, New: 3, Pending: 3, Converted: 1, Overdue: 1}) {
		t.Fatalf("requirements = %+v", got.Requirements)
	}
	if got.Tasks != (domain.DashboardTasks{Total: 11, New: 4, Waiting: 7, Failed: 1, Archived: 1}) {
		t.Fatalf("tasks = %+v", got.Tasks)
	}
	trend := got.CreationTrend
	if len(trend) != 14 || trend[0].Date != "2026-11-27" ||
		trend[6] != (domain.DashboardDay{Date: "2026-12-03", Requirements: 1}) ||
		trend[7] != (domain.DashboardDay{Date: "2026-12-04", Requirements: 1, Tasks: 1}) ||
		trend[13] != (domain.DashboardDay{Date: "2026-12-10", Requirements: 2, Tasks: 3}) {
		t.Fatalf("unexpected creation trend: %+v", trend)
	}

	if len(got.Waiting) != 5 || got.Waiting[0].ID != "review-5" ||
		len(got.Overdue) != 1 || got.Overdue[0].ID != "late" || len(got.Failed) != 1 || got.Failed[0].ID != "failed" {
		t.Fatalf("unexpected dashboard rows: waiting=%+v overdue=%+v failed=%+v", got.Waiting, got.Overdue, got.Failed)
	}
}
