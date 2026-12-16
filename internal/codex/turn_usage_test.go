package codex

import (
	"encoding/json"
	"testing"
)

func TestTurnUsageUsesCumulativeDifference(t *testing.T) {
	p := &process{activeTurnID: "turn", turnTokens: map[string]int64{}}
	for _, payload := range []string{
		`{"tokenUsage":{"total":{"cachedInputTokens":80,"totalTokens":100},"last":{"cachedInputTokens":80,"totalTokens":100}}}`,
		`{"tokenUsage":{"total":{"cachedInputTokens":140,"totalTokens":175},"last":{"cachedInputTokens":60,"totalTokens":75}}}`,
		`{"tokenUsage":{"total":{"cachedInputTokens":140,"totalTokens":175},"last":{"cachedInputTokens":60,"totalTokens":75}}}`,
	} {
		p.handleNotification(response{Method: "thread/tokenUsage/updated", Params: json.RawMessage(payload)})
	}
	if p.turnTokens["turn"] != 175 {
		t.Fatalf("unexpected token usage %d", p.turnTokens["turn"])
	}
	if cached := p.cachedInputTokens("turn"); cached == nil || *cached != 140 {
		t.Fatal("cached input should count each cumulative increment once")
	}
}

func TestTurnUsageByEventID(t *testing.T) {
	p := &process{activeTurnID: "next", turnQuota: map[string]int32{"plan": 0}}
	p.handleNotification(response{Method: "thread/tokenUsage/updated", Params: json.RawMessage(`{"turnId":"plan","tokenUsage":{"total":{"totalTokens":120},"last":{"totalTokens":20}}}`)})
	tokens, quota := p.turnUsage("plan")
	if tokens == nil || *tokens != 20 || quota == nil || *quota != 0 {
		t.Fatal("missing plan usage")
	}
	if tokens, quota := p.turnUsage("next"); tokens != nil || quota != nil {
		t.Fatal("usage leaked into next turn")
	}
}

func TestRestoreUsage(t *testing.T) {
	path := t.TempDir() + "/usage/test.json"
	tokens, quota := int64(320), int32(0)
	cacheUsage(path, cachedUsage{Tokens: &tokens, QuotaPercent: &quota, CachedInputTokens: &tokens})
	var msg Message
	restoreUsage(path, &msg)
	if msg.CachedInputTokens == nil || *msg.CachedInputTokens != tokens || msg.Tokens == nil || *msg.Tokens != tokens || msg.QuotaPercent == nil || *msg.QuotaPercent != quota {
		t.Fatal("usage did not survive reload")
	}
}
