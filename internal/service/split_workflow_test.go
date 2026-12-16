package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

func sampleSplit() splitWorkflow {
	return splitWorkflow{
		State: "executing", Repositories: []string{"."},
		Items: []splitItem{
			{Title: "数据模型", Analysis: "已有查询", TargetBehavior: "查询可过滤", Steps: []string{"补充查询条件"}, Scope: "模型", Acceptance: "查询通过", SplitReason: "先验证数据契约"},
			{Title: "列表界面", Analysis: "已有列表", TargetBehavior: "列表显示过滤结果", Steps: []string{"读取过滤结果"}, Scope: "列表", Acceptance: "页面可用", SplitReason: "列表交互可以独立验收"},
		},
	}
}

func TestSplitPlanReviewRejectsInvalidDraft(t *testing.T) {
	draft := sampleSplit()
	if _, err := validateSplitProposal(workflowEvent{SplitItems: draft.Items}); err == nil {
		t.Fatal("proposal without global analysis accepted")
	}
	draft.Items[1].Title = draft.Items[0].Title
	if _, err := validateSplitProposal(workflowEvent{GlobalAnalysis: "现状、目标与接口建议", SplitItems: draft.Items}); err == nil {
		t.Fatal("duplicate child titles accepted")
	}
	draft = sampleSplit()
	draft.Items[1].SplitReason = " "
	if _, err := validateSplitProposal(workflowEvent{GlobalAnalysis: "现状、目标与接口建议", SplitItems: draft.Items}); err == nil {
		t.Fatal("child without split reason accepted")
	}
	draft = sampleSplit()
	draft.Items[0].TargetBehavior = " "
	if _, err := validateSplitProposal(workflowEvent{GlobalAnalysis: "现状、目标与接口建议", SplitItems: draft.Items}); err == nil {
		t.Fatal("child without target behavior accepted")
	}
	draft = sampleSplit()
	draft.Items[0].Review = map[string]any{"approvedPlan": "untrusted"}
	items, err := validateSplitProposal(workflowEvent{GlobalAnalysis: "现状、目标与接口建议", SplitItems: draft.Items})
	if err != nil || len(items) != 2 || items[0].Review != nil {
		t.Fatalf("proposal was not normalized: items=%+v err=%v", items, err)
	}
	task := domain.Task{Result: map[string]any{splitKey: splitWorkflow{State: "planning"}}}
	if prompt := taskPlanPrompt(task, "demand"); !strings.Contains(prompt, "splitItems") || !strings.Contains(prompt, "保持只读") {
		t.Fatal("initial planning prompt did not enforce split review")
	}
}

func TestSplitAdvancesWithoutReleasingAndRetainsHistory(t *testing.T) {
	first, second := 0, 1
	task := domain.Task{Phase: "risk_review", Status: "waiting_user", Result: map[string]any{
		splitKey: sampleSplit(), "developmentBranch": "feat-split",
		"approvedPlan": "模型方案", "developmentSummary": "实现模型",
		"changes": []change{{File: "model.go"}}, "checks": []string{"模型验证"},
		"apiChange": true, "risks": []domain.Risk{{ID: "risk", Status: "accepted"}},
	}}
	if err := validateSplitRelease(task.Result); err == nil {
		t.Fatal("unfinished split can release")
	}
	next, phase, status, err := advanceSplitResult(task, copyMap(task.Result), &first)
	if err != nil || phase != "plan" || status != "ready" {
		t.Fatalf("expected next child to enter plan, got %s/%s: %v", phase, status, err)
	}
	task.Result = next
	split := taskSplit(task)
	if split.Current != 1 || split.Items[0].Review["approvedPlan"] != "模型方案" ||
		next["developmentBranch"] != "feat-split" || next["approvedPlan"] != nil || next["risks"] != nil {
		t.Fatalf("child history or isolated state was lost: %+v", next)
	}
	if !strings.Contains(taskPlanPrompt(task, "analysis"), "当前子需求 2/2：列表界面") {
		t.Fatal("next planning prompt does not identify active child")
	}
	if _, _, _, err := advanceSplitResult(task, copyMap(next), &first); err == nil {
		t.Fatal("stale approval advanced another child")
	}
	next["changes"], next["approvedPlan"] = []change{{File: "list.js"}}, "列表方案"
	final, phase, status, err := advanceSplitResult(task, copyMap(next), &second)
	if err != nil || phase != "code_review" || status != "running" {
		t.Fatalf("expected overall review; got %s/%s: %v", phase, status, err)
	}
	if validateSplitRelease(final) == nil {
		t.Fatal("all items passed, but explicit release approval is still required")
	}
	state := releaseValue[splitWorkflow](final[splitKey])
	state.State = "releasing"
	final[splitKey] = state
	if err := validateSplitRelease(final); err != nil {
		t.Fatal(err)
	}
	changes := releaseValue[[]change](final["releaseChanges"])
	if final["apiChange"] != true || len(changes) != 2 || changes[0].File != "model.go" ||
		!strings.Contains(final["approvedPlan"].(string), "列表方案") {
		t.Fatalf("release lost previous child changes: %v", final)
	}
}

type splitApprovalStore struct {
	data.WorkflowStore
	task        domain.Task
	transitions int
}

func (s *splitApprovalStore) GetTask(context.Context, string) (domain.Task, error) {
	return s.task, nil
}
func (s *splitApprovalStore) SetStatus(_ context.Context, _, status string) error {
	s.task.Status = status
	return nil
}
func (s *splitApprovalStore) AppendEvent(context.Context, string, string, string) error { return nil }
func (s *splitApprovalStore) TransitionSplitTask(_ context.Context, _ domain.Task, phase, status string, result map[string]any) error {
	s.transitions++
	s.task.Phase, s.task.Status, s.task.Result = phase, status, result
	return nil
}

func TestSplitRiskApprovalAndReleaseGuards(t *testing.T) {
	repo := t.TempDir()
	gitTestInit(t, repo, true)
	gitTestRun(t, repo, "switch", "-c", "feat-split")
	if err := os.WriteFile(filepath.Join(repo, "child.txt"), []byte("child change\n"), 0644); err != nil {
		t.Fatal(err)
	}
	codexBin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(codexBin, []byte("#!/bin/sh\nprintf '提交拆分子需求实现\\n'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_BIN", codexBin)
	split := sampleSplit()
	split.Current = 1
	split.Items[0].Review = map[string]any{"approvedPlan": "第一项"}
	store := &splitApprovalStore{task: domain.Task{
		ID: "task", RepositoryPath: repo, Phase: "risk_review", Status: "waiting_user",
		Result: map[string]any{splitKey: split, "developmentBranch": "feat-split", "approvedPlan": "第二项", "changes": []change{{File: "child.txt"}}},
	}}
	workflow := New(store)
	ctx := context.Background()
	for _, action := range []domain.ApprovalAction{
		{Action: "start_split_release"},
		{Action: "skip_phase", ExpectedPhase: "risk_review"},
		{Action: "confirm"},
	} {
		if err := workflow.Approve(ctx, "task", action, codex.TurnOptions{}); err == nil {
			t.Fatalf("unexpected approval: %+v", action)
		}
	}
	if err := workflow.beginRelease(ctx, store.task, store.task.Result); err == nil {
		t.Fatal("generic release entry bypassed split guard")
	}
	current := 1
	confirm := domain.ApprovalAction{Action: "confirm", SplitIndex: &current}
	// 标题生成桩不支持会话，启动失败后应停在可重试的总审查阶段。
	if err := workflow.Approve(ctx, "task", confirm, codex.TurnOptions{}); err == nil || store.task.Status != "codex_error" {
		t.Fatalf("missing retryable review failure: %v", err)
	}
	if store.transitions != 1 || store.task.Phase != "code_review" || taskSplit(store.task).State != "overall_review" {
		t.Fatalf("expected exactly one transition to overall review: %+v", store.task)
	}
	if subject := strings.TrimSpace(gitTestRun(t, repo, "log", "-1", "--format=%s")); subject != "提交拆分子需求实现" {
		t.Fatalf("approval advanced without committing the current child: subject=%q", subject)
	}
	if err := workflow.Approve(ctx, "task", confirm, codex.TurnOptions{}); err == nil {
		t.Fatal("repeat risk approval triggered release")
	}
	store.task.Status = "running"
	reviewStore := &recoveryStore{task: &store.task, statuses: map[string]string{}}
	New(reviewStore).handleTurn("task", codex.TurnResult{Phase: "code_review", Status: "completed", Text: `WORKFLOW_EVENT: {"type":"review_complete","summary":"总审查","risks":[{"id":"r1","title":"回归风险","status":"accepted"}]}`})
	if store.task.Phase != "risk_review" || store.task.Result["reviewSummary"] != "总审查" {
		t.Fatalf("unexpected review: %+v", store.task)
	}
	if err := workflow.Approve(ctx, "task", confirm, codex.TurnOptions{}); err == nil {
		t.Fatal("stale child confirmation approved overall review")
	}
	current = 2
	if err := workflow.Approve(ctx, "task", confirm, codex.TurnOptions{}); err == nil {
		t.Fatal("unresolved overall risk accepted")
	}
	confirm.RiskDecisions = []domain.RiskDecision{{RiskID: "r1", Action: "accept"}}
	if err := workflow.Approve(ctx, "task", confirm, codex.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if store.task.Phase != "release" || store.task.Status != "waiting_user" || taskSplit(store.task).State != "ready_to_release" || !taskSplit(store.task).OverallApproved {
		t.Fatal("missing explicit release approval")
	}
}

func TestSplitNoChangeChildCanAdvanceOnlyWithCleanRepositories(t *testing.T) {
	t.Setenv("CODEX_BIN", filepath.Join(t.TempDir(), "missing"))
	for _, dirty := range []bool{false, true} {
		t.Run(map[bool]string{false: "clean", true: "unreported changes"}[dirty], func(t *testing.T) {
			repo := t.TempDir()
			gitTestInit(t, repo, true)
			gitTestRun(t, repo, "switch", "-c", "feat-split")
			if err := os.WriteFile(filepath.Join(repo, "first-child.txt"), []byte("first child\n"), 0644); err != nil {
				t.Fatal(err)
			}
			gitTestRun(t, repo, "add", "first-child.txt")
			gitTestRun(t, repo, "commit", "--no-gpg-sign", "-m", "first child")
			if dirty {
				if err := os.WriteFile(filepath.Join(repo, "unreported.txt"), []byte("unreported\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			before := strings.TrimSpace(gitTestRun(t, repo, "rev-parse", "HEAD"))
			split := sampleSplit()
			split.Current = 1
			split.Items[0].Review = map[string]any{
				"approvedPlan": "第一项", "changes": []change{{File: "first-child.txt", Summary: "第一项改动"}},
			}
			store := &splitApprovalStore{task: domain.Task{
				ID: "task", RepositoryPath: repo, Phase: "risk_review", Status: "waiting_user",
				Result: map[string]any{splitKey: split, "developmentBranch": "feat-split", "changes": []change{}},
			}}
			current := 1
			err := New(store).Approve(context.Background(), "task", domain.ApprovalAction{
				Action: "confirm", SplitIndex: &current,
			}, codex.TurnOptions{})
			if dirty {
				if err == nil || store.transitions != 0 {
					t.Fatalf("unreported changes should block advancement, err=%v transitions=%d", err, store.transitions)
				}
				return
			}
			if err == nil || store.task.Status != "codex_error" {
				t.Fatalf("missing retryable review failure: %v", err)
			}
			if store.transitions != 1 || store.task.Phase != "code_review" || taskSplit(store.task).State != "overall_review" {
				t.Fatalf("clean no-change child did not advance: %+v", store.task)
			}
			if changes := releaseValue[[]change](store.task.Result["releaseChanges"]); len(changes) != 1 || changes[0].File != "first-child.txt" {
				t.Fatalf("no-change child discarded the earlier release manifest: %+v", changes)
			}
			if after := strings.TrimSpace(gitTestRun(t, repo, "rev-parse", "HEAD")); after != before {
				t.Fatalf("no-change child unexpectedly created a commit: before=%s after=%s", before, after)
			}
		})
	}
}

func TestSplitBranchNamingUsesOverallPlan(t *testing.T) {
	task := domain.Task{Description: "整体交付目标", Result: map[string]any{
		splitKey: sampleSplit(), "splitPlan": "总方案包含数据模型和查询界面", "summary": "仅当前子需求细节",
	}}
	context := developmentBranchContext(task, "当前项审批摘要")
	for _, expected := range []string{"整体交付目标", "总方案包含数据模型和查询界面", "数据模型", "列表界面"} {
		if !strings.Contains(context, expected) {
			t.Fatalf("branch naming context missing %q", expected)
		}
	}
	if strings.Contains(context, "仅当前子需求细节") || strings.Contains(context, "当前项审批摘要") {
		t.Fatal("branch naming used the current child plan")
	}
}

func TestOverallReviewIncludesEachRepositoryStart(t *testing.T) {
	base := t.TempDir()
	split := sampleSplit()
	split.Repositories = []string{"a", "b"}
	for _, path := range split.Repositories {
		gitTestInit(t, filepath.Join(base, path), true)
	}
	split.StartHeads = splitStartHeads(context.Background(), base)
	task := domain.Task{Result: map[string]any{splitKey: split, "releaseChanges": []change{{File: "a/child.go"}}}}
	prompt := overallReviewScope(task)
	for _, path := range split.Repositories {
		head := strings.TrimSpace(gitTestRun(t, filepath.Join(base, path), "rev-parse", "HEAD"))
		if !strings.Contains(prompt, path+"\" 起点 "+head) {
			t.Fatal(prompt)
		}
	}
	if !strings.Contains(prompt, "a/child.go") || !strings.Contains(prompt, "查询通过") {
		t.Fatal(prompt)
	}
}

func TestLegacySplitRequiresOverallReview(t *testing.T) {
	t.Setenv("CODEX_BIN", filepath.Join(t.TempDir(), "missing"))
	repo := t.TempDir()
	gitTestInit(t, repo, true)
	split := sampleSplit()
	split.Current, split.State = len(split.Items), "ready_to_release"
	for i := range split.Items {
		split.Items[i].Review = map[string]any{"approvedPlan": "方案"}
	}
	store := &splitApprovalStore{task: domain.Task{ID: "old", RepositoryPath: repo, Phase: "release", Status: "waiting_user", Result: map[string]any{splitKey: split, "developmentBranch": "main", "codeReviewResult": "旧子需求"}}}
	err := New(store).Approve(context.Background(), "old", domain.ApprovalAction{Action: "start_split_release"}, codex.TurnOptions{})
	if err == nil || store.task.Phase != "code_review" || taskSplit(store.task).State != "overall_review" || store.task.Result["codeReviewResult"] != nil || store.task.Status != "codex_error" {
		t.Fatalf("legacy task bypassed review: %v %+v", err, store.task)
	}
}
