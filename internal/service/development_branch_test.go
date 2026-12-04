package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workflow-automation/internal/domain"
)

func TestPrepareDevelopmentBranchUsesHistoryAndPreservesChanges(t *testing.T) {
	ctx := context.Background()
	temp := t.TempDir()
	root := filepath.Join(temp, "repo")
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		output, err := gitReleaseValue(ctx, root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return output
	}
	run("init", "-b", "dev")
	run("config", "user.name", "Workbench Test")
	run("config", "user.email", "workbench@example.test")
	path := filepath.Join(root, "report.txt")
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "baseline", 0644)
	run("add", ".")
	run("commit", "-m", "baseline")
	run("branch", "fix/report-history")
	write(path, "待处理的本地变更", 0644)
	cli := filepath.Join(temp, "codex")
	write(cli, "#!/bin/sh\ninput=$(cat)\nprintf '%s' \"$input\" | grep -q 'fix/report-history' || exit 1\nprintf '%s' \"$input\" | grep -q '修复统计错误' || exit 1\nprintf 'fix-report-count\\n'\n", 0755)
	t.Setenv("CODEX_BIN", cli)

	other := filepath.Join(temp, "read-only-repo")
	gitTestRun(t, temp, "clone", "-q", root, other)
	task := &domain.Task{ID: "abc12345-test", RepositoryPath: temp, Description: "修复统计错误",
		Result: map[string]any{"planRepositories": []string{"repo"}}}
	w := New(&recoveryStore{task: task})
	branch, err := w.prepareDevelopmentBranch(ctx, *task, "修复报表统计")
	if err != nil || branch != "fix-report-count" || run("branch", "--show-current") != branch {
		t.Fatalf("unexpected development branch %q: %v", branch, err)
	}
	if output, err := gitReleaseValue(ctx, other, "branch", "--show-current"); err != nil || output != "dev" {
		t.Fatalf("仅供阅读的仓库切换了分支: %q, %v", output, err)
	}
	if output, err := gitReleaseValue(ctx, other, "branch", "--list", branch); err != nil || output != "" {
		t.Fatalf("仅供阅读的仓库创建了分支: %q, %v", output, err)
	}
	if !strings.Contains(run("diff"), "+待处理的本地变更") {
		t.Fatal("local workspace changes were lost")
	}
}
