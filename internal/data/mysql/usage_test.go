package mysql

import (
	"context"
	"github.com/google/uuid"
	"os"
	"testing"
	d "workflow-automation/internal/diagnostics"
	"workflow-automation/internal/domain"
)

func TestUsageCheckpointRecovery(t *testing.T) {
	dsn := os.Getenv("WORKFLOW_REQUIREMENT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated mysql")
	}
	ctx := context.Background()
	db, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer Close(db)
	if err = Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	store := New(db)
	if err = store.CreateTask(ctx, domain.Task{ID: id, Title: "usage", Phase: "plan", Status: "running", Result: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	defer db.Where("id=?", id).Delete(&taskRecord{})
	defer db.Where("task_id=?", id).Delete(&usageRow{})
	defer db.Where("task_id=?", id).Delete(&checkpointRow{})
	save := func(e d.Event) {
		t.Helper()
		if err := store.SaveUsage(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	start := d.Start{Context: d.Context{Task: id, Phase: "plan", Source: "user_request", Initiator: "user"}, Action: "start"}
	e := d.Event{Task: id, Thread: id, ID: "a", Start: &start}
	save(e)
	save(e)
	counts := func(n int64) d.Counts { return d.Counts{Input: &n, Output: &n, Reasoning: &n, Cached: &n, Total: &n} }
	e.Start = nil
	e.Sample = &d.Sample{Total: counts(100), Last: counts(100)}
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func() { errs <- store.SaveUsage(ctx, e) }()
	}
	for i := 0; i < 6; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	store = New(db)
	save(e)
	start.Action = "resume"
	start.Initiator = "automatic"
	start.Source = "plan_continuation"
	save(d.Event{Task: id, Thread: id, ID: "b", Start: &start})
	save(e)
	e.ID = "b"
	e.Sample = &d.Sample{Total: counts(120), Last: counts(20)}
	save(e)
	save(e)
	rows, err := store.ReadUsage(ctx, id)
	if err != nil || len(rows) != 2 || rows[0].Total == nil || *rows[0].Total != 100 || rows[1].Total == nil || *rows[1].Total != 20 {
		t.Fatalf("%+v %v", rows, err)
	}
	r := d.Build(id, rows, d.Filter{}, 0)
	if *r.Summary.Total != 120 || r.Counts.Plan != 1 || r.Summary.N != 2 {
		t.Fatal(r)
	}
}
