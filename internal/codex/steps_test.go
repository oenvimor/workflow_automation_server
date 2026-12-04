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

func TestExecutionStepDetails(t *testing.T) {
	shell, ok := stepFromItem(json.RawMessage(`{"id":"shell","type":"commandExecution","command":"printf hello","aggregatedOutput":"hello\n","exitCode":0}`), true)
	if !ok || shell.Command != "printf hello" || shell.Output != "hello\n" || shell.ExitCode == nil || *shell.ExitCode != 0 {
		t.Fatalf("missing shell details: %+v", shell)
	}

	mcp, ok := stepFromItem(json.RawMessage(`{"id":"mcp","type":"mcpToolCall","server":"talkin_mysql","tool":"query_database","arguments":{"sql":"SELECT 1"},"result":{"structuredContent":{"id":2049098675560648717}},"error":{"message":"timeout"},"status":"failed"}`), true)
	if !ok || mcp.Arguments != `{"sql":"SELECT 1"}` || !strings.Contains(mcp.Output, "2049098675560648717") || mcp.Error != `{"message":"timeout"}` || mcp.Status != "failed" {
		t.Fatalf("missing MCP details: %+v", mcp)
	}

	dynamic, ok := stepFromItem(json.RawMessage(`{"id":"dynamic","type":"dynamicToolCall","namespace":"tools","tool":"exec","arguments":{"cmd":"pwd"},"contentItems":[{"type":"inputText","text":"/tmp"}],"success":true}`), true)
	if !ok || dynamic.Label != "调用工具：tools/exec" || !strings.Contains(dynamic.Output, "/tmp") {
		t.Fatalf("missing dynamic tool details: %+v", dynamic)
	}
}

func TestCommandReadPaths(t *testing.T) {
	for _, tc := range []struct {
		actions string
		want    string
	}{
		{`[{"type":"read","path":"/tmp/main.go"},{"type":"read","name":"go.mod"}]`, "/tmp/main.go,go.mod"},
		{`[{"type":"read","path":"main.go"},{"type":"unknown"}]`, ""},
		{`[{"type":"search","path":"main.go"}]`, ""},
	} {
		raw := json.RawMessage(`{"id":"read","type":"commandExecution","command":"cat main.go","commandActions":` + tc.actions + `}`)
		step, ok := stepFromItem(raw, true)
		if !ok || strings.Join(step.ReadPaths, ",") != tc.want || step.Command != "cat main.go" {
			t.Fatalf("unexpected read step for %s: %+v, %v", tc.actions, step, ok)
		}
	}
}
