package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workflow-automation/internal/data"
)

func TestDeploymentOutputPreservesOpeningCommandAndBurst(t *testing.T) {
	var detail bytes.Buffer
	step := map[string]any{}
	output := &deploymentOutput{detail: &detail, step: map[string]any{}}
	command := formatDeploymentCommand([]string{"ssh", "--", "testserver", `exec "$HOME"/build buddy user`})
	burst := strings.Repeat("build output\n", 180000)
	for _, chunk := range []string{"$ " + command + "\n", burst, "last output"} {
		if _, err := output.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	output.snapshot(step, 0, true)
	if want := "$ " + command + "\n" + burst + "last output"; detail.String() != want {
		t.Fatalf("detail length = %d, want %d", detail.Len(), len(want))
	}
	if step["outputTruncated"] != true || step["detailLogIncomplete"] == true {
		t.Fatalf("unexpected log retention flags: truncated=%v incomplete=%v", step["outputTruncated"], step["detailLogIncomplete"])
	}
}

type deploymentLogStore struct {
	data.WorkflowStore
	saved chan string
}

func (s deploymentLogStore) UpdateResult(_ context.Context, _ string, result map[string]any) error {
	output, _ := releaseStepsFrom(result["releaseSteps"])[0]["output"].(string)
	s.saved <- output
	return nil
}

func TestDeploymentLogsAreSavedBeforeCommandCompletes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	store := deploymentLogStore{saved: make(chan string, 4)}
	w := New(store)
	dir := t.TempDir()
	step := map[string]any{}
	result := map[string]any{"releaseSteps": []map[string]any{step}}
	done := make(chan error, 1)
	_, updates, unsubscribe := w.conversationStreams.subscribe("task")
	defer unsubscribe()
	go func() {
		done <- w.runDeploymentCommand(ctx, "task", result, step, dir,
			`["sh","-c","printf 'SSH connected\n'; printf 'webhook=https://example.invalid/robot?access_token=hidden\n' >&2; while [ ! -e continue ]; do sleep 0.1; done; printf '钉钉通知发送成功'"]`)
	}()
	select {
	case got := <-store.saved:
		if !strings.Contains(got, "SSH connected") || !strings.Contains(got, "[已隐藏]") || strings.Contains(got, "example.invalid") || strings.Contains(got, "hidden") {
			t.Fatalf("unexpected live output: %q", got)
		}
	case <-ctx.Done():
		t.Fatal("live output was not saved")
	}
	for i := 0; i < 2; i++ {
		select {
		case update := <-updates:
			if update.Type != "release_updated" {
				t.Fatalf("unexpected stream update: %+v", update)
			}
		case <-ctx.Done():
			t.Fatal("release refresh was not published")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "continue"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, _ := step["output"].(string); !strings.HasSuffix(got, "钉钉通知发送成功") {
		t.Fatalf("final notification missing from output: %q", got)
	}
}

func TestDeploymentLogCompactsRepeatedBuildProgress(t *testing.T) {
	var detail bytes.Buffer
	output := &deploymentOutput{detail: &detail, step: map[string]any{}}
	for _, chunk := range []string{
		"#10 0.1 downloading 1MB / 10MB\n",
		"#10 1.1 downloading 1MB / 10MB\n",
		"#10 2.1 downloading 2MB / 10MB\r",
		"#11 2.1 building image\n",
		"#10 DONE 3s\n",
	} {
		if _, err := output.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	got := detail.String()
	if strings.Contains(got, "#10 1.1") || !strings.Contains(got, "2MB / 10MB\r") || !strings.Contains(got, "#10 DONE") {
		t.Fatalf("incorrect terminal log: %q", got)
	}
}
