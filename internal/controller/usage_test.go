package controller_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"workflow-automation/internal/controller"
	"workflow-automation/internal/data"
	d "workflow-automation/internal/diagnostics"
	"workflow-automation/internal/domain"
	"workflow-automation/internal/route"
	"workflow-automation/internal/service"
)

type diagnosticStore struct {
	data.WorkflowStore
	d.Store
}

func (diagnosticStore) GetTask(_ context.Context, id string) (domain.Task, error) {
	return domain.Task{ID: id}, nil
}

func (diagnosticStore) ReadUsage(_ context.Context, id string) ([]d.Turn, error) {
	n := int64(99)
	return []d.Turn{{ID: "a", Thread: "first", Status: "completed", Start: d.Start{Context: d.Context{Task: id, Phase: "plan"}}, Counts: d.Counts{Total: &n}}, {ID: "b", Thread: "next", Status: "interrupted", Start: d.Start{Context: d.Context{Task: id, Phase: "development"}}}}, nil
}

func TestTaskUsageAPI(t *testing.T) {
	h := route.New(controller.NewWorkflow(service.New(diagnosticStore{})))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/tasks/usage?taskId=test&phase=development", nil))
	var response struct{ Data d.Report }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	r := response.Data
	if w.Code != 200 || r.Task != "test" || len(r.Turns) != 1 || r.Turns[0].ID != "b" || r.Summary.N != 2 || *r.Summary.Total != 99 || r.Quality["unknown"] != 1 || r.Quality["partial"] != 1 {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/tasks/usage", nil))
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}
