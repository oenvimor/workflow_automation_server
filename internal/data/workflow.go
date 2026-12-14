package data

import (
	"context"
	"encoding/json"
	"time"
	"workflow-automation/internal/domain"
)

// WorkflowStore is the persistence boundary used by the application service.
type WorkflowStore interface {
	Ping(context.Context) error
	CreateTask(context.Context, domain.Task) error
	CreateTaskForRequirement(context.Context, string, domain.Task) error
	ListRequirementSummaries(context.Context) ([]domain.Requirement, error)
	ListIterations(context.Context) ([]domain.Iteration, error)
	CreateIteration(context.Context, domain.Iteration) error
	DeleteIteration(context.Context, string) error
	ListRequirements(context.Context, domain.RequirementFilter) (domain.RequirementPage, error)
	GetRequirement(context.Context, string) (domain.Requirement, error)
	CreateRequirement(context.Context, domain.Requirement) error
	UpdateRequirement(context.Context, string, domain.RequirementInput) error
	DeleteRequirement(context.Context, string) error
	ListTaskSummaries(context.Context) ([]domain.Task, error)
	ListTasks(context.Context) ([]domain.Task, error)
	GetTask(context.Context, string) (domain.Task, error)
	SetSession(context.Context, string, string) error
	SetStatus(context.Context, string, string) error
	SetPhase(context.Context, string, string, string) error
	TransitionSplitTask(context.Context, domain.Task, string, string, map[string]any) error
	SetPhaseAndResult(context.Context, string, string, string, map[string]any) error
	SetArchived(context.Context, string, bool, string) error
	MoveArchivedTasks(context.Context, []string, string) error
	ListArchiveGroups(context.Context) ([]domain.ArchiveGroup, error)
	CreateArchiveGroup(context.Context, domain.ArchiveGroup) error
	RenameArchiveGroup(context.Context, string, string) error
	DeleteArchiveGroup(context.Context, string) error
	ReorderArchiveGroups(context.Context, string, []string) error
	AppendEvent(context.Context, string, string, string) error
	CreateApproval(context.Context, domain.Approval, map[string]any, string) error
	PendingApproval(context.Context, string) (domain.Approval, error)
	ResolveApproval(context.Context, string, string, string) error
	CompleteApproval(context.Context, string, string, string, string, string, string, ...map[string]any) error
	UpdateResult(context.Context, string, map[string]any) error
	SaveMissingApifoxOverview(context.Context, string, int, string, json.RawMessage) error
}

// SessionLockStore is implemented by stores that coordinate task conversations across environments.
type SessionLockStore interface {
	AcquireSessionLock(context.Context, string, string, time.Time) (string, bool, error)
	RenewSessionLock(context.Context, string, string, time.Time) error
	ReleaseSessionLock(context.Context, string, string) error
	GetSessionLock(context.Context, string, time.Time) (domain.SessionLock, bool, error)
}
