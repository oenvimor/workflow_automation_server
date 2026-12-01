package service

import (
	"strings"
	"testing"
	"workflow-automation/internal/codex"
)

func TestSlowConversationSubscriberCanReplayMissingText(t *testing.T) {
	hub := newConversationHub()
	_, updates, cancel := hub.subscribe("task")
	defer cancel()
	count := cap(updates) + 1
	for i := 0; i < count; i++ {
		hub.publish("task", ConversationUpdate{Type: "delta", Text: "字"})
	}
	for range updates {
	}
	replay, _, stop := hub.subscribe("task")
	defer stop()
	if len(replay) != 1 || replay[0].Completed || replay[0].Text != strings.Repeat("字", count) {
		t.Fatalf("replay did not recover the stream: %+v", replay)
	}
}

func TestIdleConversationAlwaysReplaysStoppedState(t *testing.T) {
	hub := newConversationHub()
	for _, interrupted := range []bool{false, true} {
		if interrupted {
			hub.publish("task", ConversationUpdate{Type: "turn_started"})
			hub.publish("task", ConversationUpdate{Type: "turn_completed", Status: "interrupted"})
		}
		replay, _, cancel := hub.subscribe("task")
		cancel()
		if len(replay) != 1 || !replay[0].Completed {
			t.Fatalf("missing stopped snapshot: %+v", replay)
		}
	}
}

func TestRestartingStateSurvivesReconnectAndClears(t *testing.T) {
	hub := newConversationHub()
	hub.publish("task", ConversationUpdate{Type: "restarting", Restarting: true})
	replay, _, cancel := hub.subscribe("task")
	cancel()
	if len(replay) != 1 || !replay[0].Restarting {
		t.Fatalf("missing restarting state: %+v", replay)
	}
	hub.publish("task", ConversationUpdate{Type: "restarting", Restarting: false})
	replay, _, cancel = hub.subscribe("task")
	cancel()
	if replay[0].Restarting {
		t.Fatal("restarting state did not clear")
	}
}

func TestStepReplayAndFinalSummary(t *testing.T) {
	hub := newConversationHub()
	hub.publish("task", ConversationUpdate{Type: "turn_started"})
	hub.publish("task", ConversationUpdate{Type: "delta", Text: "progress text"})
	hub.publish("task", ConversationUpdate{Type: "step", Step: &codex.Step{ID: "cmd", Label: "run command", Status: "running"}})
	hub.publish("task", ConversationUpdate{Type: "step", Step: &codex.Step{ID: "cmd", Label: "run command", Status: "completed"}})
	hub.publish("task", ConversationUpdate{Type: "final_answer"})
	replay, _, cancel := hub.subscribe("task")
	defer cancel()
	if len(replay) != 1 || replay[0].Completed || !replay[0].FinalAnswer || len(replay[0].Steps) != 1 || replay[0].Steps[0].Status != "completed" {
		t.Fatalf("bad active replay: %+v", replay)
	}
	hub.publish("task", ConversationUpdate{Type: "turn_completed", Text: "final summary"})
	replay, _, cancel2 := hub.subscribe("task")
	defer cancel2()
	if len(replay) != 1 || !replay[0].Completed || replay[0].Text != "final summary" || len(replay[0].Steps) != 1 {
		t.Fatalf("bad completed replay: %+v", replay)
	}
	hub.publish("task", ConversationUpdate{Type: "turn_started"})
	replay, _, cancel3 := hub.subscribe("task")
	defer cancel3()
	if len(replay[0].Steps) != 0 || replay[0].FinalAnswer {
		t.Fatal("execution or final answer state leaked from previous turn")
	}
}
