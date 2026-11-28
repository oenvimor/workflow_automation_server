package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkbenchApprovalResponses(t *testing.T) {
	tests := []struct {
		name, method, params, answer, result string
	}{
		{"query allowed", mcpElicitation, `{"threadId":"test","mode":"form","serverName":"talkin_mysql","message":"Run SELECT 1?","requestedSchema":{"type":"object","properties":{}}}`, allowOnce, `{"_meta":null,"action":"accept","content":{}}`},
		{"query declined", mcpElicitation, `{"threadId":"test","mode":"form","serverName":"talkin_mysql","requestedSchema":{"type":"object","properties":{}}}`, decline, `{"_meta":null,"action":"decline","content":null}`},
		{"external command", commandApproval, `{"threadId":"test","command":"write migration"}`, allowOnce, `{"decision":"accept"}`},
		{"file change", fileApproval, `{"threadId":"test","grantRoot":"/migration"}`, decline, `{"decision":"decline"}`},
		{"permission grant", permissionsApproval, `{"threadId":"test","permissions":{"fileSystem":{"write":["/migration"]}}}`, allowOnce, `{"permissions":{"fileSystem":{"write":["/migration"]}},"scope":"turn"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var shown UserInputRequest
			var reply string
			p := &process{
				done:             make(chan struct{}),
				pendingUserInput: map[string]response{},
				callbacks:        Callbacks{OnUserInput: func(request UserInputRequest) { shown = request }},
				input: turnRequestWriter(func(body []byte) (int, error) {
					reply = string(body)
					return len(body), nil
				}),
			}
			registry.Lock()
			registry.threads["test"] = p
			registry.Unlock()
			t.Cleanup(func() {
				registry.Lock()
				delete(registry.threads, "test")
				registry.Unlock()
			})
			p.handleServerRequest(response{ID: json.RawMessage("42"), Method: tt.method, Params: json.RawMessage(tt.params)})
			if shown.RequestID != "42" || shown.Kind != "approval" || len(shown.Questions) != 1 || reply != "" {
				t.Fatalf("expected approval before response, got %+v and %s", shown, reply)
			}
			if err := AnswerUserInput("test", shown.RequestID, map[string][]string{"decision": {tt.answer}}); err != nil {
				t.Fatal(err)
			}
			if want := "{\"id\":42,\"jsonrpc\":\"2.0\",\"result\":" + tt.result + "}\n"; reply != want {
				t.Fatalf("got %s, want %s", reply, want)
			}
		})
	}
}

func TestReadOnlyMySQLApprovalRequiresExactMetadata(t *testing.T) {
	const base = `{"threadId":"thread","turnId":"turn","mode":"form","serverName":"talkin_mysql","_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":"query_database","tool_params":{"read_only":true}}}`
	for _, tt := range []struct {
		params string
		want   bool
	}{
		{base, true},
		{strings.Replace(base, "true", "false", 1), false},
		{strings.Replace(base, `"read_only":true`, `"limit":1`, 1), false},
		{strings.Replace(base, "talkin_mysql", "another_server", 1), false},
		{strings.Replace(base, "query_database", "list_tables", 1), false},
	} {
		if got := isReadOnlyMySQLApproval(response{Method: mcpElicitation, Params: json.RawMessage(tt.params)}); got != tt.want {
			t.Errorf("got %t, want %t for %s", got, tt.want, tt.params)
		}
	}
}
