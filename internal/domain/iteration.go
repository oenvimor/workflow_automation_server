package domain

import (
	"errors"
	"time"
)

var ErrIterationNotFound = errors.New("迭代不存在")
var ErrIterationNameExists = errors.New("迭代名称已存在")

type Iteration struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	CreatedAt        time.Time `json:"createdAt"`
	RequirementCount int64     `json:"requirementCount"`
}
