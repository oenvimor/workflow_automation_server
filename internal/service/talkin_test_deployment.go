package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"workflow-automation/internal/domain"
)

var testServiceName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var releaseCommitSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)

func (w *Workflow) talkinTestServices(ctx context.Context, task domain.Task, args []string) ([]string, error) {
	if len(args) > 0 && (len(args) != 1 || args[0] != "system-tag-backfill") {
		return nil, errors.New("Talkin 测试环境仅支持无参数部署，或部署后单独运行 system-tag-backfill")
	}
	services := make(map[string]bool)
	for _, service := range releaseValue[[]string](task.Result["deploymentRepairServices"]) {
		if testServiceName.MatchString(service) {
			services[service] = true
		}
	}
	for _, repo := range releaseValue[[]releaseRepository](task.Result["releaseGitRepositories"]) {
		if repo.Skipped {
			continue
		}
		root, err := w.resolveGitRepository(ctx, task.ID, repo.Path)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(root)
		if !repo.Done || (name != "talkin_buddy" && name != "talkingo") ||
			!releaseCommitSHA.MatchString(repo.Target) || !releaseCommitSHA.MatchString(repo.Merged) {
			return nil, errors.New("无法从已完成的 Git 发布记录确定 Talkin 测试部署范围")
		}
		files, err := git(ctx, root, "diff", "--name-only", "-z", "--no-renames", repo.Target, repo.Merged, "--")
		if err != nil {
			return nil, errors.New("无法读取已合入 dev 的文件清单")
		}
		if files == "" {
			continue
		}
		if name == "talkin_buddy" {
			services["buddy"] = true
			continue
		}
		changedFiles := splitGitPaths(files)
		directServices := make(map[string]bool)
		for _, file := range changedFiles {
			if service := talkingoServicePath(file); service != "" {
				directServices[service] = true
			}
		}
		for _, file := range changedFiles {
			// The root Makefile supports building the services selected from
			// direct changes. A Makefile-only release still has no service scope.
			if file == "Makefile" && len(directServices) > 0 {
				continue
			}
			service := talkingoServicePath(file)
			if service == "" {
				owner := talkingoProtoOwner(file)
				if !directServices[owner] {
					return nil, fmt.Errorf("Talkingo 发布包含无法归属到本次改动服务的共享路径：%s", file)
				}
				service = owner
			}
			if !testServiceName.MatchString(service) {
				return nil, errors.New("无法识别 Talkingo 测试服务名")
			}
			if services[service] {
				continue
			}
			if _, err := git(ctx, root, "cat-file", "-e", repo.Merged+":build/image/"+service+"/Dockerfile"); err != nil {
				return nil, fmt.Errorf("找不到测试服务 %s 的构建定义", service)
			}
			services[service] = true
		}
	}
	if len(services) == 0 {
		return nil, errors.New("未找到本次需要部署的 Talkin 测试服务")
	}
	if len(args) > 0 && !services["user"] {
		return nil, errors.New("system-tag-backfill 要求本次发布包含 user")
	}
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func talkingoServicePath(file string) string {
	parts := strings.Split(filepath.ToSlash(file), "/")
	switch {
	case len(parts) >= 3 && parts[0] == "app":
		return parts[1]
	case len(parts) >= 4 && parts[0] == "build" && parts[1] == "image":
		return parts[2]
	default:
		return ""
	}
}

func talkingoProtoOwner(file string) string {
	parts := strings.Split(filepath.ToSlash(file), "/")
	switch {
	case len(parts) == 4 && parts[0] == "proto" && parts[1] == "defs" && strings.HasSuffix(parts[3], ".proto"):
		return parts[2]
	case len(parts) == 5 && parts[0] == "proto" && parts[1] == "gen" && parts[2] == "proto" && strings.HasSuffix(parts[4], ".pb.go"):
		return parts[3]
	default:
		return ""
	}
}

func jsonSSHCommand(host, remote string) (string, error) {
	argv, err := json.Marshal([]string{
		"ssh", "-n", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3", "--", host, remote,
	})
	return string(argv), err
}

const launchTalkinBackfill = `log=$(mktemp "${TMPDIR:-/tmp}/talkin-system-tag-backfill.XXXXXX") || exit 1; ` +
	`nohup "$HOME"/build --run user -- system-tag-backfill </dev/null >"$log" 2>&1 & ` +
	`printf 'system-tag-backfill 已交给远端后台，日志：%s\n' "$log"`

func completedTalkinRolloutWithLegacyBackfillFailure(task domain.Task, steps []map[string]any) bool {
	if task.Result["talkinTestRolloutComplete"] != true || len(steps) != 3 ||
		(steps[0]["status"] != "success" && steps[0]["status"] != "skipped") || steps[1]["status"] != "success" {
		return false
	}
	step := steps[2]
	output, _ := step["output"].(string)
	return step["id"] == "deploy" && step["status"] == "failed" &&
		step["error"] == "常驻服务已部署，system-tag-backfill 未确认成功，请核对远端运行结果后重试" &&
		strings.Contains(output, "钉钉通知发送成功")
}

func (w *Workflow) deployTalkinTest(task domain.Task, result, step map[string]any, host string) error {
	ctx := context.Background()
	args := releaseValue[[]string](result["deploymentArgs"])
	services, err := w.talkinTestServices(ctx, task, args)
	if err != nil {
		return err
	}
	// Service names and the supported subcommand are validated before building the remote command.
	ssh := func(remote, display string) error {
		command, err := jsonSSHCommand(host, `printf '%s\n' 'SSH 已连接到 Talkin 测试服务器'; `+remote)
		if err != nil {
			return err
		}
		return w.runLoggedDeploymentCommand(ctx, task.ID, result, step, task.RepositoryPath, command, formatDeploymentCommand([]string{"ssh", "--", host, display}))
	}
	if result["talkinTestRolloutComplete"] != true {
		setReleaseActivity(step, "SSH 连接测试服务器，部署："+strings.Join(services, "、"))
		if err := w.updateReleaseResult(task.ID, result); err != nil {
			return err
		}
		remote := `exec "$HOME"/build ` + strings.Join(services, " ")
		if err := ssh(mirrorDeploymentAnalysis+remote, remote); err != nil {
			return errors.New("测试环境构建、部署或 rollout 检查失败")
		}
		result["talkinTestRolloutComplete"] = true
	}
	if len(args) > 0 {
		setReleaseActivity(step, "将 system-tag-backfill 交给远端后台")
		if err := w.updateReleaseResult(task.ID, result); err != nil {
			return err
		}
		if err := ssh(launchTalkinBackfill, launchTalkinBackfill); err != nil {
			note := "常驻服务已部署，未确认 system-tag-backfill 已交给远端后台，请人工核对"
			step["oneOffNotice"] = note
			appendDeploymentMilestone(step, note)
		}
	}
	step["activity"] = "构建与部署完成"
	return nil
}
