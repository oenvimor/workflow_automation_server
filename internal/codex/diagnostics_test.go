package codex

import (
	"bytes"
	"encoding/json"
	"testing"
	d "workflow-automation/internal/diagnostics"
)

func TestUsageObserver(t *testing.T) {
	var o observer
	o.initialize("th", "start", []byte(`{"model":"initial","reasoningEffort":"low","serviceTier":"fast","cwd":"SECRET"}`))
	var events []d.Event
	cb := Callbacks{Usage: d.Context{Task: "task", Phase: "plan"}, UsageSink: func(e d.Event) { events = append(events, e) }}
	opts := TurnOptions{Model: "requested", ReasoningEffort: "high", Documents: []Document{{Content: "SECRET"}}}
	text := appendDocuments("中文", opts.Documents)
	o.prepare(cb, "plan", text, opts)
	send := func(method, params string) { o.observe(response{Method: method, Params: json.RawMessage(params)}) }
	send("thread/tokenUsage/updated", `{"threadId":"other","turnId":"a","tokenUsage":{"total":{"totalTokens":99}}}`)
	send("thread/tokenUsage/updated", `{"threadId":"th","turnId":"a","tokenUsage":{"total":{"totalTokens":4},"last":{"totalTokens":4}}}`)
	send("turn/started", `{"threadId":"th","turn":{"id":"a"}}`)
	o.accepted("a")
	for _, method := range []string{"item/started", "item/completed"} {
		send(method, `{"threadId":"th","turnId":"a","item":{"id":"x","type":"mcpToolCall","output":"SECRET"}}`)
	}
	o.steer("a", "中文", nil, nil)
	o.steer("a", "123", nil, nil)
	send("model/rerouted", `{"threadId":"th","turnId":"a","fromModel":"requested","toModel":"other"}`)
	send("turn/completed", `{"threadId":"th","turn":{"id":"a","status":"interrupted","durationMs":90}}`)
	var turn d.Turn
	var cp d.Checkpoint
	for _, e := range events {
		turn.Apply(&cp, e)
	}
	raw, _ := json.Marshal(events)
	if bytes.Contains(raw, []byte("SECRET")) || len(events) != 7 || turn.Initial.Bytes != int64(len(text)) || *turn.Initial.Size != 6 || turn.Steer.Bytes != 9 || *turn.Tools != 1 || *turn.Duration != 90 || *turn.Total != 4 || *turn.Settings.Model != "initial" || *turn.Requested.Model != "requested" || *turn.Confirmed.Model != "other" || turn.Confirmed.Effort != nil {
		t.Fatalf("events=%d %+v", len(events), turn)
	}
}

func TestObserverRequestIsUnchanged(t *testing.T) {
	p := &process{waiters: map[string]chan response{}, done: make(chan struct{})}
	p.usage.initialize("thread", "start", nil)
	var events []d.Event
	p.callbacks = Callbacks{Usage: d.Context{Task: "private-diagnostic-task"}, UsageSink: func(e d.Event) { events = append(events, e) }}
	p.input = turnRequestWriter(func(body []byte) (int, error) {
		var req struct {
			ID, Method string
			Params     struct{ Input []struct{ Text string } }
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return 0, err
		}
		if bytes.Contains(body, []byte("private-diagnostic-task")) || len(req.Params.Input) != 1 || req.Params.Input[0].Text != "用户原文" || req.Method != "turn/start" {
			t.Fatal("diagnostics changed request")
		}
		p.mu.Lock()
		waiter := p.waiters[req.ID]
		delete(p.waiters, req.ID)
		p.mu.Unlock()
		waiter <- response{Result: json.RawMessage(`{"turn":{"id":"test"}}`)}
		return len(body), nil
	})
	if err := p.turn("thread", "用户原文", TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	p.handleNotification(response{Method: "turn/started", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"test"}}`)})
	if len(events) != 1 || events[0].ID != "test" || events[0].Start.Initial.Bytes != 12 {
		t.Fatal(events)
	}
}

func TestObserverDelayedStarted(t *testing.T) {
	var o observer
	o.initialize("th", "start", nil)
	var events []d.Event
	cb := Callbacks{Usage: d.Context{Task: "task", Initiator: "automatic"}, UsageSink: func(e d.Event) { events = append(events, e) }}
	notify := func(method, id string) {
		o.observe(response{Method: method, Params: json.RawMessage(`{"threadId":"th","turn":{"id":"` + id + `","status":"completed"}}`)})
	}
	for _, id := range []string{"a", "b"} {
		o.prepare(cb, "plan", "", TurnOptions{})
		o.accepted(id)
		notify("turn/started", id)
		notify("turn/completed", id)
	}
	events = nil
	o.prepare(cb, "development", "", TurnOptions{})
	notify("turn/started", "a")
	notify("turn/started", "unknown-old")
	if o.pending == nil || o.current != "b" || len(events) != 0 {
		t.Fatal("replay consumed pending context")
	}
	o.observe(response{Method: "thread/tokenUsage/updated", Params: json.RawMessage(`{"threadId":"th","turnId":"c","tokenUsage":{"total":{"totalTokens":9}}}`)})
	notify("turn/started", "c")
	o.accepted("c")
	notify("turn/started", "c")
	if len(events) != 2 || events[0].ID != "c" || events[0].Start == nil || events[0].Start.Parent != "b" || events[1].ID != "c" || events[1].Sample == nil {
		t.Fatalf("unexpected binding %+v", events)
	}
}

func TestObserverRejectsHistoricalResponse(t *testing.T) {
	var o observer
	o.initialize("th", "start", nil)
	var starts []string
	cb := Callbacks{Usage: d.Context{Task: "task"}, UsageSink: func(e d.Event) {
		if e.Start != nil {
			starts = append(starts, e.ID)
		}
	}}
	for _, id := range []string{"a", "b", "a", "c"} {
		o.prepare(cb, "plan", "", TurnOptions{})
		o.accepted(id)
	}
	if len(starts) != 3 || starts[2] != "c" {
		t.Fatal(starts)
	}
}
