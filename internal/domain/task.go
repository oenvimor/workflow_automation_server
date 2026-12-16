package domain

import (
	"errors"
	"time"
)

const DefaultArchiveGroupID = "default"
const TrashArchiveGroupID = "trash"

var ErrArchiveTrashProtected = errors.New("垃圾箱是固定分组，其中的任务无法直接移动")

var (
	ErrTaskNotArchived           = errors.New("只有已归档的任务可以移动分组")
	ErrArchiveGroupOrder         = errors.New("归档分组已变化，请刷新后重新排序")
	ErrDeleteDefaultArchiveGroup = errors.New("默认分组不能删除")
	ErrArchiveGroupNotFound      = errors.New("归档分组不存在")
	ErrArchiveGroupDepth         = errors.New("归档分组最多支持两级")
	ErrArchiveGroupNameExists    = errors.New("同级已有同名归档分组")
	ErrSessionOccupied           = errors.New("workflow session is occupied by another environment")
)

type SessionOccupiedError struct {
	Environment string
}

func (e *SessionOccupiedError) Error() string {
	return ErrSessionOccupied.Error() + ": " + e.Environment
}

func (e *SessionOccupiedError) Is(target error) bool { return target == ErrSessionOccupied }

type ArchiveGroup struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId,omitempty"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

type Approval struct {
	TaskTitle string    `json:"-"`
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
type SessionLock struct {
	Environment string    `json:"environment"`
	ExpiresAt   time.Time `json:"expiresAt"`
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
	SessionOccupied        bool               `json:"sessionOccupied"`
	SessionEnvironment     string             `json:"sessionEnvironment,omitempty"`
	Result                 map[string]any     `json:"result"`
	DeploymentFailure      *DeploymentFailure `json:"deploymentFailure,omitempty"`
	Approval               *Approval          `json:"approval,omitempty"`
	Events                 []Event            `json:"events"`
	ArchiveGroupID         string             `json:"archiveGroupId,omitempty"`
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
	SplitIndex         *int           `json:"splitIndex,omitempty"`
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
