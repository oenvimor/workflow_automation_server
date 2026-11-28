package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCommandPreviewKeepsFullCommand(t *testing.T) {
	command := "python3 - <<'PY'\n" + strings.Repeat("print('完整命令内容')\n", 200) + "PY"
	raw, err := json.Marshal(map[string]string{"id": "long-command", "type": "commandExecution", "command": command})
	if err != nil {
		t.Fatal(err)
	}
	step, ok := stepFromItem(raw, false)
	if !ok || step.Command != command {
		t.Fatal("full command was lost")
	}
	if len([]rune(step.Label)) > 86 || strings.Contains(step.Label, "\n") {
		t.Fatalf("preview is not compact: %q", step.Label)
	}
}

func TestStepFromItem(t *testing.T) {
	cases := []struct {
		name, raw, label, status string
		completed, ok            bool
	}{
		{"command start", `{"id":"c","type":"commandExecution","command":"go test ./...","status":"inProgress"}`, "执行命令：go test ./...", "running", false, true},
		{"command failure", `{"id":"c","type":"commandExecution","command":"go test ./...","status":"failed"}`, "执行命令：go test ./...", "failed", true, true},
		{"file changes", `{"id":"f","type":"fileChange","changes":[{"path":"app.go"}]}`, "修改文件：app.go", "completed", true, true},
		{"private reasoning excluded", `{"id":"r","type":"reasoning","text":"private"}`, "", "", true, false},
		{"final answer excluded", `{"id":"a","type":"agentMessage","phase":"final_answer","text":"done"}`, "", "", true, false},
		{"commentary message excluded", `{"id":"a","type":"agentMessage","phase":"commentary","text":"done"}`, "", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			step, ok := stepFromItem(json.RawMessage(tc.raw), tc.completed)
			if ok != tc.ok || ok && (step.Label != tc.label || step.Status != tc.status) {
				t.Fatalf("got %+v, %v", step, ok)
			}
		})
	}
}
