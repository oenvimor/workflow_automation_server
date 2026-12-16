package domain

import (
	"errors"
	"time"
)

var ErrRequirementNotFound = errors.New("需求不存在")

type RequirementConverted struct{ TaskID string }

func (*RequirementConverted) Error() string { return "该需求已关联开发任务" }

const RequirementDeadlineLayout = "2006-01-02T15:04"

type RequirementImage struct {
	ID      string `json:"id"`
	DataURL string `json:"dataUrl"`
	Width   int    `json:"width,omitempty"`
}

type RequirementInput struct {
	BodyHTML           string             `json:"bodyHtml,omitempty"`
	UpdateIteration    bool               `json:"-"`
	IterationID        string             `json:"iterationId,omitempty"`
	Title              string             `json:"title"`
	Body               string             `json:"body"`
	SourceURL          string             `json:"sourceUrl"`
	DingTalkURL        string             `json:"dingTalkUrl"`
	DingTalkProjectURL string             `json:"dingTalkProjectUrl"`
	Images             []RequirementImage `json:"images,omitempty"`
	Priority           string             `json:"priority"`
	DueDate            string             `json:"dueDate"`
}

type Requirement struct {
	IterationName string `json:"iterationName,omitempty"`
	RequirementInput
	ID                 string    `json:"id"`
	TaskID             string    `json:"taskId,omitempty"`
	TaskPhase          string    `json:"taskPhase,omitempty"`
	TaskStatus         string    `json:"taskStatus,omitempty"`
	TaskArchived       bool      `json:"taskArchived,omitempty"`
	TaskArchiveGroupID string    `json:"taskArchiveGroupId,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

const RequirementPageSize = 20

type RequirementFilter struct {
	Status, Keyword, Priority, IterationID string
	Page, PageSize                         int
}

type RequirementPage struct {
	List     []Requirement `json:"list"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
	Total    int64         `json:"total"`
}
