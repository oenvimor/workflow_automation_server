package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const deploymentLogLimit = 32 * 1024

func deploymentLogPath(id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", os.ErrNotExist
	}
	name := parsed.String() + ".log"
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(config, "workflow-automation", "deployment-logs", name)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if cache, err := os.UserCacheDir(); err == nil {
			legacy := filepath.Join(cache, "workflow-automation", "deployment-logs", name)
			if _, err := os.Stat(legacy); err == nil {
				return legacy, nil
			}
		}
	}
	return path, nil
}

func (w *Workflow) OpenDeploymentLog(ctx context.Context, taskID, logID string) (*os.File, error) {
	task, err := w.repo.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if logID == "" {
		return nil, os.ErrNotExist
	}
	hasAttemptLog := func(attempts any) bool {
		for _, attempt := range releaseValue[[]map[string]any](attempts) {
			if attempt["deploymentLogID"] == logID {
				return true
			}
		}
		return false
	}
	allowed := task.Result["deploymentLogID"] == logID || hasAttemptLog(task.Result["releaseAttempts"])
	if !allowed {
		for _, round := range releaseValue[[]releaseRound](task.Result["releaseRounds"]) {
			if round.LogID == logID || hasAttemptLog(round.Attempts) {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		return nil, os.ErrNotExist
	}
	path, err := deploymentLogPath(logID)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

var (
	terminalControl = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\n]*(\x07|\x1b\\)|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)
	logCredential   = regexp.MustCompile(`(?i)(["']?(?:authorization|[\w-]*(?:token|password|passwd|secret|webhook|api[_-]?key|signature)|sign)["']?\s*[:=]\s*)(?:bearer\s+)?(?:"[^"]*"|'[^']*'|[^\s&,;]+)`)
	logURLSecret    = regexp.MustCompile(`(://)[^\s/@]+:[^\s/@]+@`)
	logURLQuery     = regexp.MustCompile(`(https?://[^\s"'<>?]+)\?[^\s"'<>]+`)
	commandSecret   = regexp.MustCompile(`(?i)^--?[\w-]*(?:token|password|passwd|secret|webhook|api[_-]?key|signature|authorization)$`)
)

var buildKitProgress = regexp.MustCompile(`^\s*(#\d+)\s+\d+(?:\.\d+)?[sm]?\s+(.*)$`)

var deployMilestone = regexp.MustCompile(`========== \[([a-z0-9-]+)\] (BUILD|PUSH|DONE|ROLLOUT) ==========`)

func recordDeploymentMilestones(step map[string]any, text string) bool {
	milestones := releaseValue[[]string](step["outputMilestones"])
	previous := len(milestones)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		var label string
		switch {
		case strings.HasPrefix(line, "SSH 已连接到 "):
			label = line
		case strings.HasPrefix(line, "========== Update ") && strings.HasSuffix(line, " =========="):
			label = "同步 " + strings.TrimSuffix(strings.TrimPrefix(line, "========== Update "), " ==========") + " 的 dev 分支"
		case strings.Contains(line, "钉钉通知发送成功"):
			label = "钉钉通知发送成功"
		case strings.Contains(line, "钉钉通知发送失败"):
			label = "钉钉通知发送失败"
		case strings.Contains(line, "跳过通知"):
			label = "跳过钉钉通知"
		case strings.HasPrefix(line, "ERROR: failed to solve:"):
			label = "镜像构建失败"
		case strings.HasPrefix(line, "🤖 正在分析 "):
			label = line
		case strings.Contains(line, "deploy success") || strings.Contains(line, "rollout failed") || strings.Contains(line, "rollout restart failed"):
			label = line
		case strings.Contains(line, "system tag backfill completed"):
			label = "系统标签回填完成"
		case strings.HasPrefix(line, "system-tag-backfill 已交给远端后台"):
			label = "system-tag-backfill 已交给远端后台，结果由用户验证"
		default:
			match := deployMilestone.FindStringSubmatch(line)
			if len(match) != 0 {
				stages := map[string]string{"BUILD": "开始构建镜像", "PUSH": "开始推送镜像", "DONE": "构建与推送完成", "ROLLOUT": "开始部署并检查 rollout"}
				label = match[1] + " · " + stages[match[2]]
			}
		}
		if label != "" && len(label) < 240 && len(milestones) < 80 &&
			(len(milestones) == 0 || milestones[len(milestones)-1] != label) {
			milestones = append(milestones, label)
		}
	}
	if len(milestones) == previous {
		return false
	}
	step["outputMilestones"] = milestones
	return true
}

func appendDeploymentActivity(step map[string]any) {
	label, _ := step["activity"].(string)
	appendDeploymentMilestone(step, label)
}

func appendDeploymentMilestone(step map[string]any, label string) {
	milestones := releaseValue[[]string](step["outputMilestones"])
	if label != "" && len(milestones) < 80 && (len(milestones) == 0 || milestones[len(milestones)-1] != label) {
		step["outputMilestones"] = append(milestones, label)
	}
}

type deploymentOutput struct {
	mu             sync.Mutex
	pending        []byte
	detail         io.Writer
	step           map[string]any
	revision       uint64
	writeErr       error
	lastBuildLines map[string]string
}

func (o *deploymentOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pending = append(o.pending, p...)
	if end := bytes.LastIndexAny(o.pending, "\r\n") + 1; end > 0 {
		o.record(string(o.pending[:end]))
		o.pending = append(o.pending[:0], o.pending[end:]...)
	}
	return len(p), nil
}

func (o *deploymentOutput) snapshot(step map[string]any, revision uint64, final bool) uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	if final && len(o.pending) != 0 {
		o.record(string(o.pending))
		o.pending = nil
	}
	if o.revision != revision {
		for _, key := range []string{"output", "outputTruncated", "outputMilestones", "outputMilestoneAt", "detailLogIncomplete"} {
			if value, ok := o.step[key]; ok {
				step[key] = value
			}
		}
	}
	return o.revision
}

func redactDeploymentSecrets(text string) string {
	text = terminalControl.ReplaceAllString(text, "")
	text = logURLQuery.ReplaceAllString(text, "${1}?[已隐藏]")
	text = logURLSecret.ReplaceAllString(text, "${1}[已隐藏]@")
	text = logCredential.ReplaceAllString(text, "${1}[已隐藏]")
	return text
}

func redactDeploymentText(text string) string {
	return normalizeDeploymentLines(redactDeploymentSecrets(text))
}

func normalizeDeploymentLines(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func (o *deploymentOutput) compactBuildProgress(text string) string {
	var compact strings.Builder
	for text != "" {
		end := strings.IndexAny(text, "\r\n")
		if end < 0 {
			end = len(text)
		}
		line := text[:end]
		next := end
		if next < len(text) {
			next++
			if text[end] == '\r' && next < len(text) && text[next] == '\n' {
				next++
			}
		}
		if strings.HasPrefix(line, "$ ") || strings.HasPrefix(line, "==========") {
			clear(o.lastBuildLines)
		}
		match := buildKitProgress.FindStringSubmatch(line)
		if len(match) == 0 || o.lastBuildLines[match[1]] != match[2] {
			compact.WriteString(text[:next])
			if len(match) > 0 {
				if o.lastBuildLines == nil {
					o.lastBuildLines = make(map[string]string)
				}
				o.lastBuildLines[match[1]] = match[2]
			}
		}
		text = text[next:]
	}
	return compact.String()
}

func (o *deploymentOutput) record(text string) {
	text = o.compactBuildProgress(redactDeploymentSecrets(text))
	if text == "" {
		return
	}
	if o.detail != nil {
		if _, err := io.WriteString(o.detail, text); err != nil {
			o.writeErr = err
			o.step["detailLogIncomplete"] = true
		}
	}
	text = normalizeDeploymentLines(text)
	if recordDeploymentMilestones(o.step, text) {
		o.step["outputMilestoneAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	tail, _ := o.step["output"].(string)
	tail += text
	if len(tail) > deploymentLogLimit {
		tail = strings.ToValidUTF8(tail[len(tail)-deploymentLogLimit:], "")
		o.step["outputTruncated"] = true
	}
	o.step["output"] = tail
	o.revision++
}

func formatDeploymentCommand(argv []string) string {
	args := make([]string, 0, len(argv))
	redactNext := false
	for _, arg := range argv {
		if redactNext {
			args = append(args, "[已隐藏]")
			redactNext = false
			continue
		}
		redactNext = commandSecret.MatchString(arg)
		arg = redactDeploymentText(strings.ReplaceAll(strings.ReplaceAll(arg, "\r", "\\r"), "\n", "\\n"))
		if arg == "" || strings.ContainsAny(arg, " \t'\"\x60$;&|<>\\()") {
			arg = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
		}
		args = append(args, arg)
	}
	return strings.Join(args, " ")
}

func (w *Workflow) publishReleaseRefresh(taskID string) {
	w.conversationStreams.publish(taskID, ConversationUpdate{Type: "release_updated"})
}

func (w *Workflow) runDeploymentCommand(ctx context.Context, taskID string, result, step map[string]any, cwd, raw string, args ...string) error {
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil || len(argv) == 0 {
		return errors.New("部署命令格式无效")
	}
	return w.runLoggedDeploymentCommand(ctx, taskID, result, step, cwd, raw, formatDeploymentCommand(append(argv, args...)), args...)
}

func (w *Workflow) runLoggedDeploymentCommand(ctx context.Context, taskID string, result, step map[string]any, cwd, raw, display string, args ...string) error {
	output := &deploymentOutput{step: copyMap(step)}
	appendDeploymentActivity(output.step)
	var detailLog *os.File
	if id, _ := result["deploymentLogID"].(string); id != "" {
		path, err := deploymentLogPath(id)
		if err == nil {
			if err = os.MkdirAll(filepath.Dir(path), 0700); err == nil {
				detailLog, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			}
		}
		if err != nil {
			step["detailLogIncomplete"] = true
			return errors.New("无法创建完整部署日志，命令未启动")
		}
		output.detail = detailLog
	}
	defer func() {
		if detailLog != nil {
			_ = detailLog.Close()
		}
	}()
	done := make(chan error, 1)
	output.record("\n[" + time.Now().UTC().Format(time.RFC3339) + "] $ " + display + "\n")
	if output.writeErr != nil {
		step["detailLogIncomplete"] = true
		return errors.New("无法写入完整部署日志，命令未启动")
	}
	w.publishReleaseRefresh(taskID)
	go func() { done <- runReleaseCommandOutput(ctx, cwd, raw, output, args...) }()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	var revision uint64
	for {
		select {
		case err := <-done:
			output.snapshot(step, revision, true)
			if output.writeErr != nil {
				return errors.Join(err, errors.New("部署日志写入失败"))
			}
			return err
		case <-ticker.C:
			next := output.snapshot(step, revision, false)
			if next != revision && w.updateReleaseResult(taskID, result) == nil {
				revision = next
				w.publishReleaseRefresh(taskID)
			}
		}
	}
}
