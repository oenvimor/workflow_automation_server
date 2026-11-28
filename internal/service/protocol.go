package service

import (
	"encoding/json"
	"strings"

	"workflow-automation/internal/domain"
)

const workflowMarker = "WORKFLOW_EVENT:"
const (
	planQAPhase          = "plan_qa"
	developmentPlanPhase = "development_plan"
)

type workflowEvent struct {
	Type      string        `json:"type"`
	Summary   string        `json:"summary"`
	APIChange bool          `json:"apiChange"`
	Changes   []change      `json:"changes"`
	Checks    []string      `json:"checks"`
	Risks     []domain.Risk `json:"risks"`
}

type change struct {
	File    string `json:"file"`
	Summary string `json:"summary"`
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
		instruction = `Phase: development_plan. The approved work remains in development. Discuss the current implementation boundaries in read-only Plan mode. Inspect the repository when helpful, clarify unresolved requirements, and use native request_user_input for focused questions. Do not edit files, submit another approval request, or emit a WORKFLOW_EVENT. Development resumes when the user sends a message in Default mode.`
	case "development":
		instruction = `Phase: development. Start implementing the user-approved plan immediately and run necessary checks. Use the native request_user_input tool for specific missing facts or decisions that block implementation and cannot be resolved from the repository or approved plan. Ask focused questions and continue implementing after the user answers without requesting approval again. Use reasonable assumptions for reversible decisions and proceed with independent work when possible. Stop before commit/push/deploy. When implementation is complete emit {"type":"development_complete","summary":"...","changes":[{"file":"...","summary":"..."}]}.`
	case "code_review":
		instruction = `Phase: code_review. Review current changes for bugs, security, compatibility, performance and business risks; do not edit files. Emit {"type":"review_complete","summary":"...","checks":["..."],"risks":[{"id":"stable-id","category":"bug|business_risk|performance|compatibility|security|other","title":"...","location":"file:line","impact":"...","suggestion":"..."}]}. Use an empty risks array when none are found.`
	case "fix":
		instruction = `Phase: fix. Make the requested targeted fixes, then emit {"type":"fix_complete","summary":"..."}.`
	case "dev_review":
		instruction = `Phase: dev_review. The user is reviewing the implementation. Discuss findings and make requested code adjustments when asked. Do not start Code Review or release. Ordinary replies and changes stay in this phase; do not emit a phase transition event.`
	case "release_apifox":
		instruction = `Phase: release Apifox step. Update the API documentation through the configured Apifox MCP only when explicitly asked. Emit {"type":"apifox_updated","summary":"..."} only after verifying the update succeeded.`
	default:
		instruction = `Continue the current discussion. Do not infer or bypass a human workflow gate.`
	}
	database := "For requested Talkin account ID lookups by TID, use talkin_mysql.lookup_account_by_tid directly with the requested connection and TID. For other read-only database requests, inspect the schema as needed and run the actual query within the same turn. Use the filters the user supplied and report the real rows or specific error."
	return base + "\n" + instruction + "\n" + database + "\nUser request or context:\n" + userText
}
