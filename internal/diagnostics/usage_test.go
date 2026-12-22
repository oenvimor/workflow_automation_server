package diagnostics

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

func ptr(n int64) *int64 { return &n }

func counts(n int64) Counts { return Counts{ptr(n), ptr(0), ptr(0), ptr(0), ptr(n)} }

func TestBoundaries(t *testing.T) {
	var a, b Turn
	var cp Checkpoint
	start := func(turn *Turn, id, action string) {
		turn.Apply(&cp, Event{ID: id, Thread: "thread", Start: &Start{Action: action}})
	}
	sample := func(turn *Turn, n, last int64) {
		turn.Apply(&cp, Event{Sample: &Sample{Total: counts(n), Last: counts(last)}})
	}
	start(&a, "a", "start")
	sample(&a, 100, 100)
	sample(&a, 175, 75)
	sample(&a, 175, 75)
	if *a.Total != 175 || *a.Cached != 0 || a.Gap != "" {
		t.Fatal(a)
	}
	start(&b, "b", "resume")
	sample(&b, 175, 75)
	sample(&b, 205, 30)
	sample(&a, 175, 75)
	sample(&b, 245, 40)
	if *a.Total != 175 || *b.Total != 70 || b.Gap != "" {
		t.Fatal(a, b)
	}
	sample(&b, 225, 20)
	sample(&b, 245, 40)
	if *b.Total != 70 || b.Gap == "" {
		t.Fatal(b)
	}
	sample(&a, 260, 15)
	sample(&b, 290, 30)
	if *b.Total != 70 || a.Gap != "late_sample" {
		t.Fatal(a, b)
	}
	cp = Checkpoint{}
	a = Turn{}
	start(&a, "c", "resume")
	sample(&a, 999, 10)
	sample(&a, 999, 10)
	if a.Total != nil || a.Gap == "" {
		t.Fatal(a)
	}
	sample(&a, 1019, 20)
	if *a.Total != 20 {
		t.Fatal(a)
	}
	cp = Checkpoint{}
	a = Turn{}
	start(&a, "z", "start")
	sample(&a, 0, 0)
	if a.Total == nil || *a.Total != 0 {
		t.Fatal("zero is known")
	}
}

func TestReport(t *testing.T) {
	a := Turn{Start: Start{Context: Context{Phase: "plan", Initiator: "user", Source: "user_request"}}, ID: "a", Status: "completed", Counts: Counts{ptr(100), ptr(80), ptr(20), ptr(5), ptr(120)}}
	b := Turn{Start: Start{Context: Context{Phase: "development", Initiator: "automatic", Source: "development_continuation"}}, ID: "b", Status: "failed", Counts: Counts{ptr(900), ptr(180), ptr(180), ptr(20), ptr(1080)}}
	rows := []Turn{a, {ID: "unknown"}, b}
	r := Build("task", rows, Filter{Limit: 1}, 2)
	if *r.Summary.Hit != .26 || *r.Summary.Automatic != .9 || *r.Summary.Continued != .9 || r.Quality["unknown"] != 1 || r.Next != 2 || r.Turns[0].Continuations.Total != 1 || r.Lost != 2 || *r.Phase["development"].Total != 1080 || *r.Source["user_request"].Total != 120 {
		t.Fatal(r)
	}
	r = Build("task", rows, Filter{Cursor: r.Next, Phase: "plan"}, 0)
	if len(r.Turns) != 1 || r.Turns[0].ID != "a" || r.Summary.N != 3 {
		t.Fatal(r)
	}
	if Build("", nil, Filter{}, 0).Summary.Automatic != nil {
		t.Fatal("unknown ratio")
	}
}

type broken struct {
	Store
	attempts int
}

func (b *broken) SaveUsage(context.Context, Event) error { b.attempts++; return errors.New("offline") }

func TestBoundedQueue(t *testing.T) {
	b := &broken{}
	done := make(chan bool, 1)
	q := &Queue{events: make(chan Event, 1), store: b, notify: func(string) { done <- true }}
	q.Submit(Event{})
	q.Submit(Event{})
	if q.Lost() != 1 {
		t.Fatal("overflow")
	}
	close(q.events)
	go q.run()
	select {
	case <-done:
		if b.attempts != 3 || q.Lost() != 2 {
			t.Fatal(b.attempts, q.Lost())
		}
	case <-time.After(time.Second):
		t.Fatal("retry bound")
	}
}

func TestEqualTotalChangedFields(t *testing.T) {
	var cp Checkpoint
	var turn Turn
	turn.Apply(&cp, Event{ID: "a", Start: &Start{Action: "start"}})
	apply := func(total, last Counts) { turn.Apply(&cp, Event{Sample: &Sample{Total: total, Last: last}}) }
	a := counts(100)
	apply(a, a)
	b := counts(100)
	b.Cached = ptr(15)
	apply(b, b)
	apply(b, b)
	if *turn.Cached != 15 || *turn.Total != 100 || *turn.Input != 100 || turn.Gap != "" {
		t.Fatalf("cache=%v gap=%q", *turn.Cached, turn.Gap)
	}
	b.Cached = ptr(14)
	b.Reasoning = ptr(2)
	apply(b, b)
	if *turn.Cached != 15 || *turn.Reasoning != 2 || turn.Gap == "" {
		t.Fatal("regression leaked or masked valid change")
	}
}

func TestPartialCounterRecovery(t *testing.T) {
	for _, action := range []string{"start", "resume"} {
		var cp Checkpoint
		var turn Turn
		turn.Apply(&cp, Event{ID: "a", Start: &Start{Action: action}})
		a := counts(100)
		a.Cached = nil
		last := counts(100)
		last.Input = nil
		turn.Apply(&cp, Event{Sample: &Sample{Total: a, Last: last}})
		b := counts(100)
		b.Cached = ptr(20)
		for range 2 {
			turn.Apply(&cp, Event{Sample: &Sample{Total: b, Last: b}})
		}
		if action == "resume" {
			if turn.Input != nil || turn.Cached != nil || turn.Total != nil {
				t.Fatal("historical usage attributed to resumed turn")
			}
		} else if turn.Input == nil || *turn.Input != 100 || turn.Cached == nil || *turn.Cached != 20 || *turn.Total != 100 {
			t.Fatal("missing fields not recovered")
		}
	}
}
func TestGapsRotate(t *testing.T) {
	q := &Queue{}
	for i := range 600 {
		q.drop(Event{Thread: "th", ID: strconv.Itoa(i)})
	}
	if len(q.gaps) > 512 || !q.hasGap("th", "599") || !q.hasGap("th", "0") || q.Lost() != 600 {
		t.Fatalf("entries=%d newest=%t oldest=%t", len(q.gaps), q.hasGap("th", "599"), q.hasGap("th", "0"))
	}
}

func TestMissingCountersDoNotCrossTurns(t *testing.T) {
	var cp Checkpoint
	var a, b Turn
	a.Apply(&cp, Event{ID: "a", Start: &Start{Action: "start"}})
	first := counts(90)
	first.Cached = nil
	a.Apply(&cp, Event{Sample: &Sample{Total: first, Last: first}})
	b.Apply(&cp, Event{ID: "b", Start: &Start{Action: "reuse"}})
	total, last := counts(100), counts(10)
	total.Cached, last.Cached = ptr(8), ptr(8)
	b.Apply(&cp, Event{Sample: &Sample{Total: total, Last: last}})
	if b.Cached != nil || b.Total == nil || *b.Total != 10 {
		t.Fatalf("unverified cache crossed turns: %+v", b)
	}
}

func TestMissingTotalSupplement(t *testing.T) {
	var cp Checkpoint
	var turn Turn
	turn.Apply(&cp, Event{ID: "a", Start: &Start{Action: "start"}})
	a := counts(80)
	a.Total = nil
	turn.Apply(&cp, Event{Sample: &Sample{Total: a, Last: a}})
	b := counts(80)
	turn.Apply(&cp, Event{Sample: &Sample{Total: b, Last: b}})
	if turn.Total == nil || *turn.Total != 80 || *turn.Input != 80 {
		t.Fatal(turn)
	}
}

type queueWriter struct {
	Store
	save func(context.Context, Event) error
}

func (w queueWriter) SaveUsage(ctx context.Context, e Event) error { return w.save(ctx, e) }

func TestGapAcknowledgement(t *testing.T) {
	q := &Queue{events: make(chan Event, 2), notify: func(string) {}}
	e := Event{Thread: "th", ID: "a"}
	q.drop(e)
	q.store = queueWriter{save: func(_ context.Context, got Event) error {
		if got.Gap != "dropped" {
			t.Fatal(got)
		}
		if got.ID == "a" {
			q.drop(e)
		}
		return nil
	}}
	q.Submit(e)
	e2 := Event{Thread: "th", ID: "b"}
	q.drop(e2)
	q.Submit(e2)
	close(q.events)
	q.run()
	if !q.hasGap("th", "a") || q.hasGap("th", "b") || q.Lost() != 3 {
		t.Fatal("lost a concurrent drop or retained an acknowledged gap")
	}
}
func TestQueueOutageAndRecovery(t *testing.T) {
	calls := map[string]int{}
	q := &Queue{events: make(chan Event, 5), notify: func(string) {}}
	q.store = queueWriter{save: func(ctx context.Context, e Event) error {
		calls[e.ID]++
		deadline, _ := ctx.Deadline()
		if e.ID == "c" && time.Until(deadline) > 150*time.Millisecond {
			t.Fatal("probe retained full timeout")
		}
		if e.ID == "d" || e.ID == "e" && calls[e.ID] > 1 {
			return nil
		}
		return errors.New("offline")
	}}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		q.Submit(Event{ID: id})
	}
	close(q.events)
	q.run()
	if calls["a"] != 3 || calls["b"] != 3 || calls["c"] != 1 || calls["d"] != 1 || calls["e"] != 2 || q.Lost() != 3 {
		t.Fatal(calls, q.Lost())
	}
}
