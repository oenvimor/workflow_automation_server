package controller

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"workflow-automation/internal/codex"
)

type assistantSession struct {
	mu     sync.Mutex
	id     string
	thread string
	busy   bool
	cancel context.CancelFunc
}

type assistantUpdate struct {
	Step     *codex.Step             `json:"step,omitempty"`
	Question *codex.UserInputRequest `json:"question,omitempty"`
	Type     string                  `json:"type"`
	Text     string                  `json:"text,omitempty"`
}

func (c *Workflow) ResetAssistant(w http.ResponseWriter, r *http.Request) {
	session := &c.assistant
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.id == r.URL.Query().Get("session") {
		session.close()
	}
	w.WriteHeader(http.StatusNoContent)
}

func (session *assistantSession) close() {
	if session.cancel != nil {
		session.cancel()
	}
	codex.CloseThread(session.thread)
	session.id, session.thread, session.busy, session.cancel = "", "", false, nil
}

func (c *Workflow) AnswerAssistant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session   string              `json:"session"`
		RequestID string              `json:"requestId"`
		Answers   map[string][]string `json:"answers"`
	}
	if !assistantJSON(w, r) || !decode(w, r, &req) {
		return
	}
	session := &c.assistant
	session.mu.Lock()
	defer session.mu.Unlock()
	if !session.busy || session.id != req.Session {
		writeError(w, http.StatusConflict, "session_inactive", "此会话已结束")
		return
	}
	if err := codex.AnswerUserInput(session.thread, req.RequestID, req.Answers); err != nil {
		writeError(w, http.StatusConflict, "answer_failed", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func assistantJSON(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "application/json" && r.Header.Get("Sec-Fetch-Site") != "cross-site" {
		return true
	}
	writeError(w, http.StatusForbidden, "invalid_origin", "请从工作台发送请求")
	return false
}

func (c *Workflow) AssistantTurn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string   `json:"session"`
		TaskID  string   `json:"taskId"`
		Message string   `json:"message"`
		Images  []string `json:"images"`
		codex.TurnOptions
	}
	if !assistantJSON(w, r) || !decodeLimited(w, r, &req, messageBodyLimit) || !validateTurnOptions(w, req.TurnOptions) {
		return
	}
	if parsed, err := uuid.Parse(req.Session); err != nil || parsed.String() != req.Session || (strings.TrimSpace(req.Message) == "" && len(req.Images) == 0) {
		writeError(w, http.StatusBadRequest, "invalid_request", "请输入消息或添加图片")
		return
	}
	if req.TaskID == "" {
		writeError(w, 400, "missing_task", "请选择任务")
		return
	}
	task, err := c.service.Get(r.Context(), req.TaskID)
	if err != nil {
		writeError(w, 404, "missing_task", "无法读取任务")
		return
	}
	if info, err := os.Stat(task.RepositoryPath); err != nil || !info.IsDir() || !filepath.IsAbs(task.RepositoryPath) {
		writeError(w, 400, "invalid_directory", "任务目录不可用")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "stream_unavailable", "当前连接不支持流式响应")
		return
	}
	dir, err := assistantHistoryDir()
	if err != nil {
		writeError(w, 500, "history_directory", err.Error())
		return
	}
	session := &c.assistant
	session.mu.Lock()
	if session.id != req.Session {
		session.close()
		session.id = req.Session
	}
	if session.busy {
		session.mu.Unlock()
		writeError(w, http.StatusConflict, "turn_active", "Codex 正在回复")
		return
	}
	entry, err := readAssistantHistory(dir, req.Session)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		session.mu.Unlock()
		writeError(w, 500, "history_read", err.Error())
		return
	}
	if entry.Thread != "" && (entry.TaskID != req.TaskID || entry.Cwd != task.RepositoryPath) {
		session.mu.Unlock()
		writeError(w, 409, "directory_changed", "任务或工作目录已变更，请新建对话")
		return
	}
	entry.TaskID, entry.Cwd = req.TaskID, task.RepositoryPath
	if len(req.Images) > 0 {
		req.ImagePaths, err = saveMessageImages(filepath.Join(dir, req.Session), req.Session, req.Images)
		if err != nil {
			session.mu.Unlock()
			writeError(w, 400, "invalid_images", err.Error())
			return
		}
	}
	if entry.Thread == "" {
		entry.Thread, err = codex.Start(entry.Cwd, codex.Callbacks{})
		if err != nil {
			removeMessageImages(req.ImagePaths)
			session.mu.Unlock()
			writeError(w, 503, "codex_start", err.Error())
			return
		}
		title := []rune(strings.Join(strings.Fields(req.Message), " "))
		if len(title) > 48 {
			title = append(title[:48], '…')
		}
		entry.ID, entry.Title = req.Session, string(title)
		if entry.Title == "" {
			entry.Title = "图片对话"
		}
	}
	entry.UpdatedAt = time.Now()
	thread := entry.Thread
	if err := saveAssistantHistory(dir, entry); err != nil {
		codex.CloseThread(thread)
		removeMessageImages(req.ImagePaths)
		session.mu.Unlock()
		writeError(w, 500, "history_save", err.Error())
		return
	}
	session.thread = thread
	ctx, cancel := context.WithCancel(r.Context())
	session.busy, session.cancel = true, cancel
	session.mu.Unlock()

	defer func() {
		cancel()
		session.mu.Lock()
		defer session.mu.Unlock()
		if session.thread == thread {
			session.busy, session.cancel = false, nil
			if r.Context().Err() != nil {
				session.close()
			}
		}
	}()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	updates := make(chan assistantUpdate, 32)
	emit := func(update assistantUpdate) {
		select {
		case updates <- update:
		case <-ctx.Done():
		}
	}
	callbacks := codex.Callbacks{
		OnStep:         func(step codex.Step) { emit(assistantUpdate{Type: "step", Step: &step}) },
		OnTurnStarted:  func() { emit(assistantUpdate{Type: "turn_started"}) },
		OnMessageDelta: func(text string) { emit(assistantUpdate{Type: "delta", Text: text}) },
		OnUserInput:    func(request codex.UserInputRequest) { emit(assistantUpdate{Type: "question", Question: &request}) },
		OnExited:       func() { emit(assistantUpdate{Type: "error", Text: "Codex 会话已退出"}) },
		OnTurnCompleted: func(result codex.TurnResult) {
			if result.Error != "" {
				emit(assistantUpdate{Type: "error", Text: result.Error})
				return
			}
			emit(assistantUpdate{Type: "done", Text: result.Text})
		},
	}
	go func() {
		session.mu.Lock()
		defer session.mu.Unlock()
		if session.thread != thread || ctx.Err() != nil {
			return
		}
		req.RawInput = true
		if err := codex.SendWithOptions(thread, req.Message, callbacks, req.TurnOptions); err != nil {
			emit(assistantUpdate{Type: "error", Text: err.Error()})
		}
	}()
	encoder := json.NewEncoder(w)
	for {
		select {
		case <-ctx.Done():
			return
		case update := <-updates:
			if err := encoder.Encode(update); err != nil {
				return
			}
			flusher.Flush()
			if update.Type == "done" || update.Type == "error" {
				return
			}
		}
	}
}
