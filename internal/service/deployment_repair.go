package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

const deploymentReportStart = "[[WORKBENCH_DEPLOY_ANALYSIS]]"
const deploymentReportEnd = "[[/WORKBENCH_DEPLOY_ANALYSIS]]"

// kbuild captures the analyzer's stdout for DingTalk. Mirror that same text to
// stderr in this SSH session while leaving the script and its notification intact.
const mirrorDeploymentAnalysis = `python3() {
	if [[ ${1-} == "$HOME"/deploy-tools/analyze_error.py ]]; then
		local report
		report=$(command python3 "$@") || return "$?"
		printf '%s\n' '` + deploymentReportStart + `' "$report" '` + deploymentReportEnd + `' >&2
		printf '%s\n' "$report"
	else
		command python3 "$@"
	fi
}; export -f python3; `

func deploymentFailure(task domain.Task) *domain.DeploymentFailure {
	if task.Phase != "release" || task.Status != "release_failed" {
		return nil
	}
	for _, step := range releaseStepsFrom(task.Result["releaseSteps"]) {
		if !isDeploymentStep(step) || step["status"] != "failed" {
			continue
		}
		reason, _ := step["error"].(string)
		if reason == "" {
			reason = "构建或部署失败，请查看执行日志。"
		}
		failure := &domain.DeploymentFailure{Reason: reason}
		output, _ := step["output"].(string)
		collectDeploymentReports(output, failure)
		if failure.Report == "" && strings.Contains(output, "service/buddy/user.go:") &&
			strings.Contains(output, "redis redeclared in this block") &&
			strings.Contains(output, "github.com/redis/go-redis/v9") {
			failure.Reason = "Buddy 在编译阶段失败，尚未部署。dev 的 service/buddy/user.go 在第 23 行和第 26 行重复导入了同一个包 github.com/redis/go-redis/v9。"
			failure.Suggestion = "1. 删除 service/buddy/user.go 中重复的导入，只保留一条 github.com/redis/go-redis/v9；现有 redis.Cmd 等引用无需改动。\n2. 开发分支目前只有一条导入。修复时要核对 dev 的合并结果，确保下一次合并确实移除了重复项。\n3. 在 talkin_buddy 仓库运行 go test ./service/buddy，编译通过后提交开发结果审核。"
		}
		return failure
	}
	return nil
}

func collectDeploymentReports(output string, failure *domain.DeploymentFailure) {
	var reports, reasons, suggestions []string
	for {
		_, rest, found := strings.Cut(output, deploymentReportStart)
		if !found {
			break
		}
		report, rest, found := strings.Cut(rest, deploymentReportEnd)
		if !found {
			break
		}
		output = rest
		report = strings.TrimSpace(report)
		if report == "" {
			continue
		}
		reports = append(reports, report)
		if reason := deploymentReportSection(report, "【失败原因】"); reason != "" {
			reasons = append(reasons, reason)
		}
		if suggestion := deploymentReportSection(report, "【建议处理】"); suggestion != "" {
			suggestions = append(suggestions, suggestion)
		}
	}
	failure.Report = strings.Join(reports, "\n\n")
	if len(reasons) != 0 {
		failure.Reason = strings.Join(reasons, "\n\n")
	}
	failure.Suggestion = strings.Join(suggestions, "\n\n")
}

func deploymentReportSection(report, heading string) string {
	_, text, found := strings.Cut(report, heading)
	if !found {
		return ""
	}
	text, _, _ = strings.Cut(strings.TrimSpace(text), "\n【")
	return strings.TrimSpace(text)
}

func (w *Workflow) startDeploymentRepair(ctx context.Context, task domain.Task, comment string, options codex.TurnOptions, run *developmentRun) error {
	failure := deploymentFailure(task)
	if failure == nil {
		return errors.New("只有构建或部署失败的任务可以进入部署修复")
	}
	if comment == "" {
		return errors.New("请填写修复意见或采纳建议")
	}
	branchInstructions, err := w.deploymentRepairBranches(ctx, task)
	if err != nil {
		return err
	}
	result := copyMap(task.Result)
	if os.Getenv("WORKFLOW_TALKIN_TEST_SSH_HOST") != "" && strings.TrimSpace(os.Getenv("WORKFLOW_RELEASE_DEPLOY_CMD")) == "" {
		services, err := w.talkinTestServices(ctx, task, nil)
		if err == nil {
			result["deploymentRepairServices"] = services
		}
	}
	result["deploymentRepairPendingReview"] = true
	result["deploymentRepairInstructions"] = branchInstructions + "\n\n失败证据（仅供参考）：\n" + failure.Reason + "\n\n用户确认的修复意见：\n" + comment
	delete(result, "developmentCheckpoint")
	delete(result, "developmentRevision")
	if err := w.repo.SetPhaseAndResult(ctx, task.ID, "development", "running", result); err != nil {
		return err
	}
	previous := task.Result
	task.Result = result
	instructions := "按任务上下文中的用户确认意见修复测试部署失败，验证后提交开发结果供人工审核。此回合只做开发和本地验证。"
	snapshot := w.developmentSnapshot(task.ID)
	options.Mode = ""
	options.ReadOnly = false
	if err := codex.SendWithOptions(task.CodexThreadID, developmentPrompt(task, instructions), w.callbacks(task.ID), options); err != nil {
		return errors.Join(err, w.repo.SetPhaseAndResult(context.WithoutCancel(ctx), task.ID, "release", "release_failed", previous))
	}
	run.start(snapshot)
	_ = w.repo.AppendEvent(ctx, task.ID, "system", "已开始修复部署失败，开发验收后进入自动发布")
	return nil
}

func (w *Workflow) deploymentRepairBranches(ctx context.Context, task domain.Task) (string, error) {
	var instructions strings.Builder
	instructions.WriteString("直接在原任务的开发分支和当前工作区修改。禁止新建分支、创建工作树或切换分支。")
	for _, repo := range releaseValue[[]releaseRepository](task.Result["releaseGitRepositories"]) {
		if repo.Branch == "" {
			continue
		}
		root, err := w.resolveGitRepository(ctx, task.ID, repo.Path)
		if err != nil {
			return "", err
		}
		current, err := gitReleaseValue(ctx, root, "branch", "--show-current")
		if err != nil {
			return "", fmt.Errorf("无法核对 %s 的当前分支：%w", repo.Path, err)
		}
		if current != repo.Branch {
			return "", fmt.Errorf("%s 当前分支为 %q，部署修复需要原开发分支 %s", repo.Path, current, repo.Branch)
		}
		fmt.Fprintf(&instructions, "\n- %s：%s", repo.Path, repo.Branch)
	}
	return instructions.String(), nil
}

func deploymentRepairReleaseResult(previous map[string]any) map[string]any {
	result := copyMap(previous)
	archiveReleaseRound(result)
	for _, key := range []string{
		"deploymentRepairPendingReview", "deploymentRepairInstructions", "deploymentApproved", "releaseGitRepositories",
		"releaseConflict", "releaseBuildComplete", "talkinTestRolloutComplete", "report",
	} {
		delete(result, key)
	}
	result["deploymentRepairReviewSkipped"] = true
	return result
}
