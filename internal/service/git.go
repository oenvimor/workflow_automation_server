package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const maxGitOutput = 2 * 1024 * 1024

type GitFile struct {
	Path     string `json:"path"`
	Status   string `json:"status"`
	Staged   bool   `json:"staged"`
	Unstaged bool   `json:"unstaged"`
}
type GitBranch struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"`
}
type GitRepository struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Root string `json:"root"`
}
type GitRepositories struct {
	List    []GitRepository `json:"list"`
	Limited bool            `json:"limited"`
}
type GitInfo struct {
	IsRepository bool        `json:"isRepository"`
	Root         string      `json:"root"`
	Branch       string      `json:"branch"`
	Detached     bool        `json:"detached"`
	Unborn       bool        `json:"unborn"`
	Upstream     string      `json:"upstream"`
	Ahead        int         `json:"ahead"`
	Behind       int         `json:"behind"`
	HasRemote    bool        `json:"hasRemote"`
	Branches     []GitBranch `json:"branches"`
	Files        []GitFile   `json:"files"`
	Stashes      []string    `json:"stashes,omitempty"`
}
type GitDiff struct {
	Staged    string `json:"staged"`
	Unstaged  string `json:"unstaged"`
	Content   string `json:"content"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
}

// Serialize manual Git changes per repository, including across different tasks.
var gitOperationLocks sync.Map

func (w *Workflow) gitTaskDirectory(ctx context.Context, id string) (string, error) {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(task.RepositoryPath)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(root)
}

func withinDirectory(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func repositoryRoot(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(strings.TrimSuffix(out, "\n"))
}

// A repository selector is always relative to the directory assigned to the task.
func (w *Workflow) resolveGitRepository(ctx context.Context, id, selector string) (string, error) {
	base, err := w.gitTaskDirectory(ctx, id)
	if err != nil {
		return "", err
	}
	if selector == "" || selector == "." {
		return repositoryRoot(ctx, base)
	}
	if filepath.IsAbs(selector) {
		return "", fmt.Errorf("仓库必须位于任务目录内")
	}
	candidate, err := filepath.EvalSymlinks(filepath.Join(base, filepath.Clean(selector)))
	if err != nil {
		return "", err
	}
	if !withinDirectory(base, candidate) {
		return "", fmt.Errorf("仓库超出任务目录范围")
	}
	root, err := repositoryRoot(ctx, candidate)
	if err != nil {
		return "", err
	}
	if root != candidate {
		return "", fmt.Errorf("请选择扫描到的仓库根目录")
	}
	return root, nil
}

func (w *Workflow) GitRepositories(ctx context.Context, id string) (GitRepositories, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return GitRepositories{}, fmt.Errorf("未找到 Git 可执行文件：%w", err)
	}
	base, err := w.gitTaskDirectory(ctx, id)
	if err != nil {
		return GitRepositories{}, err
	}
	return scanGitRepositories(ctx, base)
}

func scanGitRepositories(ctx context.Context, base string) (GitRepositories, error) {
	scanCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result := GitRepositories{List: []GitRepository{}}
	seen := map[string]bool{}
	add := func(path, root string) {
		if seen[root] {
			return
		}
		seen[root] = true
		result.List = append(result.List, GitRepository{Path: filepath.ToSlash(path), Name: filepath.Base(root), Root: root})
	}
	if root, err := repositoryRoot(scanCtx, base); err == nil {
		add(".", root)
	}
	skip := map[string]bool{".git": true, "node_modules": true, "vendor": true, ".venv": true, "venv": true, "dist": true, "build": true, "tmp": true, ".cache": true, ".idea": true}
	visited := 0
	var walk func(string, int)
	walk = func(dir string, depth int) {
		if scanCtx.Err() != nil || visited >= 5000 || len(result.List) >= 32 {
			result.Limited = true
			return
		}
		if depth > 4 {
			result.Limited = true
			return
		}
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			result.Limited = true
			return
		}
		for _, entry := range entries {
			if scanCtx.Err() != nil || visited >= 5000 || len(result.List) >= 32 {
				result.Limited = true
				return
			}
			visited++
			if !entry.IsDir() || skip[entry.Name()] {
				continue
			}
			child := filepath.Join(dir, entry.Name())
			if _, err := os.Lstat(filepath.Join(child, ".git")); err == nil {
				if root, err := repositoryRoot(scanCtx, child); err == nil && root == child {
					rel, _ := filepath.Rel(base, root)
					add(rel, root)
				}
			}
			walk(child, depth+1)
		}
	}
	walk(base, 1)
	sort.Slice(result.List, func(i, j int) bool { return result.List[i].Path < result.List[j].Path })
	return result, nil
}

func (w *Workflow) GitInfo(ctx context.Context, id, selector string) (GitInfo, error) {
	root, err := w.resolveGitRepository(ctx, id, selector)
	if err != nil {
		return GitInfo{}, err
	}
	info := GitInfo{IsRepository: true, Root: root, Branches: []GitBranch{}, Files: []GitFile{}}
	branch, branchErr := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if branchErr == nil {
		info.Branch = strings.TrimSpace(branch)
	} else {
		info.Detached = true
		sha, err := git(ctx, root, "rev-parse", "--short", "HEAD")
		if err != nil {
			return info, err
		}
		info.Branch = strings.TrimSpace(sha)
	}
	_, headErr := git(ctx, root, "rev-parse", "--verify", "HEAD")
	info.Unborn = headErr != nil
	branches, err := git(ctx, root, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return info, err
	}
	for _, ref := range strings.Split(strings.TrimSpace(branches), "\n") {
		if ref == "" || strings.HasSuffix(ref, "/HEAD") {
			continue
		}
		remote := strings.HasPrefix(ref, "refs/remotes/")
		name := strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
		info.Branches = append(info.Branches, GitBranch{Name: name, Remote: remote})
	}
	if info.Unborn && info.Branch != "" {
		info.Branches = append(info.Branches, GitBranch{Name: info.Branch})
	}
	remotes, err := git(ctx, root, "remote")
	if err != nil {
		return info, err
	}
	info.HasRemote = strings.TrimSpace(remotes) != ""
	if upstream, err := git(ctx, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
		info.Upstream = strings.TrimSpace(upstream)
		if counts, err := git(ctx, root, "rev-list", "--left-right", "--count", "HEAD...@{upstream}"); err == nil {
			parts := strings.Fields(counts)
			if len(parts) == 2 {
				info.Ahead, _ = strconv.Atoi(parts[0])
				info.Behind, _ = strconv.Atoi(parts[1])
			}
		}
	}
	status, err := git(ctx, root, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return info, err
	}
	for _, entry := range strings.Split(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		info.Files = append(info.Files, GitFile{Path: entry[3:], Status: entry[:2], Staged: entry[0] != ' ' && entry[0] != '?', Unstaged: entry[1] != ' '})
	}
	if stashes, err := git(ctx, root, "stash", "list", "--format=%gd"); err == nil {
		info.Stashes = strings.Fields(stashes)
	}
	return info, nil
}

func (w *Workflow) GitDiff(ctx context.Context, id, selector, path string) (GitDiff, error) {
	root, err := w.resolveGitRepository(ctx, id, selector)
	if err != nil {
		return GitDiff{}, err
	}
	if path == "" || filepath.IsAbs(path) || !withinDirectory(root, filepath.Join(root, path)) {
		return GitDiff{}, fmt.Errorf("无效的文件路径")
	}
	tracked, err := git(ctx, root, "--literal-pathspecs", "ls-files", "-z", "--", path)
	if err != nil {
		return GitDiff{}, err
	}
	result := GitDiff{}
	if tracked == "" {
		status, err := git(ctx, root, "--literal-pathspecs", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--", path)
		if err != nil {
			return result, err
		}
		if !strings.HasPrefix(status, "?? ") {
			return result, fmt.Errorf("请选择改动列表中的文件")
		}
		full, err := filepath.EvalSymlinks(filepath.Join(root, path))
		if err != nil {
			return result, err
		}
		if !withinDirectory(root, full) {
			return result, fmt.Errorf("文件超出仓库范围")
		}
		file, err := os.Open(full)
		if err != nil {
			return result, err
		}
		defer file.Close()
		stat, err := file.Stat()
		if err != nil {
			return result, err
		}
		if !stat.Mode().IsRegular() {
			return result, fmt.Errorf("仅支持普通文件")
		}
		data, err := io.ReadAll(io.LimitReader(file, maxGitOutput+1))
		if err != nil {
			return result, err
		}
		if len(data) > maxGitOutput {
			data = data[:maxGitOutput]
			result.Truncated = true
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			result.Binary = true
			return result, nil
		}
		result.Content = string(data)
		return result, nil
	}
	staged, err := git(ctx, root, "--literal-pathspecs", "-c", "core.quotePath=false", "diff", "--no-ext-diff", "--no-textconv", "--cached", "--", path)
	if err != nil {
		return result, err
	}
	unstaged, err := git(ctx, root, "--literal-pathspecs", "-c", "core.quotePath=false", "diff", "--no-ext-diff", "--no-textconv", "--", path)
	if err != nil {
		return result, err
	}
	result.Staged, result.Unstaged = staged, unstaged
	return result, nil
}

func (w *Workflow) GitOperation(ctx context.Context, id, selector, operation, branch string) error {
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status == "archived" || task.ArchivedAt != nil {
		return fmt.Errorf("请先恢复任务")
	}
	if codexActive := withExecutionState(task).CodexActive; codexActive {
		return fmt.Errorf("Codex 正在执行，请先终止当前轮次再操作分支")
	}
	root, err := w.resolveGitRepository(ctx, id, selector)
	if err != nil {
		return err
	}
	lock, _ := gitOperationLocks.LoadOrStore(root, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	if !mutex.TryLock() {
		return fmt.Errorf("该仓库正在执行其他 Git 操作，请稍后重试")
	}
	defer mutex.Unlock()
	info, err := w.GitInfo(ctx, id, selector)
	if err != nil {
		return err
	}
	var args []string
	switch operation {
	case "discard_unstaged":
		var tracked, untracked bool
		for _, file := range info.Files {
			switch file.Status {
			case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
				return errors.New("工作区有未解决的合并冲突，请先处理冲突")
			case "??":
				untracked = true
			default:
				tracked = tracked || file.Unstaged
			}
		}
		if tracked {
			if _, err := git(ctx, root, "restore", "--worktree", "--", ":/"); err != nil {
				return err
			}
		}
		if untracked {
			_, err = git(ctx, root, "clean", "-f", "-d", "--")
			return err
		}
		return nil
	case "stage_file", "unstage_file", "discard_file":
		var file *GitFile
		for _, entry := range info.Files {
			if entry.Path == branch {
				file = &entry
				break
			}
		}
		if file == nil {
			return errors.New("The file has no pending changes.")
		}
		switch operation {
		case "stage_file":
			args = []string{"--literal-pathspecs", "add", "--", file.Path}
		case "unstage_file":
			if !file.Staged {
				return errors.New("The file is not staged.")
			}
			if info.Unborn {
				args = []string{"--literal-pathspecs", "rm", "-f", "--cached", "--", file.Path}
			} else {
				args = []string{"--literal-pathspecs", "restore", "--staged", "--", file.Path}
			}
		case "discard_file":
			if !file.Unstaged {
				return errors.New("The file has no working tree changes.")
			}
			if file.Status == "??" {
				args = []string{"--literal-pathspecs", "clean", "-f", "--", file.Path}
			} else {
				args = []string{"--literal-pathspecs", "restore", "--worktree", "--", file.Path}
			}
		}
	case "stash":
		if info.Unborn || len(info.Files) == 0 {
			return errors.New("There are no stashable changes.")
		}
		args = []string{"stash", "push", "--include-untracked"}
	case "apply_stash":
		if !slices.Contains(info.Stashes, branch) {
			return errors.New("Select an existing stash.")
		}
		args = []string{"stash", "apply", "--index", branch}
	case "checkout":
		if info.Unborn {
			return fmt.Errorf("当前仓库尚无提交，暂不能切换分支")
		}
		valid := false
		for _, b := range info.Branches {
			if b.Name == branch && !b.Remote {
				valid = true
				break
			}
		}
		if !valid || branch == "" || strings.HasPrefix(branch, "-") {
			return fmt.Errorf("请选择已有本地分支")
		}
		if len(info.Files) > 0 {
			return fmt.Errorf("工作区有未提交改动，请先处理后再切换分支")
		}
		args = []string{"switch", "--", branch}
	case "track":
		valid := false
		for _, b := range info.Branches {
			if b.Remote && b.Name == branch {
				valid = true
				break
			}
		}
		if !valid || strings.HasPrefix(branch, "-") {
			return fmt.Errorf("请选择已有远程分支")
		}
		if len(info.Files) > 0 {
			return fmt.Errorf("工作区有未提交改动，请先处理后再切换分支")
		}
		args = []string{"switch", "--track", "--", branch}
	case "create":
		if branch == "" || strings.HasPrefix(branch, "-") {
			return fmt.Errorf("请输入有效的分支名称")
		}
		if _, err := git(ctx, root, "check-ref-format", "--branch", branch); err != nil {
			return fmt.Errorf("分支名称格式无效")
		}
		if info.Unborn {
			return fmt.Errorf("当前仓库尚无提交，请完成首次提交后再新建分支")
		}
		args = []string{"switch", "-c", branch}
	case "fetch":
		if !info.HasRemote {
			return fmt.Errorf("仓库未配置远程地址")
		}
		args = []string{"fetch", "--all"}
	case "pull":
		if !info.HasRemote {
			return fmt.Errorf("仓库未配置远程地址")
		}
		if info.Detached || info.Upstream == "" {
			return fmt.Errorf("当前分支未关联上游，请先切换到跟踪远程的分支")
		}
		if len(info.Files) > 0 {
			return fmt.Errorf("工作区有未提交改动，请先处理后再拉取")
		}
		args = []string{"pull", "--ff-only"}
	case "push":
		if info.Detached || info.Upstream == "" {
			return fmt.Errorf("当前分支未关联上游，无法推送")
		}
		if info.Ahead < 1 {
			return fmt.Errorf("当前分支没有领先上游的提交")
		}
		args = []string{"push"}
	default:
		return fmt.Errorf("不支持的 Git 操作")
	}
	_, err = git(ctx, root, args...)
	return err
}

type gitBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *gitBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := maxGitOutput - b.Len()
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = b.Buffer.Write(p[:remaining])
	}
	if n > remaining {
		b.overflow = true
	}
	return n, nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_SSH_COMMAND=ssh -oBatchMode=yes -oConnectTimeout=10")
	cmd.Dir = dir
	output := &gitBuffer{}
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("Git 操作超时或已取消：%w", ctx.Err())
	}
	if err != nil {
		var missing *exec.Error
		if errors.As(err, &missing) {
			return "", fmt.Errorf("无法运行 Git：%w", err)
		}
		return "", fmt.Errorf("Git 操作失败：%s", strings.TrimSpace(output.String()))
	}
	if output.overflow {
		return "", fmt.Errorf("Git 输出超过 2MB，请缩小文件或改动范围")
	}
	return output.String(), nil
}
