package service

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"workflow-automation/internal/domain"
)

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
