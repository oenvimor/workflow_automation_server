package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workflow-automation/internal/domain"
)

func TestTalkinBackfillLaunchReturnsBeforeBackgroundCommandFinishes(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nfor i in 1 2 3 4 5 6 7 8 9 10; do\n" +
		"  if [ -f \"$HOME/continue\" ]; then printf 'backfill finished\\n'; exit 0; fi\n" +
		"  sleep 0.2\ndone\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "build"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", launchTalkinBackfill)
	cmd.Env = append(os.Environ(), "HOME="+dir, "TMPDIR="+dir)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "system-tag-backfill 已交给远端后台，日志："
	path, ok := strings.CutPrefix(strings.TrimSpace(string(output)), prefix)
	if !ok {
		t.Fatalf("missing launch acknowledgment: %q", output)
	}
	if err := os.WriteFile(filepath.Join(dir, "continue"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if log, err := os.ReadFile(path); err == nil && strings.Contains(string(log), "backfill finished") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("background job did not survive shell exit")
}

type talkinDeploymentStore struct{ recoveryStore }

func (*talkinDeploymentStore) UpdateResult(context.Context, string, map[string]any) error {
	return nil
}

func TestTalkinTestDeploymentRunsBackfillAfterRollout(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	root := filepath.Join(dir, "talkingo")
	runGit := func(cwd string, args ...string) string {
		t.Helper()
		out, err := git(ctx, cwd, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	runGit(dir, "init", root)
	runGit(root, "config", "user.name", "Release Test")
	runGit(root, "config", "user.email", "release@example.test")
	write(filepath.Join(root, "build/image/user/Dockerfile"), "FROM scratch", 0644)
	runGit(root, "add", ".")
	runGit(root, "commit", "-m", "baseline")
	target := runGit(root, "rev-parse", "HEAD")
	write(filepath.Join(root, "app/user/main.go"), "package main", 0644)
	runGit(root, "add", ".")
	runGit(root, "commit", "-m", "change user")
	merged := runGit(root, "rev-parse", "HEAD")
	result := map[string]any{
		"releaseGitRepositories": []releaseRepository{{Path: "talkin_buddy", Skipped: true}, {Path: "talkingo", Target: target, Merged: merged, Done: true}},
		"deploymentArgs":         []string{"system-tag-backfill"},
	}
	task := domain.Task{ID: "task", RepositoryPath: dir, Result: result}
	w := New(&talkinDeploymentStore{recoveryStore{task: &task, statuses: map[string]string{}}})
	checkCLI := filepath.Join(dir, "codex-check")
	write(checkCLI, "#!/bin/sh\ngrep -q '+package main' || exit 1\nprintf '%s\\n' \"$WORKBENCH_TEST_CHECK\"", 0755)
	t.Setenv("CODEX_BIN", checkCLI)
	for _, scenario := range []struct {
		answer   string
		decision string
		auto     bool
	}{
		{`{"decision":"none","reason":"正常启动即可"}`, "none", true},
		{`{"decision":"required","reason":"需要回填","args":["system-tag-backfill"]}`, "required", false},
		{"invalid", "uncertain", false},
	} {
		t.Setenv("WORKBENCH_TEST_CHECK", scenario.answer)
		task.Phase, task.Status = "release", "running"
		checkResult := copyMap(result)
		auto := w.prepareAutomaticDeployment(task, checkResult, initialReleaseSteps(), 2)
		check := releaseValue[deploymentParameterCheck](checkResult["deploymentParameterCheck"])
		if auto != scenario.auto || check.Decision != scenario.decision {
			t.Fatalf("deployment decision = %+v, auto=%t for %q", check, auto, scenario.answer)
		}
		if auto && (checkResult["deploymentApproved"] != true || len(releaseValue[[]string](checkResult["deploymentArgs"])) != 0) {
			t.Fatalf("automatic deployment must use no arguments: %v", checkResult)
		}
		if !auto && task.Status != "waiting_user" {
			t.Fatalf("deployment did not pause for user input: %s", task.Status)
		}
		task.Result = result
	}
	logPath := filepath.Join(dir, "ssh.log")
	t.Setenv("TALKIN_TEST_SSH_LOG", logPath)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	write(filepath.Join(dir, "ssh"), "#!/bin/sh\nfor last do :; done\nprintf '%s\\n' \"$last\" >> \"$TALKIN_TEST_SSH_LOG\"\n", 0755)
	step := map[string]any{}
	t.Setenv("WORKFLOW_RELEASE_DEPLOY_CMD", "")
	t.Setenv("WORKFLOW_TALKIN_TEST_SSH_HOST", "")
	defaultResult := copyMap(result)
	delete(defaultResult, "deploymentArgs")
	if err := w.buildAndDeploy(task, defaultResult, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	const connected = "printf '%s\\n' 'SSH 已连接到 Talkin 测试服务器'; "
	if got, err := os.ReadFile(logPath); err != nil || string(got) != connected+mirrorDeploymentAnalysis+"exec \"$HOME\"/build user\n" {
		t.Fatalf("default deployment must run the build without extra arguments: %q, %v", got, err)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if err := w.deployTalkinTest(task, result, step, "testserver"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	want := connected + mirrorDeploymentAnalysis + "exec \"$HOME\"/build user\n" + connected + launchTalkinBackfill + "\n"
	if string(got) != want {
		t.Fatalf("SSH commands = %q, want %q", got, want)
	}
}
