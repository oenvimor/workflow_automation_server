package service

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

type deploymentRetryStore struct {
	recoveryStore
	result map[string]any
	stop   error
}

func (s *deploymentRetryStore) SetPhaseAndResult(_ context.Context, _, phase, status string, result map[string]any) error {
	if phase == "release" && status == "running" {
		s.result = result
	}
	return s.stop
}

func TestRetryDeploymentKeepsParametersAndPreviousSteps(t *testing.T) {
	t.Setenv("WORKFLOW_RELEASE_DEPLOY_CMD", `["deploy-test"]`)
	steps := initialReleaseSteps()
	steps[0]["status"], steps[1]["status"], steps[2]["status"] = "skipped", "success", "failed"
	steps[2]["error"], steps[2]["output"] = "build failed", "previous output"
	task := &domain.Task{ID: "task", Phase: "release", Status: "release_failed", CodexThreadID: "test-deployment-retry",
		Result: map[string]any{"releaseSteps": steps, "deploymentArgs": []string{"--name", "two words"}, "deploymentLogID": "previous-log"}}
	stop := errors.New("stop before starting deployment")
	store := &deploymentRetryStore{recoveryStore: recoveryStore{task: task}, stop: stop}
	err := New(store).Approve(context.Background(), task.ID, domain.ApprovalAction{Action: "retry"}, codex.TurnOptions{})
	if !errors.Is(err, stop) || store.result["deploymentApproved"] != true ||
		strings.Join(releaseValue[[]string](store.result["deploymentArgs"]), "|") != "--name|two words" {
		t.Fatalf("unexpected retry result: %+v, %v", store.result, err)
	}
	retried := releaseStepsFrom(store.result["releaseSteps"])
	if retried[0]["status"] != "skipped" || retried[1]["status"] != "success" || retried[2]["status"] != "pending" || retried[2]["output"] != nil {
		t.Fatalf("unexpected retry steps: %+v", retried)
	}
	history := releaseValue[[]map[string]any](store.result["releaseAttempts"])
	if len(history) != 1 || history[0]["output"] != "previous output" || history[0]["deploymentLogID"] != "previous-log" ||
		store.result["deploymentLogID"] == nil || store.result["deploymentLogID"] == "previous-log" {
		t.Fatalf("missing previous deployment attempt: %+v", history)
	}
}

func TestRemoteDeploymentAnalysisKeepsNotificationTextAndMirrorsReport(t *testing.T) {
	dir := t.TempDir()
	python := filepath.Join(dir, "python3")
	report := "【失败原因】\n编译失败\n\n【建议处理】\n1. 修复导入。"
	if err := os.WriteFile(python, []byte("#!/bin/sh\nprintf '%s\\n' \"$REPORT\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", mirrorDeploymentAnalysis+`exec bash -c 'notice=$(python3 "$HOME"/deploy-tools/analyze_error.py); printf "%s" "$notice"'`)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "REPORT="+report)
	stdout, err := cmd.Output()
	if err != nil || string(stdout) != report {
		t.Fatalf("notification analysis changed: %q, %v", stdout, err)
	}
	failure := &domain.DeploymentFailure{}
	collectDeploymentReports(stderr.String(), failure)
	if failure.Reason != "编译失败" || failure.Suggestion != "1. 修复导入。" || failure.Report != report {
		t.Fatalf("unexpected mirrored report: %+v", failure)
	}
}

func TestDeploymentRepairStartsFreshReleaseAndPreservesStartupArguments(t *testing.T) {
	previous := map[string]any{
		"deploymentRepairPendingReview": true, "talkinTestRolloutComplete": true,
		"releaseGitRepositories": []string{"old"}, "deploymentLogID": "old",
		"deploymentArgs": []string{"system-tag-backfill"}, "deploymentRepairServices": []string{"buddy", "user"},
	}
	result := deploymentRepairReleaseResult(previous)
	for _, key := range []string{"deploymentRepairPendingReview", "talkinTestRolloutComplete", "releaseGitRepositories"} {
		if result[key] != nil {
			t.Fatalf("stale release state kept: %s", key)
		}
	}
	if result["deploymentRepairReviewSkipped"] != true || result["deploymentLogID"] != "old" || strings.Join(result["deploymentArgs"].([]string), " ") != "system-tag-backfill" ||
		strings.Join(result["deploymentRepairServices"].([]string), " ") != "buddy user" {
		t.Fatalf("release scope was lost: %+v", result)
	}
}
