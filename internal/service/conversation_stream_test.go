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

func TestConversationReplayKeepsOrderedActivityAndReconnect(t *testing.T) {
	hub := newConversationHub()
	hub.publish("task", ConversationUpdate{Type: "turn_started"})
	hub.publish("task", ConversationUpdate{Type: "delta", Text: "先检查"})
	hub.publish("task", ConversationUpdate{Type: "step", Step: &codex.Step{ID: "git", Status: "running"}})
	hub.publish("task", ConversationUpdate{Type: "step", Step: &codex.Step{ID: "git", Status: "completed"}})
	hub.publish("task", ConversationUpdate{Type: "delta", Text: "再验证"})
	hub.publish("task", ConversationUpdate{Type: "reconnect", Reconnect: &codex.Reconnect{Attempt: 2, Reason: "stream dropped"}})
	replay, _, cancel := hub.subscribe("task")
	defer cancel()
	state := replay[0]
	if state.StartedAt == nil || state.Reconnect == nil || state.Reconnect.Attempt != 2 || len(state.Activities) != 3 ||
		state.Activities[0].Text != "先检查" || state.Activities[1].StepID != "git" || state.Activities[2].Text != "再验证" {
		t.Fatalf("unexpected reconnect replay: %+v", state)
	}
	hub.publish("task", ConversationUpdate{Type: "final_answer"})
	hub.publish("task", ConversationUpdate{Type: "delta", Text: "已验证"})
	replay, _, cancelFinal := hub.subscribe("task")
	defer cancelFinal()
	state = replay[0]
	if state.Reconnect != nil || state.FinalText == nil || *state.FinalText != "已验证" || len(state.Activities) != 3 {
		t.Fatalf("unexpected final answer replay: %+v", state)
	}
}

func TestCommentaryStaysInActivityHistoryWithoutFinalAnswer(t *testing.T) {
	hub := newConversationHub()
	hub.publish("task", ConversationUpdate{Type: "turn_started"})
	hub.publish("task", ConversationUpdate{Type: "delta", Text: "先检查"})
	hub.publish("task", ConversationUpdate{Type: "commentary_done"})
	replay, _, cancel := hub.subscribe("task")
	cancel()
	if len(replay) != 1 || !replay[0].CommentaryDone {
		t.Fatalf("missing commentary completion: %+v", replay)
	}
	hub.publish("task", ConversationUpdate{Type: "delta", Text: "再验证"})
	hub.publish("task", ConversationUpdate{Type: "turn_completed"})
	replay, _, cancel = hub.subscribe("task")
	defer cancel()
	update := replay[0]
	if update.FinalText == nil || *update.FinalText != "" || len(update.Activities) != 2 ||
		update.Activities[0].Text != "先检查" || update.Activities[1].Text != "再验证" {
		t.Fatalf("unexpected completed commentary: %+v", update)
	}
}
