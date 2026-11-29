package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseGitPausesForConflictAndResumesAfterMerge(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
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
	result := map[string]any{}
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
	fakeCodex := filepath.Join(dir, "codex")
	write(fakeCodex, "#!/bin/sh\nprintf 'feat: release reviewed worktree\\n'")
	t.Setenv("CODEX_BIN", fakeCodex)
	run(dir, "init", "--bare", remote)
	run(dir, "init", "-b", "dev", repo)
	run(repo, "config", "user.name", "Release Test")
	run(repo, "config", "user.email", "release@example.test")
	run(repo, "remote", "add", "origin", remote)
	write(filepath.Join(repo, "tracked.txt"), "baseline")
	run(repo, "add", ".")
	run(repo, "commit", "-m", "baseline")
	run(repo, "push", "-u", "origin", "dev")
	run(repo, "switch", "-c", "feature")
	write(filepath.Join(repo, "tracked.txt"), "staged value")
	run(repo, "add", ".")
	write(filepath.Join(repo, "tracked.txt"), "latest value")
	write(filepath.Join(repo, "new.txt"), "new file")

	releaseRepo := &releaseRepository{Path: ".", StageAll: true}
	var progress []string
	waiting, err := (&Workflow{}).releaseGitRepository(ctx, repo, releaseRepo, map[string]any{}, func(activity string) error {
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
	if got := run(remote, "log", "-1", "--format=%s", "feature"); got != "发布已审核改动" {
		t.Fatalf("English subject was not replaced by the Chinese fallback: %s", got)
	}
	actions := strings.Join(progress, "|")
	if !strings.Contains(actions, "切换到 dev|同步本地 dev|合入 dev|推送已合并的 dev|切回原开发分支 feature") {
		t.Fatalf("unexpected action order: %s", actions)
	}
}
