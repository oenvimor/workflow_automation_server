package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

func TestSQLMigrationConfirmationTracksCurrentFileContents(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "migration.sql")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("-- first version")
	task := &domain.Task{ID: "task", Phase: "risk_review", Status: "waiting_user", RepositoryPath: dir,
		Result: map[string]any{"sqlMigration": sqlMigration{Required: true, Files: []string{"migration.sql"}}}}
	w := New(&recoveryStore{task: task, statuses: make(map[string]string)})
	if err := verifySQLMigration(dir, task.Result); err == nil {
		t.Fatal("未确认迁移时不应允许发布")
	}
	preview, err := w.SQLMigrationPreview(ctx, task.ID)
	if err != nil || len(preview.Files) != 1 || preview.Files[0].Content != "-- first version" {
		t.Fatalf("迁移预览不正确: %#v, %v", preview, err)
	}
	prompt := sqlMigrationPrompt(preview)
	for _, part := range []string{"Phase: sql_migration.", "connection=test", "-- first version"} {
		if !strings.Contains(prompt, part) {
			t.Fatalf("迁移回合缺少 %q", part)
		}
	}
	task.Result["sqlMigrationInProgress"] = "attempt"
	task.Status = "running"
	complete := codex.TurnResult{Phase: sqlMigrationPhase, Status: "completed", Text: `WORKFLOW_EVENT: {"type":"sql_migration_complete"}`}
	w.sqlMigrationCallbacks(task.ID, "attempt", preview.Digest, codex.TurnOptions{}).OnTurnCompleted(complete)
	if task.Result["sqlMigrationApplied"] != nil || task.Status != "waiting_user" {
		t.Fatal("没有 MCP 执行证据时不应记录迁移成功")
	}
	task.Result["sqlMigrationInProgress"] = "attempt-2"
	task.Status = "running"
	callbacks := w.sqlMigrationCallbacks(task.ID, "attempt-2", preview.Digest, codex.TurnOptions{})
	step := codex.Step{ID: "write", Label: "调用工具：talkin_mysql/query_database", Status: "completed",
		Arguments: `{"connection":"test","read_only":false}`, Output: `{"content":[]}`}
	callbacks.OnStep(step)
	step.ID = "read"
	step.Arguments = `{"connection":"test","read_only":true}`
	callbacks.OnStep(step)
	callbacks.OnTurnCompleted(complete)
	if err := verifySQLMigration(dir, task.Result); err != nil {
		t.Fatal(err)
	}
	write("-- second version")
	if err := w.Approve(ctx, task.ID, domain.ApprovalAction{Action: "confirm_sql_migration", SQLMigrationDigest: preview.Digest}, codex.TurnOptions{}); err == nil {
		t.Fatal("修改后的 SQL 不应使用旧预览执行")
	}
	if err := verifySQLMigration(dir, task.Result); err == nil {
		t.Fatal("SQL 内容变化后需要再次确认")
	}
}

func TestAcceptDevelopmentWaitsForSharedSQLMigration(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	workspace := filepath.Join(parent, "workspace")
	shared := filepath.Join(parent, "版本配置变动")
	for _, dir := range []string{workspace, shared} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(shared, "banner.sql"), []byte("-- banner"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORKFLOW_SQL_MIGRATION_SHARED_DIR", shared)
	path := "../版本配置变动/banner.sql"
	task := &domain.Task{
		ID: "task", Phase: "dev_review", Status: "waiting_user", CodexThreadID: "thread", RepositoryPath: workspace,
		Result: map[string]any{"sqlMigration": sqlMigration{Required: true, Files: []string{path}}},
	}
	w := New(&recoveryStore{task: task, statuses: make(map[string]string)})
	if _, err := w.SQLMigrationPreview(ctx, task.ID); err == nil {
		t.Fatal("验收前不应开放迁移")
	}
	if err := w.Approve(ctx, task.ID, domain.ApprovalAction{Action: "accept"}, codex.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	if task.Phase != "dev_review" || task.Result["sqlMigrationPendingAcceptance"] != true {
		t.Fatal("验收后应等待迁移")
	}
	preview, err := w.SQLMigrationPreview(ctx, task.ID)
	if err != nil || len(preview.Files) != 1 || preview.Files[0].Path != path || preview.Files[0].Content != "-- banner" {
		t.Fatalf("共享 SQL 预览不正确: %#v, %v", preview, err)
	}
	if _, _, valid := migrationFileLocation(workspace, "../unapproved/banner.sql"); valid {
		t.Fatal("不应允许其他上级目录")
	}
}

func TestSQLMigrationKeepsAppliedVersionAcrossDevelopmentRevisions(t *testing.T) {
	repo := t.TempDir()
	path := filepath.Join(repo, "existing.sql")
	if err := os.WriteFile(path, []byte("-- original"), 0600); err != nil {
		t.Fatal(err)
	}
	migration := &sqlMigration{Required: true, Files: []string{"existing.sql"}}
	digest, err := sqlMigrationDigest(repo, *migration)
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]any{"sqlMigration": migration, "sqlMigrationApplied": digest}
	updateSQLMigration(result, nil, true)
	updateSQLMigration(result, migration, true)
	if err := verifySQLMigration(repo, result); err != nil {
		t.Fatalf("unchanged verified migration was invalidated: %v", err)
	}
	if err := os.WriteFile(path, []byte("-- changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifySQLMigration(repo, result); err == nil {
		t.Fatal("changed SQL must still require confirmation")
	}
	updateSQLMigration(result, &sqlMigration{Required: false}, true)
	if err := verifySQLMigration(repo, result); err != nil {
		t.Fatal(err)
	}
}
