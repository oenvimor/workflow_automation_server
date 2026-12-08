package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateTaskTitleSummarizesCompleteRequest(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	script := "#!/bin/sh\ncat > title-prompt.txt\nprintf '优化部署失败后的重试流程\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_BIN", bin)
	title, err := generateTaskTitle(context.Background(), dir, "背景说明\n部署失败后可重试", "沿用原部署参数")
	if err != nil || title != "优化部署失败后的重试流程" {
		t.Fatalf("unexpected generated title %q: %v", title, err)
	}
	prompt, err := os.ReadFile(filepath.Join(dir, "title-prompt.txt"))
	if err != nil || !strings.Contains(string(prompt), "背景说明\n部署失败后可重试") ||
		!strings.Contains(string(prompt), "沿用原部署参数") {
		t.Fatalf("Codex did not receive the full input: %q, %v", prompt, err)
	}
}

func TestFallbackTaskTitleUsesRequirement(t *testing.T) {
	requirement := "| 需求 |\n| --- |\n| 修复审批后仍显示思考中 |"
	if title := fallbackTaskTitle(requirement); title != "修复审批后仍显示思考中" {
		t.Fatalf("unexpected fallback title %q", title)
	}
	if title := fallbackTaskTitle(strings.Repeat("修", 40)); len([]rune(title)) != 30 || !strings.HasSuffix(title, "…") {
		t.Fatalf("fallback title should be limited to 30 characters: %q", title)
	}
}
