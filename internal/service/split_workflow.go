package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
)

const splitKey = "splitWorkflow"

type splitItem struct {
	Title          string         `json:"title"`
	TargetBehavior string         `json:"targetBehavior,omitempty"`
	Analysis       string         `json:"analysis,omitempty"`
	Steps          []string       `json:"steps,omitempty"`
	Risks          []string       `json:"risks,omitempty"`
	Scope          string         `json:"scope"`
	Acceptance     string         `json:"acceptance"`
	SplitReason    string         `json:"splitReason,omitempty"`
	Review         map[string]any `json:"review,omitempty"`
}

type splitWorkflow struct {
	GlobalAnalysis string      `json:"globalAnalysis,omitempty"`
	State          string      `json:"state"`
	Current        int         `json:"current"`
	Items          []splitItem `json:"items"`
	Repositories   []string    `json:"repositories,omitempty"`
}

func taskSplit(task domain.Task) splitWorkflow {
	return releaseValue[splitWorkflow](task.Result[splitKey])
}

func draftingSplit(task domain.Task) bool {
	state := taskSplit(task).State
	return state == "planning" || state == "review"
}

func splitScope(task domain.Task) string {
	split := taskSplit(task)
	if split.State != "executing" || split.Current < 0 || split.Current >= len(split.Items) {
		return ""
	}
	item := split.Items[split.Current]
	var scope strings.Builder
	fmt.Fprintf(&scope, "当前子需求 %d/%d：%s\n范围：%s\n验收：%s\n",
		split.Current+1, len(split.Items), item.Title, item.Scope, item.Acceptance)
	if item.Analysis != "" {
		fmt.Fprintf(&scope, "原实现：%s\n", item.Analysis)
	}
	if item.TargetBehavior != "" {
		fmt.Fprintf(&scope, "需求实现：%s\n", item.TargetBehavior)
	}
	if item.SplitReason != "" {
		fmt.Fprintf(&scope, "拆分原因：%s\n", item.SplitReason)
	}
	for _, step := range item.Steps {
		fmt.Fprintf(&scope, "如何实现：%s\n", step)
	}
	for _, risk := range item.Risks {
		fmt.Fprintf(&scope, "风险与边界：%s\n", risk)
	}
	scope.WriteString("先检查前序交付，保留其改动。本轮只处理当前子需求，不开发后续子需求，也不发布。\n")
	return scope.String()
}

func taskPlanPrompt(task domain.Task, request string) string {
	if draftingSplit(task) {
		request = `当前是总需求拆分，保持只读。先检查仓库的真实入口、服务逻辑和数据存储，再写独立的全局分析，最后按实施顺序拆成可单独开发与验收的子需求并明确总数。
全局分析使用 Markdown。先用一段话概括旧行为到目标行为的变化和推荐方案，再写：
## 之前怎么做
结合代码证据说明旧接口、关键校验、状态流转和存储；区分已有客户端入口限制与服务端实际行为，并标出未核实的事实。
## 现在需要怎么做
列出新版各阶段的目标行为、状态变化和异常结果；需要对比多阶段时可使用表格。
## 参考旧接口，建议怎么实现
明确是否新增接口，并说明原因。若新增，说明参考哪个旧接口、哪些校验与底层逻辑可复用，以及如何兼容旧客户端；若沿用旧接口，写清在旧入口如何修改、如何维持原有契约。交代数据库表、字段或其他状态存储是否变化，适用时说明权限、幂等和并发处理。最后概括拆分顺序。
按原文将这份全局分析单独写入 plan_ready 事件的 "globalAnalysis" 字符串，不要混入逐项清单。每项子需求写清以下内容：
- 原实现：说明当前行为、调用链和缺口，引用已确认的代码入口；全新能力说明现有系统缺少什么。
- 需求实现：明确本项交付后的目标行为，包括关键输入、输出、状态变化和异常结果。
- 拆分原因：逐项解释为什么要把这一块单列，说明它与相邻子需求的边界，以及独立开发或验收能带来什么具体好处。结合实际模块和改动，避免每项复用同一套泛泛理由。
- 影响范围：列出涉及的后端模块、接口或数据，并明确哪些逻辑留给其他子需求。
- 如何实现：逐项明确是否新增接口、是否新增数据库表、是否新增数据库字段，每类都写明是或否。若新增，写清接口方法与路径、表名及用途、字段所属表与名称及用途；若复用或修改已有接口或表，说明复用或修改的位置。再简述串联和验证步骤。
- 风险与验收：给出实际适用的边界、兼容性或回归风险，并写明场景、预期结果和可验证的判定条件。避免笼统写“测试通过”。
不要修改代码。用户要求调整时，重新提交完整清单。可见回复和结构化清单应提供同样的具体信息。最后的 plan_ready 事件包含 "splitItems":[{"title":"标题","analysis":"原实现及缺口","targetBehavior":"交付后的目标行为","splitReason":"为什么这部分应单独拆分","scope":"影响范围与排除范围","steps":["新增接口：是或否，若是写明方法、路径与用途","新增数据库表：是或否，若是写明表名与用途","新增数据库字段：是或否，若是写明所属表、字段名与用途","串联与验证步骤"],"risks":["实际风险与处理方式"],"acceptance":"具体场景及预期"}]（2 至 20 项），以及总需求会修改的所有 Git 仓库目录 "repositories"。等待用户审核拆分。` + "\n\n" + request
	} else {
		split := taskSplit(task)
		request = splitScope(task) + request
		if split.State == "executing" {
			request += `\n\n本轮是子需求方案审核或修改后的重新提交。最后的 plan_ready 事件必须包含 splitItems 数组，且恰好一项，即当前子需求的完整最新记录。根据本次方案同步 title、analysis、targetBehavior、splitReason、scope、steps、risks、acceptance；未变化的字段沿用原值。不得改写其他子需求、全局分析或已批准仓库范围。格式："splitItems":[{"title":"...","analysis":"...","targetBehavior":"...","splitReason":"...","scope":"...","steps":["..."],"risks":["..."],"acceptance":"..."}]`
		}
	}
	return workflowPrompt("plan", request)
}

func revisedSplitItem(split splitWorkflow, proposed []splitItem) (splitWorkflow, error) {
	if split.State != "executing" || split.Current < 0 || split.Current >= len(split.Items) {
		return split, errors.New("当前没有可更新的审核中子需求")
	}
	if len(proposed) != 1 {
		return split, errors.New("子需求方案更新必须且只能提供当前子需求的完整记录")
	}
	item := proposed[0]
	item.Title = strings.TrimSpace(item.Title)
	item.Analysis = strings.TrimSpace(item.Analysis)
	item.TargetBehavior = strings.TrimSpace(item.TargetBehavior)
	item.SplitReason = strings.TrimSpace(item.SplitReason)
	item.Scope = strings.TrimSpace(item.Scope)
	item.Acceptance = strings.TrimSpace(item.Acceptance)
	for i, step := range item.Steps {
		item.Steps[i] = strings.TrimSpace(step)
	}
	for i, risk := range item.Risks {
		item.Risks[i] = strings.TrimSpace(risk)
	}
	steps := item.Steps[:0]
	for _, step := range item.Steps {
		if step != "" {
			steps = append(steps, step)
		}
	}
	item.Steps = steps
	risks := item.Risks[:0]
	for _, risk := range item.Risks {
		if risk != "" {
			risks = append(risks, risk)
		}
	}
	item.Risks = risks
	if item.Title == "" || item.Analysis == "" || item.TargetBehavior == "" || item.SplitReason == "" || item.Scope == "" || item.Acceptance == "" || len(item.Steps) == 0 {
		return split, errors.New("更新后的子需求必须完整写明标题、原实现、目标行为、拆分原因、范围、实现步骤和验收标准")
	}
	for i, other := range split.Items {
		if i != split.Current && strings.EqualFold(strings.TrimSpace(other.Title), item.Title) {
			return split, errors.New("子需求标题不能与其他子需求重复")
		}
	}
	item.Review = nil
	split.Items = append([]splitItem(nil), split.Items...)
	split.Items[split.Current] = item
	return split, nil
}

func validateSplitProposal(event workflowEvent) ([]splitItem, error) {
	if strings.TrimSpace(event.GlobalAnalysis) == "" {
		return nil, errors.New("拆分方案需要提供全局需求分析，说明旧实现、目标行为和接口实现建议")
	}
	if len(event.SplitItems) < 2 || len(event.SplitItems) > 20 {
		return nil, errors.New("拆分清单需要包含 2 到 20 个可独立验收的子需求")
	}
	items := make([]splitItem, 0, len(event.SplitItems))
	titles := make(map[string]bool, len(event.SplitItems))
	for _, item := range event.SplitItems {
		item.Title, item.Scope, item.Acceptance = strings.TrimSpace(item.Title), strings.TrimSpace(item.Scope), strings.TrimSpace(item.Acceptance)
		item.SplitReason = strings.TrimSpace(item.SplitReason)
		item.Analysis = strings.TrimSpace(item.Analysis)
		item.TargetBehavior = strings.TrimSpace(item.TargetBehavior)
		var steps []string
		for _, step := range item.Steps {
			if step = strings.TrimSpace(step); step != "" {
				steps = append(steps, step)
			}
		}
		item.Steps = steps
		if item.Title == "" || item.Scope == "" || item.Acceptance == "" || item.SplitReason == "" || titles[item.Title] {
			return nil, errors.New("每个子需求需要唯一的标题，并写明范围、拆分原因和验收标准")
		}
		if item.Analysis == "" || item.TargetBehavior == "" || len(item.Steps) == 0 {
			return nil, fmt.Errorf("子需求「%s」需要写明原实现、需求实现和如何实现", item.Title)
		}
		titles[item.Title] = true
		item.Review = nil
		items = append(items, item)
	}
	return items, nil
}

func (w *Workflow) prepareSplitBranch(ctx context.Context, task domain.Task, planSummary string) (map[string]string, error) {
	split := taskSplit(task)
	if split.State != "executing" {
		return w.prepareDevelopmentBranch(ctx, task, planSummary)
	}
	repos, err := w.GitRepositories(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	allowed := split.Repositories
	if len(allowed) == 0 && len(repos.List) == 1 {
		allowed = []string{repos.List[0].Path}
	}
	if len(allowed) == 0 {
		return nil, errors.New("拆分清单需要列出本次会修改的 Git 仓库")
	}
	for _, selected := range releaseValue[[]string](task.Result["planRepositories"]) {
		if !slices.Contains(allowed, selected) {
			return nil, fmt.Errorf("子需求方案中的仓库 %s 不在已批准的拆分范围内", selected)
		}
	}
	if branches := splitDevelopmentBranches(task, allowed); len(branches) > 0 {
		return branches, verifySplitBranches(ctx, repos, allowed, branches)
	}
	task.Result = copyMap(task.Result)
	task.Result["planRepositories"] = allowed
	return w.prepareDevelopmentBranch(ctx, task, planSummary)
}

func splitDevelopmentBranches(task domain.Task, allowed []string) map[string]string {
	if branches := releaseValue[map[string]string](task.Result["developmentBranches"]); len(branches) > 0 {
		return branches
	}
	branches := make(map[string]string, len(allowed))
	if branch, _ := task.Result["developmentBranch"].(string); branch != "" {
		for _, path := range allowed {
			branches[path] = branch
		}
	}
	return branches
}

func verifySplitBranches(ctx context.Context, repos GitRepositories, allowed []string, branches map[string]string) error {
	if len(branches) == 0 {
		return errors.New("拆分任务缺少已批准的开发分支")
	}
	checked := 0
	for _, repo := range repos.List {
		if !slices.Contains(allowed, repo.Path) {
			continue
		}
		checked++
		branch := branches[repo.Path]
		current, err := gitReleaseValue(ctx, repo.Root, "branch", "--show-current")
		if err != nil || branch == "" || current != branch {
			return fmt.Errorf("请将仓库 %s 切回本任务的开发分支 %s 后再确认", repo.Path, branch)
		}
	}
	if checked != len(allowed) {
		return errors.New("拆分任务的开发仓库范围已变化")
	}
	return nil
}

func (w *Workflow) approveSplitPlan(ctx context.Context, task domain.Task, approval domain.Approval, action domain.ApprovalAction, options codex.TurnOptions, run *developmentRun) error {
	split := taskSplit(task)
	if split.State != "review" || len(split.Items) < 2 {
		return errors.New("拆分清单尚未准备好")
	}
	// Validate the declared repository paths before this one-time approval is consumed.
	repos, err := w.GitRepositories(ctx, task.ID)
	if err != nil {
		return err
	}
	if len(split.Repositories) == 0 && len(repos.List) == 1 {
		split.Repositories = []string{repos.List[0].Path}
	}
	if len(split.Repositories) == 0 {
		return errors.New("请要求 Codex 补充本次需要修改的 Git 仓库")
	}
	paths := make(map[string]bool, len(repos.List))
	for _, repo := range repos.List {
		paths[repo.Path] = true
	}
	for _, path := range split.Repositories {
		if !paths[path] {
			return fmt.Errorf("拆分清单中的 Git 仓库无效或重复：%s", path)
		}
		delete(paths, path)
	}
	split.State, split.Current = "executing", 0
	result := freshSplitResult(task, split)
	result["splitPlan"] = task.Result["summary"]
	if err := w.repo.CompleteApproval(ctx, approval.ID, task.ID, "approved", action.Comment, "plan", "ready", result); err != nil {
		return err
	}
	task.Phase, task.Status, task.Result = "plan", "ready", result
	return w.startSplitItem(ctx, task, options, run)
}

func freshSplitResult(task domain.Task, split splitWorkflow) map[string]any {
	result := map[string]any{splitKey: split, "apiChange": false, "releaseSteps": initialReleaseSteps()}
	for _, key := range []string{"developmentBranch", "developmentBranches", "initialImageNames", "splitPlan"} {
		if value, ok := task.Result[key]; ok {
			result[key] = value
		}
	}
	return result
}

func advanceSplitResult(task domain.Task, result map[string]any, expected *int) (map[string]any, string, string, error) {
	split := taskSplit(task)
	if split.State != "executing" || split.Current < 0 || split.Current >= len(split.Items) ||
		expected == nil || *expected != split.Current || split.Items[split.Current].Review != nil {
		return nil, "", "", errors.New("当前子需求已变化，请刷新后再提交")
	}
	review := make(map[string]any)
	for _, key := range []string{"approvedPlan", "developmentSummary", "developmentReport", "changes", "checks", "reviewSummary", "risks", "apiChange", "sqlMigration", "sqlMigrationApplied", "releaseChanges"} {
		if value, ok := result[key]; ok {
			review[key] = value
		}
	}
	split.Items[split.Current].Review = review
	split.Current++
	if split.Current < len(split.Items) {
		return freshSplitResult(task, split), "plan", "ready", nil
	}
	split.State = "ready_to_release"
	result[splitKey] = split
	result["planRepositories"] = split.Repositories
	var changes []change
	var checks, plans []string
	result["apiChange"] = false
	for _, item := range split.Items {
		if item.Review["apiChange"] == true {
			result["apiChange"] = true
		}
		files := releaseValue[[]change](item.Review["releaseChanges"])
		if len(files) == 0 {
			files = releaseValue[[]change](item.Review["changes"])
		}
		changes = append(changes, files...)
		if plan, _ := item.Review["approvedPlan"].(string); plan != "" {
			plans = append(plans, "## "+item.Title+"\n"+plan)
		}
		checks = append(checks, releaseValue[[]string](item.Review["checks"])...)
	}
	result["changes"], result["releaseChanges"], result["checks"] = changes, changes, checks
	result["approvedPlan"] = strings.Join(plans, "\n\n")
	return result, "release", "waiting_user", nil
}

func (w *Workflow) startSplitItem(ctx context.Context, task domain.Task, options codex.TurnOptions, run *developmentRun) error {
	w.conversationStreams.publish(task.ID, ConversationUpdate{Type: "task_updated"})
	err := w.startCodexPhase(ctx, task, options, run)
	w.conversationStreams.publish(task.ID, ConversationUpdate{Type: "task_updated"})
	return err
}

func (w *Workflow) completeSplitItem(ctx context.Context, task domain.Task, result map[string]any, expected *int, options codex.TurnOptions, run *developmentRun) error {
	if err := verifySQLMigration(task.RepositoryPath, result); err != nil {
		return err
	}
	if err := w.commitSplitItem(ctx, task, result); err != nil {
		return err
	}
	result, phase, status, err := advanceSplitResult(task, copyMap(result), expected)
	if err != nil {
		return err
	}
	if err = w.repo.TransitionSplitTask(ctx, task, phase, status, result); err != nil {
		return err
	}
	message := "当前子需求已审核，开始分析下一项"
	if phase == "release" {
		message = "全部子需求已审核，等待确认统一发布"
	}
	_ = w.repo.AppendEvent(ctx, task.ID, "system", message)
	task.Phase, task.Status, task.Result = phase, status, result
	if phase == "plan" {
		return w.startSplitItem(ctx, task, options, run)
	}
	w.conversationStreams.publish(task.ID, ConversationUpdate{Type: "task_updated"})
	return nil
}

// A reviewed split item may legitimately reuse existing behavior without changing files.
// Accept an empty manifest only when every approved repository is on the task branch and clean.
func (w *Workflow) verifySplitNoChanges(ctx context.Context, task domain.Task) error {
	clean, err := w.splitRepositoriesClean(ctx, task)
	if err != nil {
		return err
	}
	if !clean {
		return errors.New("split item has unreported working-tree changes")
	}
	return nil
}

func (w *Workflow) splitRepositoriesClean(ctx context.Context, task domain.Task) (bool, error) {
	split := taskSplit(task)
	if split.State != "executing" || len(split.Repositories) == 0 {
		return false, errors.New("split task is missing its approved repository scope")
	}
	branches := splitDevelopmentBranches(task, split.Repositories)
	for _, selector := range split.Repositories {
		root, err := w.resolveGitRepository(ctx, task.ID, selector)
		if err != nil {
			return false, err
		}
		lock, _ := gitOperationLocks.LoadOrStore(root, &sync.Mutex{})
		mutex := lock.(*sync.Mutex)
		mutex.Lock()
		branch, branchErr := gitReleaseValue(ctx, root, "branch", "--show-current")
		if branchErr != nil || branch == "" || branch != branches[selector] {
			mutex.Unlock()
			return false, fmt.Errorf("repository %s is not on the approved task branch", selector)
		}
		status, statusErr := git(ctx, root, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
		mutex.Unlock()
		if statusErr != nil {
			return false, fmt.Errorf("cannot inspect repository %s before approving a no-change split item", selector)
		}
		if len(status) != 0 {
			return false, nil
		}
	}
	return true, nil
}

// Each accepted split item gets its own local commit before the next item starts.
// This intentionally does not run any of the normal release push/merge/deploy steps.
func (w *Workflow) commitSplitItem(ctx context.Context, task domain.Task, result map[string]any) error {
	task.Result = copyMap(result)
	split := taskSplit(task)
	if split.State != "executing" || split.Current < 0 || split.Current >= len(split.Items) {
		return errors.New("当前子需求状态已变化，无法提交本轮代码")
	}
	clean, err := w.splitRepositoriesClean(ctx, task)
	if err != nil {
		return err
	}
	if clean {
		result["changes"], result["releaseChanges"] = []change{}, []change{}
		return nil
	}
	if len(releaseValue[[]change](task.Result["releaseChanges"])) == 0 && len(releaseValue[[]change](task.Result["changes"])) == 0 {
		return w.verifySplitNoChanges(ctx, task)
	}
	repos, err := w.releaseRepositories(ctx, task)
	if err != nil {
		return err
	}
	branches := splitDevelopmentBranches(task, split.Repositories)
	for _, repo := range repos {
		root, err := w.resolveGitRepository(ctx, task.ID, repo.Path)
		if err != nil {
			return err
		}
		lock, _ := gitOperationLocks.LoadOrStore(root, &sync.Mutex{})
		mutex := lock.(*sync.Mutex)
		mutex.Lock()
		funcErr := func() error {
			defer mutex.Unlock()
			branch, err := gitReleaseValue(ctx, root, "branch", "--show-current")
			if err != nil || branch == "" || branch != branches[repo.Path] {
				return fmt.Errorf("仓库 %s 不在本任务的开发分支，无法提交当前子需求", repo.Path)
			}
			allowed := make(map[string]bool, len(repo.Files))
			for _, path := range repo.Files {
				allowed[path] = true
			}
			status, err := git(ctx, root, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
			if err != nil {
				return fmt.Errorf("无法读取仓库 %s 的工作区状态", repo.Path)
			}
			var selected []string
			for _, entry := range splitGitPaths(status) {
				if len(entry) < 4 || !allowed[entry[3:]] {
					continue
				}
				path := entry[3:]
				if entry[:2] == "??" {
					if _, err := git(ctx, root, "--literal-pathspecs", "add", "--", path); err != nil {
						return fmt.Errorf("无法暂存当前子需求文件 %s", path)
					}
				}
				selected = append(selected, path)
			}
			if len(selected) == 0 {
				return fmt.Errorf("仓库 %s 中没有检测到当前子需求的未提交改动", repo.Path)
			}
			scope := append([]string{"HEAD", "--"}, selected...)
			message, err := releaseCommitMessage(ctx, root, scope, task.Result)
			if err != nil {
				return err
			}
			args := append([]string{"--literal-pathspecs", "commit", "--only", "-m", message, "--"}, selected...)
			if _, err := git(ctx, root, args...); err != nil {
				return fmt.Errorf("仓库 %s 提交当前子需求失败，请检查 Git 状态和提交钩子", repo.Path)
			}
			return nil
		}()
		if funcErr != nil {
			return funcErr
		}
	}
	return nil
}

func validateSplitRelease(result map[string]any) error {
	if _, exists := result[splitKey]; !exists {
		return nil
	}
	split := releaseValue[splitWorkflow](result[splitKey])
	if split.State != "releasing" || len(split.Items) < 2 || split.Current != len(split.Items) {
		return errors.New("全部子需求审核通过后，请单独确认统一发布")
	}
	for _, item := range split.Items {
		if item.Review == nil {
			return errors.New("仍有子需求尚未审核")
		}
	}
	return nil
}

func (w *Workflow) confirmSplitRelease(ctx context.Context, id string) error {
	run := w.conversationStreams.developmentRun(id)
	run.mu.Lock()
	defer run.mu.Unlock()
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if err := w.ensureSessionAvailable(ctx, task); err != nil {
		return err
	}
	split := taskSplit(task)
	if task.Phase != "release" || task.Status != "waiting_user" || task.ArchivedAt != nil ||
		split.State != "ready_to_release" || codex.IsActive(task.CodexThreadID) {
		return errors.New("当前任务尚未准备好统一发布，或发布已经开始")
	}
	repos, err := w.GitRepositories(ctx, id)
	if err != nil {
		return err
	}
	if err := verifySplitBranches(ctx, repos, split.Repositories, splitDevelopmentBranches(task, split.Repositories)); err != nil {
		return err
	}
	split.State = "releasing"
	result := copyMap(task.Result)
	result[splitKey] = split
	return w.beginRelease(ctx, task, result)
}

func (w *Workflow) persistReleaseStart(ctx context.Context, task domain.Task, result map[string]any) error {
	if _, ok := task.Result[splitKey]; ok {
		if err := validateSplitRelease(result); err != nil {
			return err
		}
		if taskSplit(task).State == "ready_to_release" {
			return w.repo.TransitionSplitTask(ctx, task, "release", "running", result)
		}
	}
	return w.repo.SetPhaseAndResult(ctx, task.ID, "release", "running", result)
}
