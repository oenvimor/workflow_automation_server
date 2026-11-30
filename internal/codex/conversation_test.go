package codex

import (
	"encoding/json"
	"testing"
)

func TestTurnHistorySplitsReplyAtSteeringMessage(t *testing.T) {
	items := []json.RawMessage{
		json.RawMessage(`{"type":"userMessage","content":[{"type":"text","text":"Start"}]}`),
		json.RawMessage(`{"type":"agentMessage","text":"First reply"}`),
		json.RawMessage(`{"type":"commandExecution","id":"command-1","command":"pwd"}`),
		json.RawMessage(`{"type":"userMessage","content":[{"type":"text","text":"Add this requirement"},{"type":"localImage","path":"/tmp/example.png"}]}`),
		json.RawMessage(`{"type":"agentMessage","text":"Reply to new instruction"}`),
		json.RawMessage(`{"type":"commandExecution","id":"command-2","command":"go test"}`),
	}
	got := appendTurnMessages(nil, "turn", "completed", items)
	want := []string{"Start", "First reply", "Add this requirement", "Reply to new instruction"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, text := range want {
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
