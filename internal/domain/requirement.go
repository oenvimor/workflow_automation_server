package domain

import (
	"errors"
	"time"
)

var (
	ErrRequirementNotFound = errors.New("需求不存在")
	ErrRequirementReadOnly = errors.New("需求已转开发，无法编辑或删除")
)

type RequirementConverted struct{ TaskID string }

func (*RequirementConverted) Error() string { return "该需求已关联开发任务" }

type RequirementInput struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	SourceURL string `json:"sourceUrl"`
	Priority  string `json:"priority"`
	DueDate   string `json:"dueDate"`
}

type Requirement struct {
	RequirementInput
	ID           string    `json:"id"`
	TaskID       string    `json:"taskId,omitempty"`
	TaskPhase    string    `json:"taskPhase,omitempty"`
	TaskStatus   string    `json:"taskStatus,omitempty"`
	TaskArchived bool      `json:"taskArchived,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

const RequirementPageSize = 20

type RequirementFilter struct {
	Status, Keyword, Priority string
	Page, PageSize            int
}

type RequirementPage struct {
	List     []Requirement `json:"list"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
	Total    int64         `json:"total"`
}
