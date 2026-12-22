package codex

import (
	"encoding/json"
	"os"
	"slices"
	"sync"
	"time"
	d "workflow-automation/internal/diagnostics"
)

// Independent of callbacks, which can be replaced by an in-flight steer.
type observer struct {
	recent                  [32]string
	next                    int
	early                   []usageNotice
	overflow                bool
	mu                      sync.Mutex
	thread, action, current string
	settings                d.Settings
	pending                 *d.Start
	submit                  func(d.Event)
	task                    string
	tools                   map[string]bool
	extra                   *d.Input
}

func (o *observer) initialize(thread, action string, raw []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.thread, o.action = thread, action
	_ = json.Unmarshal(raw, &o.settings)
}

func inputSize(text string, docs []Document, paths []string) d.Input {
	var size int64
	v := d.Input{Bytes: int64(len(text)), Count: len(docs) + len(paths), Size: &size}
	for _, doc := range docs {
		size += int64(len(doc.Content))
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			v.Size = nil
			break
		}
		size += info.Size()
	}
	return v
}

func specified(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (o *observer) prepare(cb Callbacks, phase, text string, options TurnOptions) {
	if cb.UsageSink == nil {
		return
	}
	input := inputSize(text, options.Documents, options.ImagePaths)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.submit, o.task = cb.UsageSink, cb.Usage.Task
	o.pending = &d.Start{
		Context: cb.Usage, Mode: phase, Action: o.action, Settings: o.settings,
		Requested: d.Settings{Model: specified(options.Model), Effort: specified(options.ReasoningEffort), Tier: specified(options.ServiceTier)},
		Initial:   input, Started: time.Now().UTC(),
	}
}

func (o *observer) bind(id string) {
	if o.pending == nil || id == "" || o.current == id || slices.Contains(o.recent[:], id) {
		return
	}
	if o.pending.Initiator == "automatic" && o.current != "" {
		o.pending.Parent = o.current
	}
	o.recent[o.next] = id
	o.next = (o.next + 1) % len(o.recent)
	o.current = id
	o.tools = map[string]bool{}
	o.extra = nil
	o.emit(d.Event{ID: id, Start: o.pending})
	o.pending = nil
	o.action = "reuse"
	if o.overflow {
		o.emit(d.Event{ID: id, Gap: "dropped"})
	}
	for _, early := range o.early {
		if early.TurnID == id {
			o.record(early)
		}
	}
	o.early = nil
	o.overflow = false
}

func (o *observer) accepted(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.bind(id)
	o.early = nil
	o.overflow = false
	o.pending = nil
}

func (o *observer) emit(e d.Event) {
	if o.submit == nil || e.ID == "" {
		return
	}
	e.Thread = o.thread
	e.Task = o.task
	o.submit(e)
}

func (o *observer) steer(id, text string, docs []Document, paths []string) {
	input := inputSize(text, docs, paths)
	o.mu.Lock()
	defer o.mu.Unlock()
	if id != o.current {
		return
	}
	if prior := o.extra; prior != nil {
		input.Bytes += prior.Bytes
		input.Count += prior.Count
		if prior.Size == nil || input.Size == nil {
			input.Size = nil
		} else {
			*input.Size += *prior.Size
		}
	}
	o.extra = &input
	o.emit(d.Event{ID: id, Steer: &input})
}

type usageNotice struct {
	method           string
	ThreadID, TurnID string
	Turn             struct {
		ID, Status string
		Duration   *int64 `json:"durationMs"`
	}
	ThreadSettings     struct{ Model, Effort, ServiceTier *string }
	TokenUsage         *d.Sample
	Item               struct{ ID, Type string }
	FromModel, ToModel string
}

func (o *observer) observe(msg response) {
	switch msg.Method {
	case "thread/settings/updated", "turn/started", "turn/completed", "thread/tokenUsage/updated", "item/started", "item/completed", "model/rerouted":
	default:
		return
	}
	n := usageNotice{method: msg.Method}
	if json.Unmarshal(msg.Params, &n) != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if n.ThreadID == "" || n.ThreadID != o.thread {
		return
	}
	if msg.Method == "thread/settings/updated" {
		s := n.ThreadSettings
		o.settings = d.Settings{Model: s.Model, Effort: s.Effort, Tier: s.ServiceTier}
		return
	}
	if o.submit == nil {
		return
	}
	if n.Turn.ID != "" {
		n.TurnID = n.Turn.ID
	}
	id := n.TurnID
	if id == "" {
		o.emit(d.Event{ID: o.current, Gap: "missing_identity"})
		return
	}
	if msg.Method == "turn/started" {
		// started 可迟到或重放，不能证明该轮属于正在发送的请求。
		// 仅用 turn/start 的对应响应绑定，先到的事件按 ID 在 early 中等待。
		return
	}
	if o.pending != nil && id != o.current && !slices.Contains(o.recent[:], id) {
		if len(o.early) < 32 {
			o.early = append(o.early, n)
		} else {
			o.overflow = true
		}
		return
	}
	o.record(n)
}

func (o *observer) record(n usageNotice) {
	id := n.TurnID
	e := d.Event{ID: id}
	switch n.method {
	case "turn/completed":
		e.Status = n.Turn.Status
		e.Duration = n.Turn.Duration
		if id == o.current {
			count := int64(len(o.tools))
			e.Tools = &count
		}
	case "thread/tokenUsage/updated":
		e.Sample = n.TokenUsage
		if e.Sample == nil {
			e.Gap = "missing_sample"
		}
	case "model/rerouted":
		e.Route = &d.Route{From: n.FromModel, To: n.ToModel}
	default:
		if id != o.current {
			return
		}
		switch n.Item.Type {
		case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "webSearch", "imageView", "imageGeneration":
		default:
			return
		}
		if o.tools[n.Item.ID] {
			return
		}
		if n.Item.ID == "" || len(o.tools) >= 4096 {
			e.Gap = "tool_coverage"
		} else {
			o.tools[n.Item.ID] = true
			count := int64(len(o.tools))
			e.Tools = &count
		}
	}
	o.emit(e)
}
