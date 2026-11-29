package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Keep snapshot costs bounded. An unavailable snapshot does not renew the retry budget.
func (w *Workflow) developmentSnapshot(taskID string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	repos, err := w.GitRepositories(ctx, taskID)
	if err != nil || len(repos.List) == 0 {
		return ""
	}
	hash := sha256.New()
	var bytesRead int64
	for _, repo := range repos.List {
		status, err := git(ctx, repo.Root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=all")
		if err != nil {
			return ""
		}
		fmt.Fprintf(hash, "%s\x00%s\x00", repo.Root, status)
		for _, entry := range strings.Split(status, "\x00") {
			if len(entry) < 4 {
				continue
			}
			if ctx.Err() != nil {
				return ""
			}
			path := filepath.Join(repo.Root, entry[3:])
			if !withinDirectory(repo.Root, path) {
				return ""
			}
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue // Deleted from the worktree. The status entry already records it.
			}
			if err != nil {
				return ""
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(path)
				if err != nil {
					return ""
				}
				fmt.Fprintf(hash, "%s\x00", target)
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if info.Size() > (16<<20)-bytesRead {
				return ""
			}
			file, err := os.Open(path)
			if err != nil {
				return ""
			}
			fmt.Fprintf(hash, "%d\x00", info.Size())
			n, err := io.Copy(hash, io.LimitReader(file, (16<<20)-bytesRead+1))
			_ = file.Close()
			bytesRead += n
			if err != nil || n != info.Size() {
				return ""
			}
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}
