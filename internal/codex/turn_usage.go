package codex

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"workflow-automation/internal/diagnostics"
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

// 消息缓存沿用旧格式，不参与任务汇总。已绑定的会话不借用活动轮次补缺失 ID。
func (p *process) cacheSample(raw json.RawMessage) {
	var n usageNotice
	if json.Unmarshal(raw, &n) != nil || n.TokenUsage == nil {
		return
	}
	p.usage.mu.Lock()
	thread, current := p.usage.thread, p.usage.current
	p.usage.mu.Unlock()
	if thread != "" && (n.ThreadID != thread || n.TurnID == "" || n.TurnID != current) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	id := n.TurnID
	if id == "" {
		id = p.activeTurnID
	}
	if id == "" {
		return
	}
	if p.turnTokens == nil {
		p.turnTokens = map[string]int64{}
	}
	if p.turnCachedInputTokens == nil {
		p.turnCachedInputTokens = map[string]int64{}
	}
	t := diagnostics.Turn{ID: id}
	if value, ok := p.turnTokens[id]; ok {
		t.Total = &value
	}
	if value, ok := p.turnCachedInputTokens[id]; ok {
		t.Cached = &value
	}
	cp := &p.cacheCheckpoint
	if cp.Current == "" {
		// 仅为兼容旧消息首样本，使用最近一次可见调用作为本地展示起点。
		baseline := func(total, last *int64) *int64 {
			if total == nil || last == nil || *last < 0 || *total < *last {
				return nil
			}
			v := *total - *last
			return &v
		}
		sample := n.TokenUsage
		cp.High.Total = baseline(sample.Total.Total, sample.Last.Total)
		cp.High.Cached = baseline(sample.Total.Cached, sample.Last.Cached)
	}
	cp.Current = id
	t.Apply(cp, diagnostics.Event{Sample: n.TokenUsage})
	if t.Total != nil {
		p.turnTokens[id] = *t.Total
	}
	if t.Cached != nil {
		p.turnCachedInputTokens[id] = *t.Cached
	}
}
