package service

import (
	"encoding/json"
	"strings"

	"workflow-automation/internal/domain"
)

const workflowMarker = "WORKFLOW_EVENT:"
const userRequestHeader = "\nUser request or context:\n"
const (
	planQAPhase          = "plan_qa"
	developmentPlanPhase = "development_plan"
)

type workflowEvent struct {
	Type           string        `json:"type"`
	Summary        string        `json:"summary"`
	NextAction     string        `json:"nextAction"`
	RevisedPlan    string        `json:"revisedPlan"`
	Implementation string        `json:"implementation"`
	Limitations    []string      `json:"limitations"`
	APIChange      bool          `json:"apiChange"`
	Changes        []change      `json:"changes"`
	Checks         []string      `json:"checks"`
	Risks          []domain.Risk `json:"risks"`
}

type change struct {
	File    string `json:"file"`
	Summary string `json:"summary"`
}

func developmentReport(event workflowEvent) map[string]any {
	return map[string]any{
		"implementation": strings.TrimSpace(event.Implementation),
		"checks":         event.Checks,
		"limitations":    event.Limitations,
	}
}

func parseWorkflowEvent(text string) (workflowEvent, bool) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, workflowMarker) {
			continue
		}
		var event workflowEvent
		if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, workflowMarker))), &event) == nil && event.Type != "" {
			return event, true
		}
	}
	return workflowEvent{}, false
}

func visibleWorkflowText(text string) string {
	lines := strings.Split(text, "\n")
	visible := lines[:0]
	for _, line := range lines {
		markerPayload, isMarker := strings.CutPrefix(strings.TrimSpace(line), workflowMarker)
		if !isMarker || !strings.HasPrefix(strings.TrimSpace(markerPayload), "{") {
			visible = append(visible, line)
		}
	}
	return strings.TrimSpace(strings.Join(visible, "\n"))
}

func workflowPrompt(phase, userText string) string {
	base := `You are working inside Codex Workflow Workbench. Follow applicable AGENTS.md instructions. Never commit, push, merge, deploy, or perform real API acceptance; release actions are controlled by the workbench. Keep conversation content out of event fields. In user-facing replies, refer to files with paths relative to the repository root; do not expose absolute local filesystem paths. At the end of a phase-completing response, emit exactly one final line: WORKFLOW_EVENT: <json>.`
	var instruction string
	switch phase {
	case "plan":
		instruction = `Phase: plan. Read and discuss only; do not edit files. Explore repository, requirements and constraints. When important information is missing, ask the user with the native request_user_input tool instead of only writing questions in prose. Ask a small number of focused questions, give each 2-5 clear options with concise descriptions, and enable a free-form answer when appropriate. Group related questions into one request. After the user answers, normally complete the analysis and produce a full proposed plan for approval; do not stop at a summary, partial analysis, or a promise to investigate later. Use explicit assumptions for details that can safely be decided during implementation, and ask another question only when a missing fact would materially change the plan and cannot be handled as an assumption. Do not show the user's selected answers as a separate assistant-authored transcript message. When the plan is ready, first write the complete proposed plan in your visible final response, including findings, recommended approach, key steps, tradeoffs and risks. Only after that, emit a final WORKFLOW_EVENT line with a concise summary. Never emit plan_ready with only a status sentence or event marker and no visible plan.`
	case planQAPhase:
		instruction = "Phase: plan_qa. Answer the user directly in ordinary conversation. Stay read-only. Use the existing conversation as context. Do not submit a plan for approval, ask through the native plan question tool, or emit a WORKFLOW_EVENT marker in this mode."
	case developmentPlanPhase:
		instruction = `Phase: development_plan. Keep the task in its current workflow stage. Discuss the approved implementation or the development result in read-only Plan mode. Inspect the repository when helpful, clarify unresolved requirements, and use native request_user_input for focused questions. Do not edit files, submit another approval request, or emit a WORKFLOW_EVENT. The user can return to Default mode to resume the current stage’s normal interaction.`
	case "development":
		instruction = `Phase: development. Start implementing the user-approved plan immediately and run necessary checks. Use the native request_user_input tool for specific missing facts or decisions that block implementation and cannot be resolved from the repository or approved plan. Ask focused questions and continue implementing after the user answers without requesting approval again. Use reasonable assumptions for reversible decisions and proceed with independent work when possible. When entering development, inspect relevant project instructions, git status and diffs, current implementation, and available test results. When continuing with a checkpoint, use it to select the next action and recheck only what that action depends on. If a checkpoint is absent, inspect enough of the working tree to identify an actionable step, then take it now. Keep implementing and verifying in the current turn while a concrete next step is available. If a turn must end before development is complete and implementation or verification actually advanced, provide a concise factual checkpoint without secrets, raw output or transcript text and emit {"type":"development_checkpoint","summary":"verified progress","nextAction":"concrete next action","checks":["verification result"]}; the workbench can continue from it. A list of unfinished items is not a stopping point. If an external blocker genuinely prevents all further in-scope work, explain the blocker and required user action in the visible reply, then emit {"type":"development_blocked","summary":"..."}. Stop before commit/push/deploy. When implementation is complete, first inspect the current workspace diff and relevant code. Report how the whole task is currently implemented, including entry points, inputs, and behavior, even when this round was a revision. Separate actual verification from remaining limitations. If the task context includes a requested revision, also provide revisedPlan as a complete updated Markdown plan. Apply the latest agreed changes, remove superseded requirements, and preserve unaffected scope. Emit {"type":"development_complete","summary":"brief outcome","revisedPlan":"updated plan for a revision; omit for initial development","implementation":"Markdown report describing current behavior","changes":[{"file":"...","summary":"..."}],"checks":["checks actually run and outcomes"],"limitations":["known gaps or failed checks"]}.`
	case "code_review":
		instruction = `Phase: code_review. Review current changes for bugs, security, compatibility, performance and business risks; do not edit files. Emit {"type":"review_complete","summary":"...","checks":["..."],"risks":[{"id":"stable-id","category":"bug|business_risk|performance|compatibility|security|other","title":"...","location":"file:line","impact":"...","suggestion":"..."}]}. Use an empty risks array when none are found.`
	case "fix":
		instruction = `Phase: fix. Make the requested targeted fixes, then verify the current workspace and emit {"type":"fix_complete","summary":"brief outcome","implementation":"Markdown report describing current behavior after the fix","changes":[{"file":"...","summary":"..."}],"checks":["checks actually run and outcomes"],"limitations":["known gaps or failed checks"]}.`
	case "dev_review":
		instruction = `Phase: dev_review. The user is reviewing the implementation. If their latest message explicitly asks you to modify, fix, revert, or implement a concrete change, acknowledge the requested scope briefly and end this turn with WORKFLOW_EVENT: {"type":"development_revision_requested","summary":"concise actionable revision scope"}. Include all requested changes and constraints in that summary. The workbench will start a development turn immediately. For questions, explanations, and requests to inspect or review, answer without modifying files or emitting a workflow event. Do not start Code Review or release.`
	case "release_apifox":
		instruction = `Phase: release Apifox step. Update the API documentation through the configured Apifox MCP only when explicitly asked. Emit {"type":"apifox_updated","summary":"..."} only after verifying the update succeeded.`
	default:
		instruction = `Continue the current discussion. Do not infer or bypass a human workflow gate.`
	}
	database := "For read-only database requests, inspect the schema as needed and run the actual query within the same turn. With talkin_mysql.query_database, set read_only=true for SELECT queries. Use the supplied filters, report real rows or the specific error, and check indexes before retrying a timed-out count. Only use unrestricted SQL when the requested operation requires it."
	return base + "\n" + instruction + "\n" + database + userRequestHeader + userText
}
