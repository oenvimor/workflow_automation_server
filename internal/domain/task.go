package domain

import "time"

type Approval struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"taskId,omitempty"`
	Phase     string    `json:"phase"`
	Type      string    `json:"type"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason"`
	Comment   string    `json:"comment"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type Event struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
}
type Risk struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Title      string `json:"title"`
	Location   string `json:"location"`
	Impact     string `json:"impact"`
	Suggestion string `json:"suggestion"`
	Status     string `json:"status"`
	Comment    string `json:"comment,omitempty"`
}
type Task struct {
	ID                     string             `json:"id"`
	Title                  string             `json:"title"`
	RepositoryPath         string             `json:"repositoryPath"`
	Description            string             `json:"description"`
	ImplementationApproach string             `json:"implementationApproach"`
	Phase                  string             `json:"phase"`
	Status                 string             `json:"status"`
	CodexThreadID          string             `json:"codexThreadId,omitempty"`
	CodexActive            bool               `json:"codexActive"`
	Result                 map[string]any     `json:"result"`
	DeploymentFailure      *DeploymentFailure `json:"deploymentFailure,omitempty"`
	Approval               *Approval          `json:"approval,omitempty"`
	Events                 []Event            `json:"events"`
	ArchivedAt             *time.Time         `json:"archivedAt,omitempty"`
	CreatedAt              time.Time          `json:"createdAt"`
	UpdatedAt              time.Time          `json:"updatedAt"`
}
type DeploymentFailure struct {
	Reason     string `json:"reason"`
	Suggestion string `json:"suggestion,omitempty"`
	Report     string `json:"report,omitempty"`
}
type RiskDecision struct {
	RiskID  string `json:"riskId"`
	Action  string `json:"action"`
	Comment string `json:"comment"`
}

type ApprovalAction struct {
	SQLMigrationDigest string         `json:"sqlMigrationDigest,omitempty"`
	ExpectedPhase      string         `json:"expectedPhase,omitempty"`
	DeploymentArgs     *[]string      `json:"deploymentArgs,omitempty"`
	RiskDecisions      []RiskDecision `json:"riskDecisions,omitempty"`
	ApprovalID         string         `json:"approvalId,omitempty"`
	Action             string         `json:"action"`
	Comment            string         `json:"comment"`
	RiskID             string         `json:"riskId,omitempty"`
	ReleaseStepID      string         `json:"releaseStepId,omitempty"`
	PlanReply          string         `json:"planReply,omitempty"`
}
