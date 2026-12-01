package service

import (
	"strings"
	"sync"
	"time"
	"workflow-automation/internal/codex"
)

// ConversationUpdate carries one assistant turn update to an open workbench session.
type ConversationUpdate struct {
	CreatedAt   *time.Time              `json:"createdAt,omitempty"`
	RequestID   string                  `json:"-"`
	Restarting  bool                    `json:"restarting"`
	Steps       []codex.Step            `json:"steps,omitempty"`
	Step        *codex.Step             `json:"step,omitempty"`
	Status      string                  `json:"status,omitempty"`
	Type        string                  `json:"type"`
	Text        string                  `json:"text,omitempty"`
	FinalAnswer bool                    `json:"finalAnswer,omitempty"`
	Completed   bool                    `json:"completed,omitempty"`
	UserInput   *codex.UserInputRequest `json:"userInput,omitempty"`
}

type conversationHub struct {
	mu    sync.Mutex
	tasks map[string]*conversationState
}

type conversationState struct {
	messageTime          *time.Time
	development          developmentRun
	restarting           bool
	steps                []codex.Step
	active               bool
	finalAnswer          bool
	planTurnPending      bool
	planContinuationSent bool
	currentText          strings.Builder
	lastComplete         string
	pendingUserInputs    []*codex.UserInputRequest
	subscribers          map[chan ConversationUpdate]struct{}
}

func newConversationHub() *conversationHub {
	return &conversationHub{
		tasks: map[string]*conversationState{},
	}
}

func (h *conversationHub) publish(taskID string, update ConversationUpdate) {
	h.mu.Lock()
	defer h.mu.Unlock()

	state := h.state(taskID)
	switch update.Type {
	case "turn_started", "turn_completed", "process_exited":
		now := time.Now().UTC()
		update.CreatedAt = &now
		state.messageTime = update.CreatedAt
	case "step", "delta", "final_answer":
		if state.messageTime == nil {
			now := time.Now().UTC()
			state.messageTime = &now
		}
		update.CreatedAt = state.messageTime
	}
	switch update.Type {
	case "user_input_requested":
		state.pendingUserInputs = append(state.pendingUserInputs, update.UserInput)
		if len(state.pendingUserInputs) > 1 {
			return
		}
	case "user_input_answered", "user_input_resolved":
		for i, request := range state.pendingUserInputs {
			if request.RequestID != update.RequestID {
				continue
			}
			state.pendingUserInputs = append(state.pendingUserInputs[:i], state.pendingUserInputs[i+1:]...)
			if i != 0 {
				return
			}
			if update.Type == "user_input_answered" && request.Kind == "" {
				state.planTurnPending = true
				state.planContinuationSent = false
			}
			update = ConversationUpdate{Type: "user_input_answered"}
			if len(state.pendingUserInputs) > 0 {
				update = ConversationUpdate{Type: "user_input_requested", UserInput: state.pendingUserInputs[0]}
			}
			break
		}
		if update.RequestID != "" {
			return
		}
	case "process_exited":
		state.active = false
		state.restarting = false
		state.lastComplete = state.currentText.String()
		state.pendingUserInputs = nil
	case "restarting":
		state.restarting = update.Restarting
	case "turn_started":
		state.steps = nil
		state.finalAnswer = false
		state.active = true
		state.currentText.Reset()
	case "final_answer":
		state.finalAnswer = true
	case "delta":
		if !state.active {
			state.active = true
			state.currentText.Reset()
		}
		state.currentText.WriteString(update.Text)
		if state.currentText.Len() > 2<<20 {
			text := state.currentText.String()
			state.currentText.Reset()
			state.currentText.WriteString(text[len(text)-(2<<20):])
		}
	case "step":
		if update.Step != nil {
			found := false
			for i := range state.steps {
				if state.steps[i].ID == update.Step.ID {
					state.steps[i] = *update.Step
					found = true
					break
				}
			}
			if !found {
				state.steps = append(state.steps, *update.Step)
			}
		}
	case "turn_completed":
		state.active = false
		state.pendingUserInputs = nil
		state.lastComplete = update.Text
		if state.lastComplete == "" {
			state.lastComplete = state.currentText.String()
		}
	}

	for subscriber := range state.subscribers {
		select {
		case subscriber <- update:
		default:
			// Reconnect with a fresh snapshot rather than continue after losing a delta.
			delete(state.subscribers, subscriber)
			close(subscriber)
		}
	}
}

func (h *conversationHub) currentTurnText(taskID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state(taskID).currentText.String()
}

func (h *conversationHub) markPlanTurn(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.state(taskID)
	state.planTurnPending = true
	state.planContinuationSent = false
}

func (h *conversationHub) beginPlanContinuation(taskID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.state(taskID)
	if !state.planTurnPending || state.planContinuationSent {
		return false
	}
	state.planContinuationSent = true
	return true
}

func (h *conversationHub) clearPlanTurn(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.state(taskID)
	state.planTurnPending = false
	state.planContinuationSent = false
}

func (h *conversationHub) subscribe(taskID string) ([]ConversationUpdate, <-chan ConversationUpdate, func()) {
	h.mu.Lock()
	state := h.state(taskID)
	subscriber := make(chan ConversationUpdate, 512)
	state.subscribers[subscriber] = struct{}{}

	var replay []ConversationUpdate
	if state.active {
		replay = append(replay, ConversationUpdate{
			Type:        "turn_snapshot",
			CreatedAt:   state.messageTime,
			Restarting:  state.restarting,
			FinalAnswer: state.finalAnswer,
			Text:        state.currentText.String(),
			Steps:       append([]codex.Step(nil), state.steps...),
		})
	} else {
		replay = append(replay, ConversationUpdate{
			Type:       "turn_snapshot",
			CreatedAt:  state.messageTime,
			Restarting: state.restarting,
			Text:       state.lastComplete,
			Completed:  true,
			Steps:      append([]codex.Step(nil), state.steps...),
		})
	}
	if len(state.pendingUserInputs) > 0 {
		copy := *state.pendingUserInputs[0]
		replay = append(replay, ConversationUpdate{Type: "user_input_requested", UserInput: &copy})
	}
	h.mu.Unlock()

	cancel := func() {
		h.mu.Lock()
		if _, subscribed := state.subscribers[subscriber]; subscribed {
			delete(state.subscribers, subscriber)
			close(subscriber)
		}
		h.mu.Unlock()
	}
	return replay, subscriber, cancel
}

func (h *conversationHub) state(taskID string) *conversationState {
	state := h.tasks[taskID]
	if state == nil {
		state = &conversationState{
			subscribers: map[chan ConversationUpdate]struct{}{},
		}
		h.tasks[taskID] = state
	}
	return state
}
