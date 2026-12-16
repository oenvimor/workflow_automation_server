package service

import (
	"strings"
	"testing"
	"workflow-automation/internal/domain"
)

func TestTaskTitleFromFirstPlan(t *testing.T) {
	task := domain.Task{Result: map[string]any{"pendingTaskTitle": true}}
	prompt := taskPlanPrompt(task, initialPlanContext("部署失败后可重试", "沿用原部署参数"))
	for _, want := range []string{"taskTitle", "部署失败后可重试", "沿用原部署参数"} {
		if !strings.Contains(prompt, want) {
			t.Fatal(prompt)
		}
	}
	event, ok := parseWorkflowEvent(`WORKFLOW_EVENT: {"type":"plan_ready","taskTitle":"优化部署失败后的重试流程"}`)
	if !ok || proposedTaskTitle(task.Result, event.TaskTitle) != "优化部署失败后的重试流程" {
		t.Fatal(event)
	}
	if proposedTaskTitle(nil, event.TaskTitle) != "" || proposedTaskTitle(task.Result, "多行\n标题") != "" {
		t.Fatal("invalid title overwrite")
	}
}

func TestFallbackTaskTitleUsesRequirement(t *testing.T) {
	requirement := "| 需求 |\n| --- |\n| 修复审批后仍显示思考中 |"
	if title := fallbackTaskTitle(requirement); title != "修复审批后仍显示思考中" {
		t.Fatalf("unexpected fallback title %q", title)
	}
	if title := fallbackTaskTitle(strings.Repeat("修", 40)); len([]rune(title)) != 30 || !strings.HasSuffix(title, "…") {
		t.Fatalf("fallback title should be limited to 30 characters: %q", title)
	}
}
