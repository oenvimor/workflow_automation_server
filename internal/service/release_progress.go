package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"workflow-automation/internal/codex"
)

type releaseProgress struct {
	ID     string `json:"id,omitempty"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

// recordReleaseAttempt keeps the last state of a stage before a retry replaces it.
func recordReleaseAttempt(result map[string]any, steps []map[string]any) {
	history := releaseValue[[]map[string]any](result["releaseAttempts"])
	for _, step := range steps {
		switch step["status"] {
		case "success", "failed", "skipped":
			record := copyMap(step)
			if isDeploymentStep(step) && result["deploymentLogID"] != nil {
				record["deploymentLogID"] = result["deploymentLogID"]
			}
			history = append(history, record)
		}
	}
	if len(history) > 0 {
		result["releaseAttempts"] = history
	}
}

type releaseRound struct {
	Steps        []map[string]any `json:"releaseSteps"`
	Attempts     any              `json:"releaseAttempts,omitempty"`
	Repositories any              `json:"releaseGitRepositories,omitempty"`
	LogID        string           `json:"deploymentLogID,omitempty"`
	Status       string           `json:"releaseStatus,omitempty"`
	FinishedAt   string           `json:"finishedAt"`
}

func archiveReleaseRound(result map[string]any) {
	report, _ := result["report"].(map[string]any)
	steps := releaseValue[[]map[string]any](result["releaseSteps"])
	if len(steps) == 0 {
		steps = releaseValue[[]map[string]any](report["releaseSteps"])
	}
	hasActivity := false
	for _, step := range steps {
		if step["status"] != "pending" {
			hasActivity = true
			break
		}
	}
	if !hasActivity {
		return
	}
	logID, _ := result["deploymentLogID"].(string)
	status, _ := result["releaseStatus"].(string)
	finishedAt, _ := report["completedAt"].(string)
	if finishedAt == "" {
		finishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	rounds := releaseValue[[]releaseRound](result["releaseRounds"])
	result["releaseRounds"] = append(rounds, releaseRound{
		Steps: steps, Attempts: result["releaseAttempts"], Repositories: result["releaseGitRepositories"],
		LogID: logID, Status: status, FinishedAt: finishedAt,
	})
	delete(result, "releaseAttempts")
	delete(result, "deploymentLogID")
	result["releaseSteps"] = initialReleaseSteps()
}

func saveReleaseProgress(step map[string]any, progress []releaseProgress) {
	if len(progress) > 40 {
		progress = progress[len(progress)-40:]
	}
	step["progress"] = progress
}

func finishReleaseActivity(step map[string]any, status string) {
	progress := releaseValue[[]releaseProgress](step["progress"])
	for i := range progress {
		if progress[i].Status == "running" {
			progress[i].Status = status
		}
	}
	saveReleaseProgress(step, progress)
}

func setReleaseActivity(step map[string]any, label string) {
	finishReleaseActivity(step, "success")
	progress := releaseValue[[]releaseProgress](step["progress"])
	step["activity"] = label
	saveReleaseProgress(step, append(progress, releaseProgress{Label: label, Status: "running"}))
}

var apifoxInvocation = regexp.MustCompile(`\bapifox\s+([a-z][a-z-]*|--[a-z-]+)(?:\s+([a-z][a-z-]*))?`)

func apifoxProgressLabel(command string) string {
	match := apifoxInvocation.FindStringSubmatch(command)
	if len(match) == 0 {
		return ""
	}
	switch match[1] + " " + match[2] {
	case "endpoint get":
		return "读取接口文档（核对现有内容或回读验证）"
	case "endpoint list", "branch list", "branch view", "project list":
		return "查询 Apifox 项目、分支或接口"
	case "endpoint update":
		return "更新已有接口文档"
	case "endpoint create":
		return "创建新接口文档"
	case "cli-schema get", "cli-schema validate":
		return "检查文档结构和写入参数"
	}
	switch match[1] {
	case "--version", "--help":
		return "检查 Apifox CLI"
	default:
		return "执行 Apifox CLI 操作"
	}
}

func (w *Workflow) apifoxReleaseCallbacks(taskID string) codex.Callbacks {
	callbacks := w.callbacks(taskID)
	publish := callbacks.OnStep
	callbacks.OnStep = func(toolStep codex.Step) {
		publish(toolStep)
		label := apifoxProgressLabel(toolStep.Command)
		if label == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		task, err := w.repo.GetTask(ctx, taskID)
		if err != nil || task.Phase != "release" {
			return
		}
		result := copyMap(task.Result)
		steps := releaseStepsFrom(result["releaseSteps"])
		if len(steps) == 0 || steps[0]["status"] != "running" {
			return
		}
		step := steps[0]
		progress := releaseValue[[]releaseProgress](step["progress"])
		status := toolStep.Status
		if status == "completed" {
			status = "success"
		}
		id := fmt.Sprint(step["startedAt"]) + "/" + toolStep.ID
		entry := releaseProgress{ID: id, Label: strings.TrimSpace(label), Status: status}
		found := false
		for i := range progress {
			if progress[i].ID == id {
				progress[i], found = entry, true
				break
			}
		}
		if !found {
			progress = append(progress, entry)
		}
		saveReleaseProgress(step, progress)
		result["releaseSteps"] = steps
		_ = w.repo.UpdateResult(ctx, taskID, result)
	}
	return callbacks
}
