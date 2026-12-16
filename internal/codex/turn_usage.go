package codex

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type cachedUsage struct {
	CachedInputTokens *int64
	Tokens            *int64
	QuotaPercent      *int32
}

func usagePath(id string) string {
	root, err := os.UserCacheDir()
	if err != nil || id == "" {
		return ""
	}
	return filepath.Join(root, "workflow-automation", "turn-usage", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
}

func cacheUsage(path string, usage cachedUsage) {
	if path == "" || (usage.Tokens == nil && usage.QuotaPercent == nil && usage.CachedInputTokens == nil) {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".usage-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(usage)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), path)
	}
}

func restoreUsage(path string, m *Message) {
	data, err := os.ReadFile(path)
	var usage cachedUsage
	if err == nil && json.Unmarshal(data, &usage) == nil {
		if m.Tokens == nil {
			m.Tokens = usage.Tokens
		}
		if m.QuotaPercent == nil {
			m.QuotaPercent = usage.QuotaPercent
		}
		if m.CachedInputTokens == nil {
			m.CachedInputTokens = usage.CachedInputTokens
		}
	}
}
