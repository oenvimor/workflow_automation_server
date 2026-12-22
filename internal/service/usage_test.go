package service

import (
	"context"
	"testing"
	"time"
	d "workflow-automation/internal/diagnostics"
	"workflow-automation/internal/domain"
)

func TestUsageDecisionAndPassiveRefresh(t *testing.T) {
	w := &Workflow{usage: &d.Queue{}, conversationStreams: newConversationHub()}
	task := domain.Task{ID: "t", Phase: "development"}
	ctx := withTrigger(context.Background(), "user", "retry", "retry_phase")
	cb := w.call(ctx, task, "user", "approval", "phase_approved")
	if cb.Usage.Source != "retry" || cb.Usage.Initiator != "user" || cb.Usage.Reason != "retry_phase" {
		t.Fatal(cb.Usage)
	}
	cb = w.call(context.Background(), task, "automatic", "development_continuation", "development_incomplete")
	if cb.Usage.Initiator != "automatic" || cb.Usage.Phase != "development" {
		t.Fatal(cb.Usage)
	}
	h := w.conversationStreams
	_, ch, cancel := h.subscribe("t")
	defer cancel()
	for range 500 {
		h.publish("t", ConversationUpdate{Type: "usage_changed"})
	}
	h.publish("t", ConversationUpdate{Type: "turn_started"})
	for {
		select {
		case u, ok := <-ch:
			if !ok {
				t.Fatal("diagnostics disconnected stream")
			}
			if u.Type == "turn_started" {
				return
			}
		case <-time.After(time.Second):
			t.Fatal("lost business event")
		}
	}
}
