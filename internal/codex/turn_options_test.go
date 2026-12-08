package codex

import (
	"encoding/json"
	"testing"
)

type turnRequestWriter func([]byte) (int, error)

func (w turnRequestWriter) Write(body []byte) (int, error) { return w(body) }
func (w turnRequestWriter) Close() error                   { return nil }

func TestTurnSendsReasoningEffortWithCollaborationMode(t *testing.T) {
	const threadID = "test-turn-options"
	p := &process{
		waiters: map[string]chan response{},
		done:    make(chan struct{}),
	}
	registry.Lock()
	registry.threads[threadID] = p
	registry.Unlock()
	t.Cleanup(func() {
		registry.Lock()
		delete(registry.threads, threadID)
		registry.Unlock()
	})

	var request struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params struct {
			ServiceTier    string              `json:"serviceTier"`
			Input          []map[string]string `json:"input"`
			ApprovalPolicy string              `json:"approvalPolicy"`
			SandboxPolicy  struct {
				Type string `json:"type"`
			} `json:"sandboxPolicy"`
			CollaborationMode struct {
				Mode     string            `json:"mode"`
				Settings map[string]string `json:"settings"`
			} `json:"collaborationMode"`
		} `json:"params"`
	}
	p.input = turnRequestWriter(func(body []byte) (int, error) {
		request.Params.CollaborationMode.Settings = nil
		if err := json.Unmarshal(body, &request); err != nil {
			return 0, err
		}
		p.mu.Lock()
		waiter := p.waiters[request.ID]
		delete(p.waiters, request.ID)
		p.mu.Unlock()
		if request.Params.ApprovalPolicy != "never" || request.Params.SandboxPolicy.Type != "dangerFullAccess" {
			t.Errorf("unexpected access policy: %+v", request.Params)
		}
		waiter <- response{Result: json.RawMessage(`{}`)}
		return len(body), nil
	})

	options := TurnOptions{
		ImagePaths:      []string{"/tmp/example.png"},
		Documents:       []Document{{Name: "报告.docx", Content: "实际文档正文"}},
		Model:           "gpt-6.2-sol",
		ReasoningEffort: "max",
		ServiceTier:     "priority",
	}
	if err := SendWithOptions(threadID, "Phase: plan.", Callbacks{}, options); err != nil {
		t.Fatal(err)
	}
	mode := request.Params.CollaborationMode
	if request.Method != "turn/start" || mode.Mode != "default" || mode.Settings["model"] != "gpt-6.2-sol" ||
		mode.Settings["reasoning_effort"] != "max" || request.Params.ServiceTier != "priority" {
		t.Fatalf("unexpected Plan turn parameters: %+v", request.Params)
	}
	if len(request.Params.Input) != 2 || request.Params.Input[1]["type"] != "localImage" ||
		request.Params.Input[1]["path"] != options.ImagePaths[0] {
		t.Fatalf("image was not passed to Codex: %+v", request.Params.Input)
	}

	prompt, names := splitDocuments(request.Params.Input[0]["text"])
	if prompt != "Phase: plan." || len(names) != 1 || names[0] != "报告.docx" ||
		request.Params.Input[0]["text"] != appendDocuments(prompt, options.Documents) {
		t.Fatalf("document content was not passed to Codex: %+v", request.Params.Input)
	}

	if err := Send(threadID, "Phase: development.", Callbacks{}); err != nil {
		t.Fatal(err)
	}
	mode = request.Params.CollaborationMode
	if mode.Mode != "default" || mode.Settings["reasoning_effort"] != "max" {
		t.Fatalf("follow-up turn lost its reasoning effort: %+v", mode)
	}
	if len(request.Params.Input) != 1 || request.Params.Input[0]["text"] != "Phase: development." {
		t.Fatalf("previous attachment leaked into next turn: %+v", request.Params.Input)
	}

	if err := SendWithOptions(threadID, "Phase: development.", Callbacks{}, TurnOptions{
		Model:       "gpt-6-luna",
		ServiceTier: "default",
	}); err != nil {
		t.Fatal(err)
	}
	mode = request.Params.CollaborationMode
	if _, inherited := mode.Settings["reasoning_effort"]; inherited || mode.Settings["model"] != "gpt-6-luna" ||
		request.Params.ServiceTier != "default" {
		t.Fatalf("unexpected settings after changing models: %+v", request.Params)
	}
}
