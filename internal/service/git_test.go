package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

type gitTestStore struct {
	data.WorkflowStore
	dir      string
	archived bool
}

func (s *gitTestStore) GetTask(context.Context, string) (domain.Task, error) {
	status := "paused"
	if s.archived {
		status = "archived"
	}
	return domain.Task{ID: "task", RepositoryPath: s.dir, Status: status}, nil
}
func gitTestRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}
func gitTestInit(t *testing.T, dir string, commit bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, dir, "init", "-b", "main")
	gitTestRun(t, dir, "config", "core.hooksPath", "/dev/null")
	gitTestRun(t, dir, "config", "user.name", "Workflow Git Test")
	gitTestRun(t, dir, "config", "user.email", "workflow-test@example.invalid")
	if commit {
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("initial\n"), 0644); err != nil {
			t.Fatal(err)
		}
		gitTestRun(t, dir, "add", ".")
		gitTestRun(t, dir, "commit", "--no-gpg-sign", "-m", "initial")
	}
}

func TestGitDiscoversMultipleReposAndWorktree(t *testing.T) {
	base := t.TempDir()
	gitTestInit(t, filepath.Join(base, "frontend"), true)
	gitTestInit(t, filepath.Join(base, "backend"), false)
	gitTestInit(t, filepath.Join(base, "node_modules", "ignored"), false)
	worktree := filepath.Join(base, "linked")
	gitTestRun(t, filepath.Join(base, "frontend"), "worktree", "add", "-b", "linked", worktree)
	workflow := New(&gitTestStore{dir: base})
	repos, err := workflow.GitRepositories(context.Background(), "task")
	if err != nil {
		t.Fatal(err)
	}
	if len(repos.List) != 3 {
		t.Fatalf("expected 3 repos: %+v", repos)
	}
	info, err := workflow.GitInfo(context.Background(), "task", "backend")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Unborn || info.Branch != "main" {
		t.Fatalf("bad unborn state: %+v", info)
	}
	if err := workflow.GitOperation(context.Background(), "task", "backend", "create", "feature"); err == nil {
		t.Fatal("created branch without first commit")
	}
}

func TestGitStatusAndDiffAllChangeKinds(t *testing.T) {
	dir := t.TempDir()
	gitTestInit(t, dir, true)
	workflow := New(&gitTestStore{dir: dir})
	ctx := context.Background()
	os.WriteFile(filepath.Join(dir, "file.txt"), []byte("staged\n"), 0644)
	gitTestRun(t, dir, "add", "file.txt")
	os.WriteFile(filepath.Join(dir, "file.txt"), []byte("unstaged\n"), 0644)
	special := "中文 file\nname.txt"
	os.WriteFile(filepath.Join(dir, special), []byte("new content\n"), 0644)
	os.WriteFile(filepath.Join(dir, "binary.bin"), []byte{0, 1, 2}, 0644)
	info, err := workflow.GitInfo(ctx, "task", ".")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range info.Files {
		if f.Path == "file.txt" && f.Staged && f.Unstaged {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing staged + unstaged: %+v", info.Files)
	}
	diff, err := workflow.GitDiff(ctx, "task", ".", "file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff.Staged, "+staged") || !strings.Contains(diff.Unstaged, "+unstaged") {
		t.Fatalf("bad diff: %+v", diff)
	}
	diff, err = workflow.GitDiff(ctx, "task", ".", special)
	if err != nil || diff.Content != "new content\n" {
		t.Fatalf("untracked unicode/newline path: %+v %v", diff, err)
	}
	diff, err = workflow.GitDiff(ctx, "task", ".", "binary.bin")
	if err != nil || !diff.Binary {
		t.Fatalf("binary preview: %+v %v", diff, err)
	}
	if err := workflow.GitOperation(ctx, "task", ".", "checkout", "main"); err == nil {
		t.Fatal("checkout permitted dirty worktree")
	}
}

func TestGitRejectsOutsidePathsAndLiteralPathspec(t *testing.T) {
	base := t.TempDir()
	inside := filepath.Join(base, "inside")
	outside := t.TempDir()
	gitTestInit(t, inside, true)
	gitTestInit(t, outside, true)
	os.Symlink(outside, filepath.Join(base, "escape"))
	os.Symlink(filepath.Join(outside, "file.txt"), filepath.Join(inside, "outside.txt"))
	workflow := New(&gitTestStore{dir: base})
	ctx := context.Background()
	for _, selector := range []string{outside, "../outside", "escape"} {
		if _, err := workflow.GitInfo(ctx, "task", selector); err == nil {
			t.Fatalf("accepted outside repository %q", selector)
		}
	}
	for _, path := range []string{"../secret", filepath.Join(outside, "file.txt"), "outside.txt"} {
		if _, err := workflow.GitDiff(ctx, "task", "inside", path); err == nil {
			t.Fatalf("accepted outside file %q", path)
		}
	}
	path := ":(glob)*.txt"
	os.WriteFile(filepath.Join(inside, path), []byte("literal\n"), 0644)
	diff, err := workflow.GitDiff(ctx, "task", "inside", path)
	if err != nil || diff.Content != "literal\n" {
		t.Fatalf("path treated as Git pattern: %+v %v", diff, err)
	}
}

func TestGitLocalBranchOperations(t *testing.T) {
	dir := t.TempDir()
	gitTestInit(t, dir, true)
	workflow := New(&gitTestStore{dir: dir})
	ctx := context.Background()
	for _, op := range []struct{ operation, branch string }{{"create", "feature/test"}, {"checkout", "main"}} {
		if err := workflow.GitOperation(ctx, "task", ".", op.operation, op.branch); err != nil {
			t.Fatal(err)
		}
	}
	info, err := workflow.GitInfo(ctx, "task", ".")
	if err != nil || info.Branch != "main" {
		t.Fatalf("did not switch: %+v %v", info, err)
	}
	for _, op := range []struct{ operation, branch string }{{"checkout", "-bad"}, {"checkout", "unknown"}, {"create", "bad name"}, {"pull", ""}, {"fetch", ""}, {"reset", ""}} {
		if err := workflow.GitOperation(ctx, "task", ".", op.operation, op.branch); err == nil {
			t.Fatalf("accepted %+v", op)
		}
	}
	workflow = New(&gitTestStore{dir: dir, archived: true})
	if err := workflow.GitOperation(ctx, "task", ".", "create", "blocked"); err == nil {
		t.Fatal("archived repository mutated")
	}
}

func TestGitRemoteOperationsUseOnlyTemporaryLocalRemote(t *testing.T) {
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	os.MkdirAll(remote, 0755)
	gitTestRun(t, remote, "init", "--bare")
	local := filepath.Join(base, "local")
	gitTestInit(t, local, true)
	gitTestRun(t, local, "remote", "add", "origin", remote)
	gitTestRun(t, local, "push", "-u", "origin", "main")
	gitTestRun(t, local, "branch", "feature/remote")
	gitTestRun(t, local, "push", "origin", "feature/remote")
	gitTestRun(t, local, "branch", "-D", "feature/remote")
	workflow := New(&gitTestStore{dir: local})
	ctx := context.Background()
	if err := workflow.GitOperation(ctx, "task", ".", "fetch", ""); err != nil {
		t.Fatal(err)
	}
	if err := workflow.GitOperation(ctx, "task", ".", "track", "origin/feature/remote"); err != nil {
		t.Fatal(err)
	}
	if err := workflow.GitOperation(ctx, "task", ".", "checkout", "main"); err != nil {
		t.Fatal(err)
	}
	producer := filepath.Join(base, "producer")
	gitTestRun(t, base, "clone", "--branch", "main", remote, producer)
	os.WriteFile(filepath.Join(producer, "file.txt"), []byte("remote update\n"), 0644)
	gitTestRun(t, producer, "add", ".")
	gitTestRun(t, producer, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "--no-gpg-sign", "-m", "update")
	gitTestRun(t, producer, "push", "origin", "main")
	if err := workflow.GitOperation(ctx, "task", ".", "pull", ""); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(local, "file.txt"))
	if err != nil || string(content) != "remote update\n" {
		t.Fatalf("did not pull: %s %v", content, err)
	}
}

func TestGitFileActionsAndStash(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	gitTestInit(t, dir, true)
	w := New(&gitTestStore{dir: dir})
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	operate := func(action, target string) {
		t.Helper()
		if err := w.GitOperation(ctx, "task", ".", action, target); err != nil {
			t.Fatal(err)
		}
	}
	write("file.txt", "staged")
	operate("stage_file", "file.txt")
	write("file.txt", "unstaged")
	operate("discard_file", "file.txt")
	if content, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || string(content) != "staged" {
		t.Fatalf("discard did not preserve staged content: %q, %v", content, err)
	}
	operate("unstage_file", "file.txt")
	write("extra.txt", "untracked")
	operate("stash", "")
	info, err := w.GitInfo(ctx, "task", ".")
	if err != nil || len(info.Files) != 0 || len(info.Stashes) != 1 {
		t.Fatalf("unexpected stash state: %+v, %v", info, err)
	}
	operate("apply_stash", info.Stashes[0])
	operate("discard_file", "extra.txt")
	if _, err := os.Stat(filepath.Join(dir, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("discard did not remove the untracked file: %v", err)
	}
	info, err = w.GitInfo(ctx, "task", ".")
	if err != nil || len(info.Files) != 1 || info.Files[0].Staged || !info.Files[0].Unstaged || len(info.Stashes) != 1 {
		t.Fatalf("apply should preserve the stash and restore the unstaged edit: %+v, %v", info, err)
	}
}

func TestGitDiscardUnstagedPreservesIndex(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	gitTestInit(t, dir, true)
	w := New(&gitTestStore{dir: dir})
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("file.txt", "staged")
	write("deleted.txt", "staged addition")
	write(".gitignore", "ignored.txt\n")
	gitTestRun(t, dir, "add", "file.txt", "deleted.txt", ".gitignore")
	write("file.txt", "unstaged")
	write("[new].txt", "untracked")
	write("ignored.txt", "ignored")
	if err := os.Remove(filepath.Join(dir, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	before := gitTestRun(t, dir, "write-tree")
	if err := w.GitOperation(ctx, "task", ".", "discard_unstaged", ""); err != nil {
		t.Fatal(err)
	}
	if after := gitTestRun(t, dir, "write-tree"); before != after {
		t.Fatalf("index tree changed from %q to %q", before, after)
	}
	if diff := gitTestRun(t, dir, "diff", "--name-only"); diff != "" {
		t.Fatalf("working tree still differs from index: %s", diff)
	}
	if _, err := os.Stat(filepath.Join(dir, "[new].txt")); !os.IsNotExist(err) {
		t.Fatalf("untracked file still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ignored.txt")); err != nil {
		t.Fatalf("ignored file was removed: %v", err)
	}
}
