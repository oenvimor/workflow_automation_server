package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"workflow-automation/internal/codex"
)

func (h *conversationHub) pendingInput(taskID, requestID string) *codex.UserInputRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.tasks[taskID]
	if state == nil || len(state.pendingUserInputs) == 0 || state.pendingUserInputs[0].RequestID != requestID {
		return nil
	}
	request := *state.pendingUserInputs[0]
	request.Questions = append([]codex.UserInputQuestion(nil), state.pendingUserInputs[0].Questions...)
	return &request
}

func (w *Workflow) AnswerUserInput(ctx context.Context, taskID, requestID string, answers map[string][]string) error {
	task, err := w.repo.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if err := w.ensureSessionAvailable(ctx, task); err != nil {
		return err
	}
	if task.CodexThreadID == "" {
		return errors.New("任务没有可继续的 Codex 会话")
	}
	request := w.conversationStreams.pendingInput(taskID, requestID)
	if request == nil || request.ThreadID != task.CodexThreadID {
		return errors.New("这个问题已失效，请等待 Codex 继续或重新发送消息")
	}
	if len(answers) != len(request.Questions) {
		return errors.New("请回答所有问题")
	}
	clean := make(map[string][]string, len(request.Questions))
	for _, question := range request.Questions {
		values := answers[question.ID]
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			return fmt.Errorf("请回答：%s", question.Question)
		}
		answer := strings.TrimSpace(values[0])
		if strings.HasPrefix(answer, "user_note:") {
			if !question.IsOther && len(question.Options) > 0 {
				return errors.New("此问题不接受自定义答案")
			}
			if strings.TrimSpace(strings.TrimPrefix(answer, "user_note:")) == "" {
				return errors.New("请填写自定义答案")
			}
		} else {
			valid := false
			for _, option := range question.Options {
				if option.Label == answer {
					valid = true
					break
				}
			}
			if !valid {
				return errors.New("请选择该问题提供的选项")
			}
		}
		clean[question.ID] = []string{answer}
	}
	if err := codex.AnswerUserInput(task.CodexThreadID, requestID, clean); err != nil {
		return err
	}
	w.conversationStreams.publish(taskID, ConversationUpdate{Type: "user_input_answered", RequestID: requestID})
	return nil
}
