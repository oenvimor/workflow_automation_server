package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseGitPausesForConflictAndResumesAfterMerge(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("CODEX_BIN", filepath.Join(dir, "unavailable-codex"))
	remote := filepath.Join(dir, "remote.git")
	repo := filepath.Join(dir, "work")
	run := func(cwd string, args ...string) string {
		t.Helper()
		value, err := git(ctx, cwd, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(value)
	}
	write := func(cwd, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cwd, name), []byte(value+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	run(dir, "init", "--bare", remote)
	run(dir, "init", "-b", "dev", repo)
	run(repo, "config", "user.name", "Release Test")
	run(repo, "config", "user.email", "release@example.test")
	run(repo, "remote", "add", "origin", remote)
	write(repo, "feature.txt", "baseline")
	write(repo, "unrelated.txt", "baseline")
	run(repo, "add", ".")
	run(repo, "commit", "-m", "baseline")
	run(repo, "branch", "feature")
	write(repo, "feature.txt", "dev edit")
	run(repo, "commit", "-am", "dev edit")
	run(repo, "push", "-u", "origin", "dev")
	devBefore := run(remote, "rev-parse", "dev")
	run(repo, "switch", "feature")
	write(repo, "feature.txt", "feature edit")
	write(repo, "unrelated.txt", "keep staged")
	run(repo, "add", "--", "unrelated.txt")

	releaseRepo := &releaseRepository{Path: ".", Files: []string{"feature.txt"}}
	defer func() {
		if releaseRepo.Worktree != "" {
			_, _ = git(ctx, repo, "worktree", "remove", "--force", "--", releaseRepo.Worktree)
		}
	}()
	result := map[string]any{"changes": []change{{File: "feature.txt", Summary: "调整功能分支的业务内容"}}}
	update := func(string) error { return nil }
	w := &Workflow{}
	waiting, err := w.releaseGitRepository(ctx, repo, releaseRepo, result, update)
	if err != nil || !waiting || releaseRepo.Done {
		t.Fatalf("expected release to wait for review, got waiting=%t, err=%v", waiting, err)
	}
	if dev := run(remote, "rev-parse", "dev"); dev != devBefore {
		t.Fatal("dev was pushed before conflict approval")
	}
	if branch := run(repo, "branch", "--show-current"); branch != "feature" {
		t.Fatalf("working branch changed: %s", branch)
	}
	if staged := run(repo, "diff", "--cached", "--name-only"); staged != "unrelated.txt" {
		t.Fatalf("unrelated staged changes lost or included: %s", staged)
	}
	conflict := releaseValue[releaseConflict](result["releaseConflict"])
	if len(conflict.Files) != 1 || !strings.Contains(conflict.Files[0].Diff, "feature edit") ||
		!strings.Contains(conflict.Files[0].Diff, "dev edit") || conflict.Files[0].Suggestion == "" {
		t.Fatalf("unexpected conflict review: %+v", conflict)
	}
	write(releaseRepo.Worktree, "feature.txt", "approved combined edit")
	run(releaseRepo.Worktree, "add", "--", "feature.txt")
	if hash, err := releaseIndexHash(ctx, releaseRepo.Worktree, conflict.Files); err != nil || hash != conflict.IndexHash {
		t.Fatalf("non-conflicting index changed: %q, %v", hash, err)
	}
	run(releaseRepo.Worktree, "commit", "--no-edit")
	if subject := run(releaseRepo.Worktree, "log", "-1", "--format=%s"); !strings.HasPrefix(subject, "Merge commit ") {
		t.Fatalf("expected Git's default merge subject after resolving conflicts, got %q", subject)
	}
	releaseRepo.Merged = run(releaseRepo.Worktree, "rev-parse", "HEAD")
	waiting, err = w.releaseGitRepository(ctx, repo, releaseRepo, result, update)
	if err != nil || waiting || !releaseRepo.Done {
		t.Fatalf("expected release to finish after approval, got waiting=%t, err=%v", waiting, err)
	}
	if got := run(remote, "show", "dev:feature.txt"); got != "approved combined edit" {
		t.Fatalf("unexpected dev content: %s", got)
	}
	if got := run(remote, "show", "dev:unrelated.txt"); got != "baseline" {
		t.Fatalf("unrelated staging leaked into dev: %s", got)
	}
}

func TestReleaseCommandPreservesDeploymentArgumentBoundaries(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "deploy")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '<%s>\\n' \"$@\" > argv.txt\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := runReleaseCommand(context.Background(), dir, `["./deploy","buddy"]`, "--message", "two words", "$literal"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "argv.txt"))
	if err != nil || string(got) != "<buddy>\n<--message>\n<two words>\n<$literal>\n" {
		t.Fatalf("unexpected deployment argv: %q, %v", got, err)
	}
}

func TestTalkinReleaseStagesWholeTreeAndReturnsToFeature(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	ctx := context.Background()
	dir := t.TempDir()
	remote, repo := filepath.Join(dir, "remote.git"), filepath.Join(dir, "talkingo")
	run := func(cwd string, args ...string) string {
		t.Helper()
		value, err := git(ctx, cwd, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(value)
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_BIN", filepath.Join(dir, "codex"))
	write(filepath.Join(dir, "codex"), `#!/bin/sh
case "$PWD" in */workflow-commit-message-*) ;; *) exit 1 ;; esac
[ "$6" = --model ] && [ "$7" = gpt-5.6-luna ] && [ "$8" = -c ] &&
  [ "$9" = 'model_reasoning_effort="low"' ] || exit 1
grep -q '+latest value' || exit 1
printf '更新跟踪文件并添加新文件\n'`)
	run(dir, "init", "--bare", remote)
	run(dir, "init", "-b", "dev", repo)
	run(repo, "config", "user.name", "Release Test")
	run(repo, "config", "user.email", "release@example.test")
	run(repo, "remote", "add", "origin", remote)
	write(filepath.Join(repo, "tracked.txt"), "baseline")
	run(repo, "add", ".")
	run(repo, "commit", "-m", "baseline")
	run(repo, "branch", "feature")
	write(filepath.Join(repo, "dev-only.txt"), "dev change")
	run(repo, "add", "dev-only.txt")
	run(repo, "commit", "-m", "dev change")
	run(repo, "push", "-u", "origin", "dev")
	run(repo, "switch", "feature")
	if changed, err := hasTalkinReleaseChanges(ctx, repo); err != nil || changed {
		t.Fatalf("clean feature without unpublished commits: changed=%t, err=%v", changed, err)
	}
	run(repo, "switch", "-c", "main")
	write(filepath.Join(repo, "main-only.txt"), "other branch change")
	run(repo, "add", ".")
	run(repo, "commit", "-m", "main-only change")
	if changed, err := hasTalkinReleaseChanges(ctx, repo); err != nil || changed {
		t.Fatalf("clean main is out of release scope: changed=%t, err=%v", changed, err)
	}
	run(repo, "switch", "feature")
	write(filepath.Join(repo, "feature-only.txt"), "feature change")
	run(repo, "add", ".")
	run(repo, "commit", "-m", "feature-only change")
	if changed, err := hasTalkinReleaseChanges(ctx, repo); err != nil || !changed {
		t.Fatalf("clean feature with unpublished commits: changed=%t, err=%v", changed, err)
	}
	write(filepath.Join(repo, "tracked.txt"), "staged value")
	run(repo, "add", ".")
	write(filepath.Join(repo, "tracked.txt"), "latest value")
	write(filepath.Join(repo, "new.txt"), "new file")
	if changed, err := hasTalkinReleaseChanges(ctx, repo); err != nil || !changed {
		t.Fatalf("working tree changes: changed=%t, err=%v", changed, err)
	}

	releaseRepo := &releaseRepository{Path: ".", StageAll: true}
	var progress []string
	result := map[string]any{}
	waiting, err := (&Workflow{}).releaseGitRepository(ctx, repo, releaseRepo, result, func(activity string) error {
		progress = append(progress, activity)
		return nil
	})
	if err != nil || waiting || !releaseRepo.Done {
		t.Fatalf("unexpected release state: waiting=%t, repo=%+v, err=%v", waiting, releaseRepo, err)
	}
	if branch := run(repo, "branch", "--show-current"); branch != "feature" {
		t.Fatalf("expected original branch, got %s", branch)
	}
	if got := run(remote, "show", "dev:tracked.txt"); got != "latest value" {
		t.Fatalf("latest unstaged change missing: %s", got)
	}
	if got := run(remote, "show", "dev:new.txt"); got != "new file" {
		t.Fatalf("untracked file missing: %s", got)
	}
	if got := run(remote, "log", "-1", "--format=%s", "feature"); got != "更新跟踪文件并添加新文件" {
		t.Fatalf("expected a subject generated from the staged patch, got %q", got)
	}
	if got := run(remote, "log", "-1", "--format=%s", "dev"); !strings.HasPrefix(got, "Merge commit ") {
		t.Fatalf("expected Git's default merge subject, got %q", got)
	}
	actions := strings.Join(progress, "|")
	if !strings.Contains(actions, "切换到 dev|同步本地 dev|合入 dev|推送已合并的 dev|切回原开发分支 feature") {
		t.Fatalf("unexpected action order: %s", actions)
	}
}

func TestCommitMessageUsesLowestAvailableModelAndEffort(t *testing.T) {
	efforts := func(values ...string) []any {
		options := make([]any, 0, len(values))
		for _, value := range values {
			options = append(options, map[string]any{"reasoningEffort": value})
		}
		return options
	}
	models := []map[string]any{
		{"model": "gpt-6.3-astra", "supportedReasoningEfforts": efforts("low", "medium", "high")},
		{"id": "gpt-6-luna", "supportedReasoningEfforts": efforts("minimal", "low", "high")},
		{"model": "gpt-5.6-luna", "hidden": true, "supportedReasoningEfforts": efforts("low")},
	}
	if model, effort := commitMessageModel(models); model != "gpt-6-luna" || effort != "minimal" {
		t.Fatalf("got %s / %s", model, effort)
	}
}

func TestCommitSubjectUsesConcreteChangesForSelectedFiles(t *testing.T) {
	result := map[string]any{"changes": []change{
		{File: "talkingo/app/user/repair.go", Summary: "修复重复发放用户奖励"},
		{File: "talkin_buddy/app/other.go", Summary: "新增房间筛选"},
	}}
	subject := releaseFileSummaries("/tmp/talkingo", []string{"app/user/repair.go"}, result)
	if subject != "修复重复发放用户奖励" || conciseBusinessSubject("更新本次提交的 4 个文件") != "" {
		t.Fatalf("unexpected business subject %q", subject)
	}
}

func TestConciseBusinessSubjectKeepsOneSentence(t *testing.T) {
	tests := map[string]string{
		"修复版本范围。补充技术细节":      "修复版本范围",
		"修复版本范围；补充技术细节":      "修复版本范围",
		"支持 1.10.0 版本。补充第二句": "支持 1.10.0 版本",
		"修复发布流程\n\n详细正文":     "修复发布流程",
	}
	for input, want := range tests {
		if got := conciseBusinessSubject(input); got != want {
			t.Errorf("conciseBusinessSubject(%q) = %q, want %q", input, got, want)
		}
	}
}
