package service

import (
	"strings"
	"sync"
	"time"
	"workflow-automation/internal/codex"
)

// ConversationUpdate carries one assistant turn update to an open workbench session.
type ConversationUpdate struct {
	CachedInputTokens  *int64                  `json:"cachedInputTokens,omitempty"`
	TurnID             string                  `json:"turnId,omitempty"`
	Tokens             *int64                  `json:"tokens,omitempty"`
	QuotaPercent       *int32                  `json:"quotaPercent,omitempty"`
	Failure            string                  `json:"failure,omitempty"`
	Activities         []codex.Activity        `json:"activities,omitempty"`
	Reconnect          *codex.Reconnect        `json:"reconnect,omitempty"`
	StartedAt          *time.Time              `json:"startedAt,omitempty"`
	FinalText          *string                 `json:"finalText,omitempty"`
	CreatedAt          *time.Time              `json:"createdAt,omitempty"`
	RequestID          string                  `json:"-"`
	Restarting         bool                    `json:"restarting"`
	SessionEnvironment string                  `json:"sessionEnvironment,omitempty"`
	Steps              []codex.Step            `json:"steps,omitempty"`
	Step               *codex.Step             `json:"step,omitempty"`
	Status             string                  `json:"status,omitempty"`
	Type               string                  `json:"type"`
	Text               string                  `json:"text,omitempty"`
	FinalAnswer        bool                    `json:"finalAnswer,omitempty"`
	CommentaryDone     bool                    `json:"commentaryDone,omitempty"`
	Completed          bool                    `json:"completed,omitempty"`
	UserInput          *codex.UserInputRequest `json:"userInput,omitempty"`
}

type conversationHub struct {
	mu    sync.Mutex
	tasks map[string]*conversationState
}

type conversationState struct {
	messageTime          *time.Time
	startedAt            *time.Time
	finalText            strings.Builder
	development          developmentRun
	restarting           bool
	steps                []codex.Step
	activities           []codex.Activity
	reconnect            *codex.Reconnect
	active               bool
	finalAnswer          bool
	commentaryDone       bool
	planTurnPending      bool
	planContinuationSent bool
	currentText          strings.Builder
	lastCompleteFailure  string
	lastComplete         string
	lastCompleteFinal    string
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

	if update.Type == "usage_changed" {
		// 诊断刷新允许合并或丢弃，不能挤掉业务流或为已关闭任务创建会话。
		if state := h.tasks[taskID]; state != nil {
			for ch := range state.subscribers {
				if len(ch) < cap(ch)/2 {
					select {
					case ch <- update:
					default:
					}
				}
			}
		}
		return
	}
	state := h.state(taskID)
	switch update.Type {
	case "turn_started", "turn_completed", "process_exited":
		now := time.Now().UTC()
		update.CreatedAt = &now
		state.messageTime = update.CreatedAt
	case "step", "delta", "final_answer", "commentary_done", "reconnect":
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
		state.lastCompleteFailure = ""
		state.active = false
		state.restarting = false
		state.lastComplete = state.currentText.String()
		state.lastCompleteFinal = state.finalText.String()
		state.pendingUserInputs = nil
	case "restarting":
		state.restarting = update.Restarting
	case "turn_started":
		state.startedAt = update.CreatedAt
		state.finalText.Reset()
		state.steps = nil
		state.activities = nil
		state.reconnect = nil
		state.finalAnswer = false
		state.commentaryDone = false
		state.active = true
		state.currentText.Reset()
	case "reconnect":
		state.reconnect = update.Reconnect
	case "final_answer":
		state.reconnect = nil
		state.finalAnswer = true
	case "commentary_done":
		state.commentaryDone = true
	case "delta":
		if !state.active {
			state.active = true
			state.currentText.Reset()
		}
		state.reconnect = nil
		if !state.finalAnswer && update.Text != "" {
			size := len(state.activities)
			if size > 0 && state.activities[size-1].StepID == "" && !state.commentaryDone {
				state.activities[size-1].Text += update.Text
			} else {
				state.activities = append(state.activities, codex.Activity{Text: update.Text})
			}
			state.commentaryDone = false
		}
		if state.finalAnswer {
			state.finalText.WriteString(update.Text)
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
				state.activities = append(state.activities, codex.Activity{StepID: update.Step.ID})
			}
		}
	case "turn_completed":
		state.active = false
		state.reconnect = nil
		state.pendingUserInputs = nil
		state.lastCompleteFailure = update.Failure
		state.lastComplete = update.Text
		state.lastCompleteFinal = update.Text
		if state.lastComplete == "" {
			state.lastComplete = state.currentText.String()
			state.lastCompleteFinal = state.finalText.String()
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
			Type:           "turn_snapshot",
			CreatedAt:      state.messageTime,
			StartedAt:      state.startedAt,
			Restarting:     state.restarting,
			FinalAnswer:    state.finalAnswer,
			CommentaryDone: state.commentaryDone,
			Activities:     append([]codex.Activity(nil), state.activities...),
			Reconnect:      state.reconnect,
			Text:           state.currentText.String(),
			Steps:          append([]codex.Step(nil), state.steps...),
		})
		if state.finalAnswer {
			finalText := state.finalText.String()
			replay[0].FinalText = &finalText
		}
	} else {
		finalText := state.lastCompleteFinal
		replay = append(replay, ConversationUpdate{
			Type:       "turn_snapshot",
			CreatedAt:  state.messageTime,
			StartedAt:  state.startedAt,
			Activities: append([]codex.Activity(nil), state.activities...),
			Restarting: state.restarting,
			Text:       state.lastComplete,
			Failure:    state.lastCompleteFailure,
			FinalText:  &finalText,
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

func (h *conversationHub) subscriberCount(taskID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.state(taskID).subscribers)
}

func (h *conversationHub) closeSubscribers(taskID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.state(taskID)
	for subscriber := range state.subscribers {
		delete(state.subscribers, subscriber)
		close(subscriber)
	}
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
