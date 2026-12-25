package controller

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAssistantHistoryTaskScope(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	dir, err := assistantHistoryDir()
	if err != nil {
		t.Fatal(err)
	}
	var other string
	for _, task := range []string{"one", "", "two"} {
		other = uuid.NewString()
		if err := saveAssistantHistory(dir, assistantHistory{ID: other, TaskID: task, Title: "title-" + task, Cwd: root}); err != nil {
			t.Fatal(err)
		}
	}
	c := &Workflow{}
	list := httptest.NewRecorder()
	c.AssistantHistory(list, httptest.NewRequest("GET", "/?taskId=one", nil))
	if body := list.Body.String(); list.Code != 200 || !strings.Contains(body, "title-one") || strings.Count(body, "title-") != 1 {
		t.Fatal(body)
	}
	detail := httptest.NewRecorder()
	c.AssistantHistory(detail, httptest.NewRequest("GET", "/?taskId=one&session="+other, nil))
	if detail.Code != 404 {
		t.Fatal(detail.Code)
	}
}
