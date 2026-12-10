package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"workflow-automation/internal/domain"
)

func (w *Workflow) DashboardSummary(ctx context.Context) (domain.DashboardSummary, error) {
	requirements, err := w.repo.ListRequirementSummaries(ctx)
	if err != nil {
		return domain.DashboardSummary{}, err
	}
	tasks, err := w.repo.ListTaskSummaries(ctx)
	if err != nil {
		return domain.DashboardSummary{}, err
	}
	for i := range tasks {
		tasks[i] = withExecutionState(tasks[i])
	}
	return summarizeDashboard(requirements, tasks, time.Now()), nil
}

func dashboardTaskStatus(task domain.Task) string {
	switch {
	case task.ArchivedAt != nil || task.Status == "archived":
		return "archived"
	case task.Phase == "done" || task.Status == "completed":
		return "done"
	}
	approval := task.Approval != nil || task.Status == "waiting_approval"
	if task.CodexActive && !approval && task.Status != "persistence_error" {
		return "running"
	}
	switch task.Status {
	case "stage_failed", "codex_error", "release_failed", "persistence_error":
		return "failed"
	case "ready", "paused", "needs_review":
		return "waiting"
	}
	if approval || (task.Status == "waiting_user" && (task.Phase == "dev_review" || task.Phase == "risk_review" || task.Phase == "release")) {
		return "waiting"
	}
	return "running"
}

func dashboardLatest(items []domain.DashboardItem, by func(domain.DashboardItem) time.Time) []domain.DashboardItem {
	slices.SortFunc(items, func(a, b domain.DashboardItem) int {
		if order := by(b).Compare(by(a)); order != 0 {
			return order
		}
		return strings.Compare(b.ID, a.ID)
	})
	return items[:min(5, len(items))]
}

func summarizeDashboard(requirements []domain.Requirement, tasks []domain.Task, now time.Time) domain.DashboardSummary {
	summary := domain.DashboardSummary{
		AsOf: now, RecentRequirements: []domain.DashboardItem{}, RecentTasks: []domain.DashboardItem{},
		Overdue: []domain.DashboardItem{}, Waiting: []domain.DashboardItem{}, Failed: []domain.DashboardItem{},
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	start := today.AddDate(0, 0, -6)
	recent := func(created time.Time) bool { return !created.Before(start) && !created.After(now) }
	const trendDays = 14
	summary.CreationTrend = make([]domain.DashboardDay, trendDays)
	trendIndex := make(map[string]int, trendDays)
	for i := range trendDays {
		date := today.AddDate(0, 0, i-trendDays+1).Format(time.DateOnly)
		summary.CreationTrend[i].Date = date
		trendIndex[date] = i
	}
	bucketFor := func(created time.Time) *domain.DashboardDay {
		index, found := trendIndex[created.In(now.Location()).Format(time.DateOnly)]
		if !found || created.After(now) {
			return nil
		}
		return &summary.CreationTrend[index]
	}
	summary.Requirements.Total = len(requirements)
	for _, requirement := range requirements {
		item := domain.DashboardItem{ID: requirement.ID, Title: requirement.Title, CreatedAt: requirement.CreatedAt,
			UpdatedAt: requirement.UpdatedAt, DueDate: requirement.DueDate, Status: "pending"}
		if recent(item.CreatedAt) {
			summary.Requirements.New++
		}
		if day := bucketFor(item.CreatedAt); day != nil {
			day.Requirements++
		}
		if requirement.TaskID != "" {
			summary.Requirements.Converted++
			item.Status = "converted"
		} else {
			summary.Requirements.Pending++
			due, err := time.ParseInLocation(domain.RequirementDeadlineLayout, item.DueDate, now.Location())
			if err == nil && due.Before(now) {
				summary.Overdue = append(summary.Overdue, item)
			}
		}
		summary.RecentRequirements = append(summary.RecentRequirements, item)
	}
	summary.Tasks.Total = len(tasks)
	for _, task := range tasks {
		status := dashboardTaskStatus(task)
		item := domain.DashboardItem{ID: task.ID, Title: task.Title, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt,
			Status: status, Archived: status == "archived"}
		if recent(item.CreatedAt) {
			summary.Tasks.New++
		}
		if day := bucketFor(item.CreatedAt); day != nil {
			day.Tasks++
		}
		switch status {
		case "archived":
			summary.Tasks.Archived++
		case "waiting":
			summary.Waiting = append(summary.Waiting, item)
		case "failed":
			summary.Failed = append(summary.Failed, item)
		}
		summary.RecentTasks = append(summary.RecentTasks, item)
	}
	summary.Requirements.Overdue = len(summary.Overdue)
	summary.Tasks.Waiting, summary.Tasks.Failed = len(summary.Waiting), len(summary.Failed)
	slices.SortFunc(summary.Overdue, func(a, b domain.DashboardItem) int {
		if order := strings.Compare(a.DueDate, b.DueDate); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	summary.Overdue = summary.Overdue[:min(5, len(summary.Overdue))]
	created := func(item domain.DashboardItem) time.Time { return item.CreatedAt }
	updated := func(item domain.DashboardItem) time.Time { return item.UpdatedAt }
	summary.RecentRequirements = dashboardLatest(summary.RecentRequirements, created)
	summary.RecentTasks = dashboardLatest(summary.RecentTasks, created)
	summary.Waiting = dashboardLatest(summary.Waiting, updated)
	summary.Failed = dashboardLatest(summary.Failed, updated)
	return summary
}
