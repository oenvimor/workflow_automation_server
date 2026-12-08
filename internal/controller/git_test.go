package controller_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"workflow-automation/internal/controller"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
	"workflow-automation/internal/route"
	"workflow-automation/internal/service"
)

type gitAPIStore struct {
	data.WorkflowStore
	root string
}

func (s *gitAPIStore) GetTask(_ context.Context, id string) (domain.Task, error) {
	if id != "test" {
		return domain.Task{}, fmt.Errorf("unexpected task ID %q", id)
	}
	return domain.Task{ID: id, RepositoryPath: s.root, Status: "paused"}, nil
}

func TestGitAPIMultipleRepositoriesAndDiff(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"backend", "frontend"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "init", "-b", "main", dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("init: %v %s", err, out)
		}
	}
	filename := "中文 file.txt"
	if err := os.WriteFile(filepath.Join(root, "backend", filename), []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	handler := route.New(controller.NewWorkflow(service.New(&gitAPIStore{root: root})))
	get := func(path string, wantStatus int) json.RawMessage {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != wantStatus {
			t.Fatalf("GET %s: %d %s", path, response.Code, response.Body.String())
		}
		var envelope struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	get("/api/tasks/git/repositories", http.StatusBadRequest)
	var repositories service.GitRepositories
	if err := json.Unmarshal(get("/api/tasks/git/repositories?taskId=test", 200), &repositories); err != nil {
		t.Fatal(err)
	}
	if len(repositories.List) != 2 {
		t.Fatalf("missing nested repos: %+v", repositories)
	}
	var info service.GitInfo
	json.Unmarshal(get("/api/tasks/git?taskId=test&repository=backend", 200), &info)
	if !info.Unborn || len(info.Files) != 1 {
		t.Fatalf("bad repository state: %+v", info)
	}
	var diff service.GitDiff
	json.Unmarshal(get("/api/tasks/git/diff?taskId=test&repository=backend&path="+url.QueryEscape(filename), 200), &diff)
	if diff.Content != "hello\n" {
		t.Fatalf("bad diff response: %+v", diff)
	}
	get("/api/tasks/git?taskId=test&repository=../", 409)
	get("/api/tasks/git/diff?taskId=test&repository=backend&path=.git/config", 409)
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodPost, "/api/tasks/git?taskId=test", strings.NewReader(`{"repository":"backend","operation":"create","branch":"feature/test"}`)))
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("POST must read the task ID from the body: %d %s", missing.Code, missing.Body.String())
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/tasks/git", strings.NewReader(`{"taskId":"test","repository":"backend","operation":"create","branch":"feature/test"}`)))
	if response.Code != 409 || !strings.Contains(response.Body.String(), "首次提交") {
		t.Fatalf("operation errors lost: %d %s", response.Code, response.Body.String())
	}
}
