package codex

import (
	"encoding/json"
	"testing"
)

func TestTurnHistorySplitsReplyAtSteeringMessage(t *testing.T) {
	items := []json.RawMessage{
		json.RawMessage(`{"type":"userMessage","content":[{"type":"text","text":"Start"}]}`),
		json.RawMessage(`{"type":"agentMessage","text":"First reply","completedAtMs":1700000001123}`),
		json.RawMessage(`{"type":"commandExecution","id":"command-1","command":"pwd"}`),
		json.RawMessage(`{"type":"userMessage","startedAtMs":1700000002345,"content":[{"type":"text","text":"Add this requirement"},{"type":"localImage","path":"/tmp/example.png"}]}`),
		json.RawMessage(`{"type":"agentMessage","text":"Reply to new instruction"}`),
		json.RawMessage(`{"type":"commandExecution","id":"command-2","command":"go test"}`),
	}
	got := appendTurnMessages(nil, "turn", "completed", items, 1700000000, 1700000005)
	want := []string{"Start", "First reply", "Add this requirement", "Reply to new instruction"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	timestamps := []int64{1700000000000, 1700000001123, 1700000002345, 1700000005000}
	for i, text := range want {
		if got[i].CreatedAt == nil || got[i].CreatedAt.UnixMilli() != timestamps[i] {
			t.Fatalf("message %d timestamp = %v, want %d", i, got[i].CreatedAt, timestamps[i])
		}
		if got[i].Text != text || got[i].TurnID != "turn" {
			t.Fatalf("message %d = %+v, want %q", i, got[i], text)
		}
	}
	if len(got[1].Steps) != 1 || got[1].Steps[0].ID != "command-1" ||
		len(got[3].Steps) != 1 || got[3].Steps[0].ID != "command-2" {
		t.Fatalf("steps attached to the wrong reply: %+v", got)
	}
	if len(got[2].Images) != 1 || got[2].Images[0] != "/tmp/example.png" {
		t.Fatalf("attachment missing from user message: %+v", got[2])
	}
}
