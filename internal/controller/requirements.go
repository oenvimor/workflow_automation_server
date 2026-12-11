package controller

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"workflow-automation/internal/domain"
	"workflow-automation/internal/service"
)

const requirementBodyLimit = 15 << 20

func requirementID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.URL.Query().Get("requirementId")
	if err := uuid.Validate(id); err != nil || len(id) != 36 {
		writeError(w, http.StatusBadRequest, "invalid_requirement_id", "需求 ID 无效")
		return "", false
	}
	return id, true
}

func (c *Workflow) ListRequirements(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("pageSize"))
	result, err := c.service.ListRequirements(r.Context(), domain.RequirementFilter{
		IterationID: q.Get("iterationId"), Status: q.Get("status"), Keyword: q.Get("keyword"), Priority: q.Get("priority"), Page: page, PageSize: pageSize,
	})
	if err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (c *Workflow) GetRequirement(w http.ResponseWriter, r *http.Request) {
	id, ok := requirementID(w, r)
	if !ok {
		return
	}
	result, err := c.service.GetRequirement(r.Context(), id)
	if err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (c *Workflow) CreateRequirement(w http.ResponseWriter, r *http.Request) {
	var input domain.RequirementInput
	if !decodeLimited(w, r, &input, requirementBodyLimit) {
		return
	}
	result, err := c.service.CreateRequirement(r.Context(), input)
	if err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (c *Workflow) UpdateRequirement(w http.ResponseWriter, r *http.Request) {
	id, ok := requirementID(w, r)
	if !ok {
		return
	}
	var input struct {
		domain.RequirementInput
		IterationID *string `json:"iterationId"`
	}
	if !decodeLimited(w, r, &input, requirementBodyLimit) {
		return
	}
	if input.IterationID != nil {
		input.RequirementInput.IterationID = *input.IterationID
		input.UpdateIteration = true
	}
	if err := c.service.UpdateRequirement(r.Context(), id, input.RequirementInput); err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

func (c *Workflow) DeleteRequirement(w http.ResponseWriter, r *http.Request) {
	id, ok := requirementID(w, r)
	if !ok {
		return
	}
	if err := c.service.DeleteRequirement(r.Context(), id); err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

func writeRequirementError(w http.ResponseWriter, err error) {
	var invalid *service.RequirementValidationError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, domain.ErrIterationNameExists):
		writeError(w, http.StatusConflict, "iteration_name_exists", err.Error())
	case errors.Is(err, domain.ErrIterationNotFound):
		writeError(w, http.StatusNotFound, "iteration_not_found", err.Error())
	case errors.Is(err, domain.ErrRequirementNotFound):
		writeError(w, http.StatusNotFound, "requirement_not_found", err.Error())
	default:
		log.Printf("requirement request failed: %v", err)
		writeError(w, http.StatusServiceUnavailable, "mysql_unavailable", "暂时无法访问需求数据，请重试")
	}
}

func (c *Workflow) ListIterations(w http.ResponseWriter, r *http.Request) {
	items, err := c.service.ListIterations(r.Context())
	if err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"list": items})
}

func (c *Workflow) CreateIteration(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !decodeLimited(w, r, &input, 4096) {
		return
	}
	item, err := c.service.CreateIteration(r.Context(), input.Name)
	if err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (c *Workflow) DeleteIteration(w http.ResponseWriter, r *http.Request) {
	if err := c.service.DeleteIteration(r.Context(), r.URL.Query().Get("iterationId")); err != nil {
		writeRequirementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nil)
}
