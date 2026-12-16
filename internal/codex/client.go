package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

type response struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type Event struct {
	Summary string
}
type TurnResult struct {
	CachedInputTokens *int64
	TurnID            string
	Tokens            *int64
	QuotaPercent      *int32
	Phase             string
	Text              string
	Summary           string
	Status            string
	Error             string
	Failure           string
}
type turnError struct {
	Message string          `json:"message"`
	Info    json.RawMessage `json:"codexErrorInfo"`
}

func (e *turnError) failure(status string) string {
	if status == "interrupted" {
		return ""
	}
	if e != nil {
		message := strings.ToLower(e.Message)
		info := strings.ToLower(string(e.Info))
		if strings.Contains(message, "usage limit") || strings.Contains(message, "usage_limit") ||
			strings.Contains(info, "usagelimit") || strings.Contains(info, "usage_limit") {
			return "usage_limit"
		}
		return "failed"
	}
	if status == "failed" {
		return "failed"
	}
	return ""
}

type Callbacks struct {
	OnExited            func()
	OnRestarting        func(bool)
	OnStep              func(Step)
	OnUserInput         func(UserInputRequest)
	OnUserInputResolved func(string)
	OnEvent             func(Event)
	OnTurnStarted       func()
	OnMessageDelta      func(string)
	OnCommentaryDone    func()
	OnFinalAnswer       func()
	OnReconnect         func(Reconnect)
	OnTurnCompleted     func(TurnResult)
}

type UserInputOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type UserInputQuestion struct {
	ID       string            `json:"id"`
	Header   string            `json:"header"`
	Question string            `json:"question"`
	Options  []UserInputOption `json:"options"`
	IsOther  bool              `json:"isOther"`
}

type UserInputRequest struct {
	Kind      string              `json:"kind,omitempty"`
	RequestID string              `json:"requestId"`
	ThreadID  string              `json:"threadId"`
	TurnID    string              `json:"turnId"`
	ItemID    string              `json:"itemId"`
	Questions []UserInputQuestion `json:"questions"`
}

type Reconnect struct {
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason"`
}

type Activity struct {
	Text   string `json:"text,omitempty"`
	StepID string `json:"stepId,omitempty"`
}

var configurationMu sync.RWMutex

type TurnOptions struct {
	Documents       []Document `json:"-"`
	ImagePaths      []string   `json:"-"`
	Mode            string     `json:"mode,omitempty"`
	Model           string     `json:"model"`
	ReasoningEffort string     `json:"reasoningEffort,omitempty"`
	ServiceTier     string     `json:"serviceTier,omitempty"`
}
type Message struct {
	CachedInputTokens *int64     `json:"cachedInputTokens,omitempty"`
	Tokens            *int64     `json:"tokens,omitempty"`
	QuotaPercent      *int32     `json:"quotaPercent,omitempty"`
	Failure           string     `json:"failure,omitempty"`
	Activities        []Activity `json:"activities,omitempty"`
	FinalText         *string    `json:"finalText,omitempty"`
	ElapsedSeconds    *int64     `json:"elapsedSeconds,omitempty"`
	CreatedAt         *time.Time `json:"createdAt,omitempty"`
	TurnID            string     `json:"turnId,omitempty"`
	Role              string     `json:"role"`
	Text              string     `json:"text"`
	Steps             []Step     `json:"steps,omitempty"`
	Images            []string   `json:"images,omitempty"`
	Documents         []string   `json:"documents,omitempty"`
}

func sortModelsByVersion(models []map[string]any) {
	modelName := func(model map[string]any) string {
		if value, ok := model["model"].(string); ok && value != "" {
			return value
		}
		value, _ := model["id"].(string)
		return value
	}
	sort.SliceStable(models, func(i, j int) bool {
		return strings.ToLower(modelName(models[i])) > strings.ToLower(modelName(models[j]))
	})
}

type process struct {
	threadID              string
	turnTokens            map[string]int64
	turnCachedInputTokens map[string]int64
	lastCachedInputTotal  *int64
	turnQuota             map[string]int32
	turnQuotaStart        map[string]RateLimitWindow
	pendingQuota          *RateLimitWindow
	lastTokenTotal        int64
	cmd                   *exec.Cmd
	input                 io.WriteCloser
	mu                    sync.Mutex
	writeMu               sync.Mutex
	sendMu                sync.Mutex
	waiters               map[string]chan response
	seq                   int
	done                  chan struct{}
	notifications         chan response
	callbacks             Callbacks
	turnOptions           TurnOptions
	activeTurnID          string
	activePhase           string
	reconnectAttempt      int
	streamItemID          string
	lastCompletedTurnID   string
	closing               bool
	lastEventSummary      string
	pendingUserInput      map[string]response
}

var registry = struct {
	sync.Mutex
	threads map[string]*process
}{
	threads: map[string]*process{},
}

var modelCache struct {
	sync.RWMutex
	models []map[string]any
	err    error
}

// Start creates a local app-server thread. The caller persists its ID before sending a turn.
func Start(cwd string, callbacks Callbacks) (string, error) {
	configurationMu.RLock()
	defer configurationMu.RUnlock()
	log.Printf("codex start: stage=create_process cwd=%q", cwd)
	p, err := newProcess()
	if err != nil {
		return "", err
	}
	p.setCallbacks(callbacks)
	log.Printf("codex start: stage=select_model pid=%d", p.cmd.Process.Pid)
	model, err := p.defaultModel()
	if err != nil {
		p.close()
		return "", fmt.Errorf("获取 Codex 默认模型失败：%w", err)
	}
	p.turnOptions.Model = model
	log.Printf("codex start: stage=select_model complete model=%q", model)
	log.Printf("codex start: stage=create_thread model=%q", model)
	raw, err := p.request("thread/start", map[string]any{"cwd": cwd, "approvalPolicy": "never", "sandbox": "danger-full-access", "model": model})
	if err != nil {
		log.Printf("codex start: stage=create_thread failed model=%q err=%v", model, err)
		p.close()
		return "", err
	}
	var result struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err = json.Unmarshal(raw, &result); err != nil || result.Thread.ID == "" {
		log.Printf("codex start: stage=create_thread failed reason=thread_id_missing decode_err=%v", err)
		p.close()
		return "", errors.New("app-server 未返回 thread id")
	}
	threadID := result.Thread.ID
	p.threadID = threadID
	registry.Lock()
	registry.threads[threadID] = p
	registry.Unlock()
	log.Printf("codex start: stage=create_thread complete thread_id=%s pid=%d", threadID, p.cmd.Process.Pid)
	return threadID, nil
}

func (p *process) defaultModel() (string, error) {
	log.Printf("codex app-server: request=model/list pid=%d", p.cmd.Process.Pid)
	raw, err := p.request("model/list", map[string]any{"limit": 100})
	if err != nil {
		log.Printf("codex app-server: request=model/list failed pid=%d err=%v", p.cmd.Process.Pid, err)
		return "", err
	}
	var result struct {
		Data []struct {
			Model     string `json:"model"`
			ID        string `json:"id"`
			IsDefault bool   `json:"isDefault"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", err
	}
	log.Printf("codex app-server: response=model/list models=%d", len(result.Data))
	for _, model := range result.Data {
		if model.IsDefault {
			if model.Model != "" {
				return model.Model, nil
			}
			return model.ID, nil
		}
	}
	if len(result.Data) > 0 {
		if result.Data[0].Model != "" {
			return result.Data[0].Model, nil
		}
		return result.Data[0].ID, nil
	}
	return "", errors.New("Codex 未返回可用模型")
}

// LoadModels fetches the model list once during service startup and keeps it in memory.
func LoadModels() error {
	models, err := fetchModels()
	modelCache.Lock()
	defer modelCache.Unlock()
	modelCache.models, modelCache.err = models, err
	return err
}

// Models returns the in-memory model list populated at startup.
func ReloadConfiguration() error {
	configurationMu.Lock()
	defer configurationMu.Unlock()
	registry.Lock()
	for _, running := range registry.threads {
		if running.currentTurnID() != "" {
			registry.Unlock()
			return errors.New("Codex has an active turn. Wait for it to finish before reloading configuration.")
		}
	}
	registry.Unlock()
	if err := refreshModels(); err != nil {
		return err
	}
	CloseAll()
	return nil
}

func refreshModels() error {
	models, err := fetchModels()
	if err != nil {
		return err
	}
	modelCache.Lock()
	modelCache.models, modelCache.err = models, nil
	modelCache.Unlock()
	return nil
}

func SteerActive(threadID, message string, options TurnOptions) error {
	configurationMu.RLock()
	defer configurationMu.RUnlock()
	registry.Lock()
	p := registry.threads[threadID]
	registry.Unlock()
	if p == nil {
		return errors.New("The Codex turn has finished. Send the message again to start a new turn.")
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	turnID := p.currentTurnID()
	if turnID == "" {
		return errors.New("The Codex turn has finished. Send the message again to start a new turn.")
	}
	return p.steer(threadID, turnID, appendDocuments(message, options.Documents), options.ImagePaths)
}

func Models() ([]map[string]any, error) {
	modelCache.RLock()
	defer modelCache.RUnlock()
	if modelCache.models == nil {
		if modelCache.err != nil {
			return nil, modelCache.err
		}
		return nil, errors.New("Codex 模型列表尚未初始化")
	}
	return modelCache.models, nil
}

func ValidateReasoningEffort(model, effort string) error {
	if model == "" || effort == "" {
		return nil
	}
	models, err := Models()
	if err != nil {
		return nil
	}
	for _, entry := range models {
		if entry["model"] != model && entry["id"] != model {
			continue
		}
		efforts, ok := entry["supportedReasoningEfforts"].([]any)
		if !ok {
			return nil
		}
		for _, option := range efforts {
			if value, ok := option.(map[string]any); ok && value["reasoningEffort"] == effort {
				return nil
			}
		}
		return fmt.Errorf("模型 %s 不支持推理强度 %s", model, effort)
	}
	return nil
}

func fetchModels() ([]map[string]any, error) {
	p, err := newProcess()
	if err != nil {
		return nil, err
	}
	defer p.close()
	var result struct {
		Data       []map[string]any `json:"data"`
		NextCursor *string          `json:"nextCursor"`
	}
	models := make([]map[string]any, 0)
	var cursor *string
	for {
		params := map[string]any{"limit": 100}
		if cursor != nil {
			params["cursor"] = *cursor
		}
		raw, requestErr := p.request("model/list", params)
		if requestErr != nil {
			return nil, requestErr
		}
		result = struct {
			Data       []map[string]any `json:"data"`
			NextCursor *string          `json:"nextCursor"`
		}{}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
		models = append(models, result.Data...)
		if result.NextCursor == nil || *result.NextCursor == "" {
			break
		}
		cursor = result.NextCursor
	}
	sortModelsByVersion(models)
	return models, nil
}

func CloseThread(threadID string) {
	registry.Lock()
	p := registry.threads[threadID]
	delete(registry.threads, threadID)
	registry.Unlock()
	if p != nil {
		p.close()
	}
}

// Send continues an existing thread, resuming it from app-server history after restart.
func Send(threadID, prompt string, callbacks Callbacks) error {
	return SendWithOptions(threadID, prompt, callbacks, TurnOptions{})
}

func SendWithOptions(threadID, prompt string, callbacks Callbacks, options TurnOptions) error {
	configurationMu.RLock()
	defer configurationMu.RUnlock()
	registry.Lock()
	p := registry.threads[threadID]
	registry.Unlock()
	if p != nil {
		select {
		case <-p.done:
			p = nil
		default:
		}
	}
	if p == nil {
		var err error
		if callbacks.OnRestarting != nil {
			callbacks.OnRestarting(true)
			defer callbacks.OnRestarting(false)
		}
		p, err = newProcess()
		if err != nil {
			return err
		}
		p.turnOptions.Model, err = p.defaultModel()
		if err != nil {
			p.close()
			return fmt.Errorf("获取 Codex 默认模型失败：%w", err)
		}
		if _, err = p.request("thread/resume", map[string]any{"threadId": threadID, "approvalPolicy": "never", "sandbox": "danger-full-access"}); err != nil {
			p.close()
			return fmt.Errorf("恢复 Codex 会话失败：%w", err)
		}
		p.threadID = threadID
		registry.Lock()
		registry.threads[threadID] = p
		registry.Unlock()
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	p.mu.Lock()
	turnID, activePhase := p.activeTurnID, p.activePhase
	if turnID != "" && promptPhase(prompt) != activePhase {
		p.mu.Unlock()
		return errors.New("请等待当前 Codex 回合结束，再使用新的工作模式")
	}
	p.callbacks = callbacks
	p.mu.Unlock()
	next := p.turnOptions
	if options.Model != "" && options.Model != next.Model {
		next.Model = options.Model
		next.ReasoningEffort = ""
	}
	if options.ReasoningEffort != "" {
		next.ReasoningEffort = options.ReasoningEffort
	}
	if options.ServiceTier != "" {
		next.ServiceTier = options.ServiceTier
	}
	if turnID != "" {
		if err := p.steer(threadID, turnID, appendDocuments(prompt, options.Documents), options.ImagePaths); err == nil {
			p.turnOptions = next
			return nil
		} else if p.currentTurnID() == turnID {
			return err
		}
	}
	next.Documents = options.Documents
	next.ImagePaths = options.ImagePaths
	if p.threadID != "" {
		if limits, err := p.readTurnRateLimits(); err == nil {
			p.mu.Lock()
			p.pendingQuota = limits.RateLimits.Primary
			p.mu.Unlock()
		}
	}
	if err := p.turn(threadID, prompt, next); err != nil {
		return err
	}
	next.Documents = nil
	next.ImagePaths = nil
	p.turnOptions = next
	return nil
}

// Cancel stops the active Codex turn for a local thread.
func IsActive(threadID string) bool {
	registry.Lock()
	p := registry.threads[threadID]
	registry.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
	}
	return p.currentTurnID() != ""
}

// Cancel stops the active Codex turn for a local thread.
func Cancel(threadID string) error {
	registry.Lock()
	p := registry.threads[threadID]
	registry.Unlock()
	if p == nil {
		return errors.New("当前没有可终止的 Codex 会话")
	}
	turnID := p.currentTurnID()
	if turnID == "" {
		return errors.New("当前没有正在执行的 Codex 回合")
	}
	_, err := p.request("turn/interrupt", map[string]string{"threadId": threadID, "turnId": turnID})
	if err != nil {
		return fmt.Errorf("终止 Codex 执行失败：%w", err)
	}
	return nil
}

func AnswerUserInput(threadID, requestID string, answers map[string][]string) error {
	registry.Lock()
	p := registry.threads[threadID]
	registry.Unlock()
	if p == nil {
		return errors.New("Codex 会话已断开，请重新发送消息")
	}
	select {
	case <-p.done:
		return errors.New("Codex 会话已断开，请重新发送消息")
	default:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	request, ok := p.pendingUserInput[requestID]
	if !ok {
		return errors.New("这个问题已失效，请等待 Codex 继续或重新发送消息")
	}
	result, err := serverRequestResult(request, answers)
	if err != nil {
		return err
	}
	if err := p.respondServerResult(request.ID, result); err != nil {
		return err
	}
	delete(p.pendingUserInput, requestID)
	return nil
}

// Read retrieves conversation content from Codex by its persisted thread ID. It never writes the content locally.
func (p *process) readTurnRateLimits() (AccountRateLimits, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := p.requestContext(ctx, "account/rateLimits/read", map[string]any{})
	if err != nil {
		return AccountRateLimits{}, err
	}
	var limits AccountRateLimits
	err = json.Unmarshal(raw, &limits)
	return limits, err
}

func Read(ctx context.Context, threadID string) ([]Message, error) {
	registry.Lock()
	p := registry.threads[threadID]
	registry.Unlock()
	if p != nil {
		select {
		case <-p.done:
			p = nil
		default:
		}
	}
	owned := false
	if p == nil {
		var err error
		p, err = newProcess()
		if err != nil {
			return nil, err
		}
		owned = true
	}
	if owned {
		defer p.close()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, err := p.requestContext(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": true})
	if err != nil {
		return nil, fmt.Errorf("读取 Codex 会话失败：%w", err)
	}
	var result struct {
		Thread struct {
			Turns []struct {
				ID          string            `json:"id"`
				Items       []json.RawMessage `json:"items"`
				Status      string            `json:"status"`
				StartedAt   int64             `json:"startedAt"`
				CompletedAt int64             `json:"completedAt"`
				Error       *turnError        `json:"error"`
			} `json:"turns"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("解析 Codex 会话失败：%w", err)
	}
	messages := []Message{}
	for _, turn := range result.Thread.Turns {
		messages = appendTurnMessages(messages, turn.ID, turn.Status, turn.Items, turn.StartedAt, turn.CompletedAt)
		if failure := turn.Error.failure(turn.Status); failure != "" {
			last := len(messages) - 1
			if last >= 0 && messages[last].TurnID == turn.ID && messages[last].Role == "codex" {
				messages[last].Failure = failure
			} else {
				reply := Message{TurnID: turn.ID, Role: "codex", Failure: failure, CreatedAt: conversationTimestamp(0, turn.CompletedAt)}
				if turn.StartedAt > 0 && turn.CompletedAt >= turn.StartedAt {
					elapsed := turn.CompletedAt - turn.StartedAt
					reply.ElapsedSeconds = &elapsed
				}
				messages = append(messages, reply)
			}
		}
	}
	p.mu.Lock()
	for i := range messages {
		if messages[i].Role == "codex" {
			messages[i].Tokens, messages[i].QuotaPercent = p.turnUsage(messages[i].TurnID)
			messages[i].CachedInputTokens = p.cachedInputTokens(messages[i].TurnID)
		}
	}
	p.mu.Unlock()
	for i := range messages {
		m := &messages[i]
		if m.Role == "codex" && (m.Tokens == nil || m.QuotaPercent == nil || m.CachedInputTokens == nil) {
			restoreUsage(usagePath(m.TurnID), m)
		}
	}
	return messages, nil
}

// Caller holds p.mu. A missing sample differs from a measured zero.
func (p *process) turnUsage(id string) (tokens *int64, quota *int32) {
	if value, ok := p.turnTokens[id]; ok {
		tokens = &value
	}
	if value, ok := p.turnQuota[id]; ok {
		quota = &value
	}
	return
}

// Caller holds p.mu.
func (p *process) cachedInputTokens(id string) *int64 {
	if value, ok := p.turnCachedInputTokens[id]; ok {
		return &value
	}
	return nil
}

func conversationTimestamp(itemMillis, turnSeconds int64) *time.Time {
	if itemMillis > 0 {
		stamp := time.UnixMilli(itemMillis).UTC()
		return &stamp
	}
	if turnSeconds > 0 {
		stamp := time.Unix(turnSeconds, 0).UTC()
		return &stamp
	}
	return nil
}

func appendTurnMessages(messages []Message, turnID, status string, items []json.RawMessage, startedAt, completedAt int64) []Message {
	var steps []Step
	var visibleParts []string
	var replyAt *time.Time
	var activities []Activity
	var finalParts []string
	var unphasedParts []string
	var hasCommentary bool
	flushReply := func() {
		if len(visibleParts) > 0 || len(steps) > 0 {
			reply := Message{TurnID: turnID, Role: "codex", Text: strings.Join(visibleParts, "\n\n"), Steps: steps, Activities: activities, CreatedAt: replyAt}
			if len(finalParts) > 0 || hasCommentary {
				parts := finalParts
				if len(parts) == 0 {
					parts = unphasedParts
				}
				finalText := strings.Join(parts, "\n\n")
				reply.FinalText = &finalText
			}
			if startedAt > 0 && completedAt >= startedAt {
				elapsed := completedAt - startedAt
				reply.ElapsedSeconds = &elapsed
			}
			messages = append(messages, reply)
		}
		steps = nil
		activities = nil
		finalParts = nil
		unphasedParts = nil
		hasCommentary = false
		visibleParts = nil
		replyAt = nil
	}
	for _, rawItem := range items {
		if step, ok := stepFromItem(rawItem, status != "inProgress"); ok {
			steps = append(steps, step)
			activities = append(activities, Activity{StepID: step.ID})
			continue
		}
		var item struct {
			Phase         string `json:"phase"`
			Type          string `json:"type"`
			Text          string `json:"text"`
			StartedAtMs   int64  `json:"startedAtMs"`
			CompletedAtMs int64  `json:"completedAtMs"`
			Content       []struct {
				Type string `json:"type"`
				Text string `json:"text"`
				Path string `json:"path"`
			} `json:"content"`
		}
		if json.Unmarshal(rawItem, &item) != nil {
			continue
		}
		switch item.Type {
		case "userMessage":
			var text strings.Builder
			var images []string
			for _, part := range item.Content {
				if part.Type == "text" {
					text.WriteString(part.Text)
				}
				if part.Type == "localImage" && part.Path != "" {
					images = append(images, part.Path)
				}
			}
			if text.Len() > 0 || len(images) > 0 {
				flushReply()
				prompt, documents := splitDocuments(text.String())
				messages = append(messages, Message{TurnID: turnID, Role: "user", Text: prompt, Documents: documents, Images: images, CreatedAt: conversationTimestamp(item.StartedAtMs, startedAt)})
			}
		case "agentMessage", "plan":
			if item.Text != "" {
				visibleParts = append(visibleParts, item.Text)
				switch item.Phase {
				case "final_answer":
					finalParts = append(finalParts, item.Text)
				case "commentary":
					activities = append(activities, Activity{Text: item.Text})
					hasCommentary = true
				default:
					unphasedParts = append(unphasedParts, item.Text)
				}
				stamp := item.CompletedAtMs
				if stamp == 0 {
					stamp = item.StartedAtMs
				}
				if stamp > 0 {
					replyAt = conversationTimestamp(stamp, 0)
				}
			}
		}
	}
	if replyAt == nil {
		replyAt = conversationTimestamp(0, completedAt)
	}
	flushReply()
	if status == "interrupted" {
		messages = append(messages, Message{TurnID: turnID, Role: "codex", Text: "用户已终止", CreatedAt: conversationTimestamp(0, completedAt)})
	}
	return messages
}

// ReleaseThread closes this workbench's idle writer for the given Codex thread.
func ReleaseThread(threadID string) error {
	registry.Lock()
	p := registry.threads[threadID]
	if p != nil {
		select {
		case <-p.done:
			delete(registry.threads, threadID)
			p = nil
		default:
		}
	}
	registry.Unlock()
	if p == nil {
		return nil
	}
	if p.currentTurnID() != "" {
		return errors.New("Codex 正在执行，暂时不能释放会话写入锁")
	}
	CloseThread(threadID)
	return nil
}

// CloseAll terminates app-server subprocesses during workbench shutdown.
func CloseAll() {
	registry.Lock()
	all := registry.threads
	registry.threads = map[string]*process{}
	registry.Unlock()
	for _, p := range all {
		p.close()
	}
}

func newProcess() (*process, error) {
	bin := os.Getenv("CODEX_BIN")
	if bin == "" {
		bin = "codex"
	}
	log.Printf("codex app-server: stage=resolve_binary configured=%q", bin)
	path, err := exec.LookPath(bin)
	if err != nil {
		log.Printf("codex app-server: stage=resolve_binary failed configured=%q err=%v", bin, err)
		return nil, fmt.Errorf("找不到 Codex 可执行文件 %q", bin)
	}
	log.Printf("codex app-server: stage=resolve_binary complete path=%q", path)
	args := []string{"--enable", "default_mode_request_user_input"}
	if catalog := strings.TrimSpace(os.Getenv("WORKFLOW_CODEX_MODEL_CATALOG")); catalog != "" {
		encoded, err := json.Marshal(catalog)
		if err != nil {
			return nil, err
		}
		args = append(args, "-c", "model_catalog_json="+string(encoded))
	}
	cmd := exec.Command(path, append(args, "app-server", "--stdio")...)
	in, err := cmd.StdinPipe()
	if err != nil {
		log.Printf("codex app-server: stage=stdin_pipe failed err=%v", err)
		return nil, fmt.Errorf("创建 Codex app-server 标准输入管道：%w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		log.Printf("codex app-server: stage=stdout_pipe failed err=%v", err)
		return nil, fmt.Errorf("创建 Codex app-server 标准输出管道：%w", err)
	}
	// Keep app-server diagnostics visible so startup failures are not hidden.
	cmd.Stderr = os.Stderr
	log.Printf("codex app-server: stage=process_start command=%q args=%q", path, cmd.Args[1:])
	if err = cmd.Start(); err != nil {
		log.Printf("codex app-server: stage=process_start failed err=%v", err)
		return nil, fmt.Errorf("启动 codex app-server：%w", err)
	}
	p := &process{
		cmd:              cmd,
		input:            in,
		waiters:          map[string]chan response{},
		pendingUserInput: map[string]response{},
		done:             make(chan struct{}),
		notifications:    make(chan response, 128),
	}
	log.Printf("codex app-server: stage=process_start complete pid=%d", cmd.Process.Pid)
	go p.read(out)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log.Printf("codex app-server: stage=initialize started pid=%d", cmd.Process.Pid)
	_, err = p.requestContext(ctx, "initialize", map[string]any{"clientInfo": map[string]string{"name": "codex_workflow_workbench", "version": "0.1.0"}, "capabilities": map[string]any{"experimentalApi": true}})
	if err != nil {
		log.Printf("codex app-server: stage=initialize failed pid=%d err=%v", cmd.Process.Pid, err)
		p.close()
		return nil, fmt.Errorf("app-server 初始化失败：%w", err)
	}
	log.Printf("codex app-server: stage=initialize complete pid=%d", cmd.Process.Pid)
	if err = p.notify("initialized", map[string]any{}); err != nil {
		log.Printf("codex app-server: stage=initialized_notification failed pid=%d err=%v", cmd.Process.Pid, err)
		p.close()
		return nil, err
	}
	log.Printf("codex app-server: stage=ready pid=%d", cmd.Process.Pid)
	return p, nil
}

func (p *process) setCallbacks(callbacks Callbacks) {
	p.mu.Lock()
	p.callbacks = callbacks
	p.mu.Unlock()
}
func (p *process) read(out io.Reader) {
	defer func() {
		if err := p.cmd.Wait(); err != nil {
			log.Printf("codex app-server: process_exit pid=%d err=%v", p.cmd.Process.Pid, err)
		} else {
			log.Printf("codex app-server: process_exit pid=%d", p.cmd.Process.Pid)
		}
		p.mu.Lock()
		p.activeTurnID = ""
		callback, intentional := p.callbacks.OnExited, p.closing
		p.mu.Unlock()
		close(p.done)
		if !intentional && callback != nil {
			go callback()
		}
	}()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	for scanner.Scan() {
		var msg response
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			log.Printf("codex app-server: invalid_json pid=%d err=%v", p.cmd.Process.Pid, err)
			continue
		}
		if msg.Method != "" {
			if len(msg.ID) > 0 {
				p.handleServerRequest(msg)
			} else {
				p.handleNotification(msg)
			}
			continue
		}
		if len(msg.ID) == 0 {
			continue
		}
		var id string
		_ = json.Unmarshal(msg.ID, &id)
		p.mu.Lock()
		ch := p.waiters[id]
		delete(p.waiters, id)
		p.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
	if err := scanner.Err(); err != nil {
		log.Printf("codex app-server: stdout_read_failed pid=%d err=%v", p.cmd.Process.Pid, err)
	}
	p.mu.Lock()
	for id, ch := range p.waiters {
		delete(p.waiters, id)
		ch <- response{
			Error: &struct {
				Message string `json:"message"`
			}{
				Message: "app-server 连接已关闭",
			},
		}
	}
	p.mu.Unlock()
}

func (p *process) handleServerRequest(msg response) {
	request, err := decodeServerRequest(msg)
	if err != nil {
		code := -32602
		if errors.Is(err, errUnsupportedServerRequest) {
			code = -32601
		}
		log.Printf("codex app-server: server_request_rejected method=%s code=%d", msg.Method, code)
		p.respondServerError(msg.ID, code, err.Error())
		return
	}
	requestID := jsonRPCIDKey(msg.ID)
	if requestID == "" {
		p.respondServerError(msg.ID, -32600, "invalid request id")
		return
	}
	if isReadOnlyMySQLApproval(msg) && len(request.Questions) == 1 && !request.Questions[0].IsOther {
		result, err := serverRequestResult(msg, map[string][]string{"decision": {allowOnce}})
		if err == nil {
			err = p.respondServerResult(msg.ID, result)
		}
		if err != nil {
			log.Printf("codex app-server: failed to answer read-only MySQL approval: %v", err)
		}
		return
	}
	p.mu.Lock()
	callback := p.callbacks.OnUserInput
	if callback != nil {
		p.pendingUserInput[requestID] = msg
	}
	p.mu.Unlock()
	if callback == nil {
		p.respondServerError(msg.ID, -32603, "user input is not available")
		return
	}
	request.RequestID = requestID
	callback(request)
}

func jsonRPCIDKey(id json.RawMessage) string {
	var value string
	if json.Unmarshal(id, &value) == nil {
		return value
	}
	return strings.TrimSpace(string(id))
}

func (p *process) respondServerResult(id json.RawMessage, result any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	if err != nil {
		return err
	}
	return p.write(body)
}

func (p *process) respondServerError(id json.RawMessage, code int, message string) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"error":   map[string]any{"code": code, "message": message},
	})
	if err == nil {
		_ = p.write(body)
	}
}

func (p *process) handleNotification(msg response) {
	if msg.Method == "thread/tokenUsage/updated" {
		var event struct {
			TurnID     string `json:"turnId"`
			TokenUsage struct {
				Total struct {
					TotalTokens       int64  `json:"totalTokens"`
					CachedInputTokens *int64 `json:"cachedInputTokens"`
				} `json:"total"`
				Last struct {
					TotalTokens       int64  `json:"totalTokens"`
					CachedInputTokens *int64 `json:"cachedInputTokens"`
				} `json:"last"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(msg.Params, &event) == nil {
			p.mu.Lock()
			if p.turnTokens == nil {
				p.turnTokens = make(map[string]int64)
			}
			increment := event.TokenUsage.Total.TotalTokens - p.lastTokenTotal
			if p.lastTokenTotal == 0 {
				increment = event.TokenUsage.Last.TotalTokens
			}
			id := event.TurnID
			if id == "" {
				id = p.activeTurnID
			}
			if increment > 0 && id != "" {
				p.turnTokens[id] += increment
			}
			if total := event.TokenUsage.Total.CachedInputTokens; total != nil {
				var increment *int64
				if p.lastCachedInputTotal == nil || *total < *p.lastCachedInputTotal {
					increment = event.TokenUsage.Last.CachedInputTokens
				} else {
					delta := *total - *p.lastCachedInputTotal
					increment = &delta
				}
				if id != "" && increment != nil {
					if p.turnCachedInputTokens == nil {
						p.turnCachedInputTokens = make(map[string]int64)
					}
					p.turnCachedInputTokens[id] += *increment
				}
				p.lastCachedInputTotal = total
			}
			if event.TokenUsage.Total.TotalTokens > p.lastTokenTotal {
				p.lastTokenTotal = event.TokenUsage.Total.TotalTokens
			}
			p.mu.Unlock()
		}
		return
	}
	if msg.Method == "serverRequest/resolved" {
		var params struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(msg.Params, &params) == nil && len(params.RequestID) > 0 {
			id := jsonRPCIDKey(params.RequestID)
			p.mu.Lock()
			_, pending := p.pendingUserInput[id]
			delete(p.pendingUserInput, id)
			callback := p.callbacks.OnUserInputResolved
			p.mu.Unlock()
			if pending && callback != nil {
				callback(id)
			}
		}
		return
	}
	startedTurnID := ""
	if msg.Method == "turn/started" {
		var params struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Params, &params) == nil {
			startedTurnID = params.Turn.ID
		}
	}
	completedTurnID := ""
	if msg.Method == "turn/completed" {
		var params struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(msg.Params, &params) == nil {
			completedTurnID = params.Turn.ID
		}
	}
	p.mu.Lock()
	callbacks := p.callbacks
	phase := p.activePhase
	if startedTurnID != "" {
		p.activeTurnID = startedTurnID
		if p.pendingQuota != nil {
			if p.turnQuotaStart == nil {
				p.turnQuotaStart = make(map[string]RateLimitWindow)
			}
			p.turnQuotaStart[startedTurnID] = *p.pendingQuota
			p.pendingQuota = nil
		}
		p.streamItemID = ""
		p.reconnectAttempt = 0
	}
	if completedTurnID != "" && p.activeTurnID == completedTurnID {
		p.activeTurnID = ""
	}
	if completedTurnID != "" {
		p.lastCompletedTurnID = completedTurnID
	}
	summary := eventSummary(msg)
	shouldEmitEvent := summary != "" && summary != p.lastEventSummary
	if shouldEmitEvent {
		p.lastEventSummary = summary
	}
	p.mu.Unlock()
	if callbacks.OnEvent != nil && shouldEmitEvent {
		go callbacks.OnEvent(Event{
			Summary: summary,
		})
	}
	if msg.Method == "error" && callbacks.OnReconnect != nil {
		var event struct {
			WillRetry bool `json:"willRetry"`
			Error     struct {
				Message           string  `json:"message"`
				AdditionalDetails *string `json:"additionalDetails"`
			} `json:"error"`
		}
		if json.Unmarshal(msg.Params, &event) == nil && event.WillRetry {
			p.mu.Lock()
			p.reconnectAttempt++
			attempt := p.reconnectAttempt
			p.mu.Unlock()
			reason := event.Error.Message
			if event.Error.AdditionalDetails != nil && *event.Error.AdditionalDetails != "" {
				reason += "\n" + *event.Error.AdditionalDetails
			}
			callbacks.OnReconnect(Reconnect{Attempt: attempt, Reason: limitStepOutput(reason)})
		}
	}
	if msg.Method == "turn/started" && callbacks.OnTurnStarted != nil {
		callbacks.OnTurnStarted()
	}
	if msg.Method == "item/started" || msg.Method == "item/completed" {
		var params struct {
			Item struct {
				Type  string `json:"type"`
				Phase string `json:"phase"`
			} `json:"item"`
		}
		if json.Unmarshal(msg.Params, &params) == nil && params.Item.Type == "agentMessage" {
			switch {
			case msg.Method == "item/started" && params.Item.Phase == "final_answer" && callbacks.OnFinalAnswer != nil:
				callbacks.OnFinalAnswer()
			case msg.Method == "item/completed" && params.Item.Phase == "commentary" && callbacks.OnCommentaryDone != nil:
				callbacks.OnCommentaryDone()
			}
		}
	}
	if (msg.Method == "item/agentMessage/delta" || msg.Method == "item/plan/delta") && callbacks.OnMessageDelta != nil {
		var params struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
			Text   string `json:"text"`
		}
		if json.Unmarshal(msg.Params, &params) == nil {
			if params.Delta == "" {
				params.Delta = params.Text
			}
			if params.Delta != "" {
				itemID := msg.Method + ":" + params.ItemID
				if p.streamItemID != "" && p.streamItemID != itemID {
					params.Delta = "\n\n" + params.Delta
				}
				p.streamItemID = itemID
				callbacks.OnMessageDelta(params.Delta)
			}
		}
	}
	if (msg.Method == "item/started" || msg.Method == "item/completed") && callbacks.OnStep != nil {
		var params struct {
			Item json.RawMessage `json:"item"`
		}
		if json.Unmarshal(msg.Params, &params) == nil {
			if step, ok := stepFromItem(params.Item, msg.Method == "item/completed"); ok {
				callbacks.OnStep(step)
			}
		}
	}
	if msg.Method != "turn/completed" || callbacks.OnTurnCompleted == nil {
		return
	}
	var params struct {
		Turn struct {
			Status string     `json:"status"`
			Error  *turnError `json:"error"`
			Items  []struct {
				Phase string `json:"phase"`
				Type  string `json:"type"`
				Text  string `json:"text"`
			} `json:"items"`
		} `json:"turn"`
	}
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	var text, finalSummary string
	var finalParts []string
	for _, item := range params.Turn.Items {
		if item.Type == "agentMessage" || item.Type == "plan" {
			if text != "" {
				text += "\n"
			}
			text += item.Text
			if item.Type == "agentMessage" && item.Phase != "commentary" {
				finalSummary = item.Text
				if item.Phase == "final_answer" {
					finalParts = append(finalParts, item.Text)
				}
			}
		}
	}
	if len(finalParts) != 0 {
		finalSummary = strings.Join(finalParts, "\n\n")
	}
	result := TurnResult{
		TurnID:  completedTurnID,
		Phase:   phase,
		Text:    text,
		Summary: finalSummary,
		Status:  params.Turn.Status,
		Failure: params.Turn.Error.failure(params.Turn.Status),
	}
	if params.Turn.Error != nil {
		result.Error = params.Turn.Error.Message
	}
	go func() {
		p.mu.Lock()
		start, ok := p.turnQuotaStart[completedTurnID]
		delete(p.turnQuotaStart, completedTurnID)
		p.mu.Unlock()
		if ok {
			if limits, err := p.readTurnRateLimits(); err == nil && limits.RateLimits.Primary != nil {
				end := limits.RateLimits.Primary
				if end.UsedPercent >= start.UsedPercent && (start.ResetsAt == nil || end.ResetsAt == nil || *start.ResetsAt == *end.ResetsAt) {
					p.mu.Lock()
					if p.turnQuota == nil {
						p.turnQuota = make(map[string]int32)
					}
					p.turnQuota[completedTurnID] = end.UsedPercent - start.UsedPercent
					p.mu.Unlock()
				}
			}
		}
		p.mu.Lock()
		result.Tokens, result.QuotaPercent = p.turnUsage(completedTurnID)
		result.CachedInputTokens = p.cachedInputTokens(completedTurnID)
		p.mu.Unlock()
		cacheUsage(usagePath(result.TurnID), cachedUsage{Tokens: result.Tokens, QuotaPercent: result.QuotaPercent, CachedInputTokens: result.CachedInputTokens})
		callbacks.OnTurnCompleted(result)
	}()
}

func eventSummary(msg response) string {
	switch msg.Method {
	case "turn/started":
		return "Codex 开始处理"
	case "turn/completed":
		return "Codex 本轮处理完成"
	case "item/started":
		return "Codex 开始执行活动"
	case "item/agentMessage/delta":
		return "Codex 正在生成回复"
	default:
		return ""
	}
}

func (p *process) request(method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return p.requestContext(ctx, method, params)
}
func (p *process) requestContext(ctx context.Context, method string, params any) (json.RawMessage, error) {
	p.mu.Lock()
	p.seq++
	id := fmt.Sprint(p.seq)
	ch := make(chan response, 1)
	p.waiters[id] = ch
	p.mu.Unlock()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		log.Printf("codex app-server: rpc_encode_failed method=%s id=%s err=%v", method, id, err)
		return nil, err
	}
	if err = p.write(body); err != nil {
		p.mu.Lock()
		delete(p.waiters, id)
		p.mu.Unlock()
		log.Printf("codex app-server: rpc_write_failed method=%s id=%s err=%v", method, id, err)
		return nil, err
	}
	select {
	case got := <-ch:
		if got.Error != nil {
			log.Printf("codex app-server: rpc_failed method=%s id=%s err=%s", method, id, got.Error.Message)
			return nil, errors.New(got.Error.Message)
		}
		log.Printf("codex app-server: rpc_complete method=%s id=%s", method, id)
		return got.Result, nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.waiters, id)
		p.mu.Unlock()
		log.Printf("codex app-server: rpc_timeout method=%s id=%s err=%v", method, id, ctx.Err())
		return nil, ctx.Err()
	case <-p.done:
		log.Printf("codex app-server: rpc_failed method=%s id=%s reason=process_exited", method, id)
		return nil, errors.New("app-server 已退出")
	}
}
func (p *process) notify(method string, params any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	return p.write(body)
}
func (p *process) write(body []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err := p.input.Write(append(body, '\n'))
	return err
}
func turnInput(prompt string, imagePaths []string) []map[string]any {
	input := []map[string]any{{"type": "text", "text": prompt}}
	for _, path := range imagePaths {
		input = append(input, map[string]any{"type": "localImage", "path": path})
	}
	return input
}

func (p *process) turn(threadID, prompt string, options TurnOptions) error {
	params := map[string]any{"threadId": threadID, "approvalPolicy": "never", "sandboxPolicy": map[string]any{"type": "dangerFullAccess"}, "input": turnInput(appendDocuments(prompt, options.Documents), options.ImagePaths)}
	if options.ServiceTier != "" {
		params["serviceTier"] = options.ServiceTier
	}
	phase := promptPhase(prompt)
	p.mu.Lock()
	p.activePhase = phase
	p.mu.Unlock()
	settings := map[string]any{"model": options.Model}
	if options.ReasoningEffort != "" {
		settings["reasoning_effort"] = options.ReasoningEffort
	}
	params["collaborationMode"] = map[string]any{"mode": "default", "settings": settings}

	log.Printf("codex app-server: stage=turn_start started thread_id=%s phase=%q model=%q reasoning_effort=%q service_tier=%q", threadID, phase, options.Model, options.ReasoningEffort, options.ServiceTier)
	raw, err := p.request("turn/start", params)
	if err != nil {
		log.Printf("codex app-server: stage=turn_start failed thread_id=%s phase=%q err=%v", threadID, phase, err)
		return fmt.Errorf("提交 Codex 指令失败：%w", err)
	}
	var result struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(raw, &result) == nil && result.Turn.ID != "" {
		p.mu.Lock()
		if p.lastCompletedTurnID != result.Turn.ID {
			p.activeTurnID = result.Turn.ID
		}
		p.mu.Unlock()
	}
	log.Printf("codex app-server: stage=turn_start accepted thread_id=%s phase=%q", threadID, phase)
	return nil
}

func (p *process) steer(threadID, turnID, prompt string, imagePaths []string) error {
	params := map[string]any{
		"threadId":       threadID,
		"expectedTurnId": turnID,
		"input":          turnInput(prompt, imagePaths),
	}
	log.Printf("codex app-server: stage=turn_steer started thread_id=%s turn_id=%s", threadID, turnID)
	raw, err := p.request("turn/steer", params)
	if err != nil {
		log.Printf("codex app-server: stage=turn_steer failed thread_id=%s turn_id=%s err=%v", threadID, turnID, err)
		return fmt.Errorf("发送 Codex 执行中引导失败：%w", err)
	}
	var result struct {
		TurnID string `json:"turnId"`
	}
	if json.Unmarshal(raw, &result) == nil && result.TurnID != "" {
		p.mu.Lock()
		p.activeTurnID = result.TurnID
		p.mu.Unlock()
	}
	log.Printf("codex app-server: stage=turn_steer accepted thread_id=%s turn_id=%s", threadID, turnID)
	return nil
}

func (p *process) currentTurnID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeTurnID
}

func promptPhase(prompt string) string {
	instructions, _, _ := strings.Cut(prompt, "\nUser request or context:\n")
	for _, line := range strings.Split(instructions, "\n") {
		if phase, ok := strings.CutPrefix(line, "Phase: "); ok {
			name, _, _ := strings.Cut(phase, ".")
			return name
		}
	}
	return ""
}
func (p *process) close() {
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	_ = p.input.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
	}
}
