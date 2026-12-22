package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"workflow-automation/internal/data/mysql"
	d "workflow-automation/internal/diagnostics"
	"workflow-automation/internal/domain"
)

// 使用隔离数据库和合成协议通知，覆盖采集、异步落库、恢复和查询。
func TestProtocolToTaskUsage(t *testing.T) {
	dsn := os.Getenv("WORKFLOW_USAGE_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated MySQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := mysql.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer mysql.Close(db)
	store := mysql.New(db)
	id := uuid.NewString()
	if err := store.CreateTask(ctx, domain.Task{ID: id, Title: "usage test", Phase: "plan", Status: "running", Result: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("delete from workflow_tasks where id=?", id)
	defer db.Exec("delete from codex_thread_usage_checkpoint where task_id=?", id)
	defer db.Exec("delete from codex_turn_usage where task_id=?", id)
	steps := []struct{ phase, who, source string }{
		{"plan", "user", "user_request"},
		{"plan", "automatic", "plan_continuation"},
		{"development", "user", "approval"},
		{"development", "automatic", "development_continuation"},
		{"development", "automatic", "development_continuation"},
		{"development", "user", "retry"},
		{"plan", "automatic", "workflow_advance"},
		{"release", "user", "approval"},
	}
	var p *process
	var q *d.Queue
	done := make(chan string, 32)
	var submitted int
	for i, step := range steps {
		if i == 0 || i == 4 {
			action := "start"
			if i > 0 {
				action = "resume"
			}
			p = &process{}
			p.usage.initialize(id, action, nil)
			q = d.NewQueue(mysql.New(db), func(task string) { done <- task })
		}
		turn := fmt.Sprint(i)
		cb := Callbacks{Usage: d.Context{Task: id, Phase: step.phase, Initiator: step.who, Source: step.source}, UsageSink: func(e d.Event) { submitted++; q.Submit(e) }}
		p.usage.prepare(cb, step.phase, "SECRET", TurnOptions{})
		p.usage.accepted(turn)
		send := func(method string, params map[string]any) {
			params["threadId"] = id
			params["turnId"] = turn
			raw, _ := json.Marshal(params)
			p.handleNotification(response{Method: method, Params: raw})
		}
		send("turn/started", map[string]any{"turn": map[string]string{"id": turn}})
		counts := func(n int) map[string]int {
			return map[string]int{"inputTokens": 90 * n, "cachedInputTokens": 45 * n, "outputTokens": 10 * n, "reasoningOutputTokens": 2 * n, "totalTokens": 100 * n}
		}
		for n := 1; n <= 2; n++ {
			sample := map[string]any{"tokenUsage": map[string]any{"total": counts(2*i + n), "last": counts(1)}}
			send("thread/tokenUsage/updated", sample)
			send("thread/tokenUsage/updated", sample)
		}
		if i == 3 {
			p.usage.steer(turn, "追加", nil, nil)
		}
		send("turn/completed", map[string]any{"turn": map[string]any{"id": turn, "status": "completed", "durationMs": 32}})
		for submitted > 0 {
			select {
			case <-done:
				submitted--
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		if q.Lost() != 0 {
			t.Fatal(q.Lost())
		}
	}
	rows, err := store.ReadUsage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	r := d.Build(id, rows, d.Filter{}, 0)
	if r.Quality["complete"] != 8 || *r.Summary.Total != 1600 || *r.Summary.Hit != .5 || *r.Summary.Automatic != .5 || r.Counts.Total != 3 || rows[3].Steer.Bytes != 6 || rows[4].Action != "resume" || *r.Phase["development"].Total != 800 {
		t.Fatalf("%+v", r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "SECRET") {
		t.Fatal("text leaked")
	}
}
