package controller

import (
	"errors"
	"net/http"

	"gorm.io/gorm"

	"workflow-automation/internal/domain"
	"workflow-automation/internal/service"
)

func (c *Workflow) ListArchiveGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := c.service.ListArchiveGroups(r.Context())
	if err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"list": groups})
}

func (c *Workflow) CreateArchiveGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		ParentID string `json:"parentId"`
	}
	if !decode(w, r, &req) {
		return
	}
	group, err := c.service.CreateArchiveGroup(r.Context(), req.Name, req.ParentID)
	if err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, group)
}

func (c *Workflow) RenameArchiveGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := c.service.RenameArchiveGroup(r.Context(), r.PathValue("id"), req.Name); err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": req.Name})
}

func (c *Workflow) DeleteArchiveGroup(w http.ResponseWriter, r *http.Request) {
	if err := c.service.DeleteArchiveGroup(r.Context(), r.PathValue("id")); err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (c *Workflow) ReorderArchiveGroups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ParentID string   `json:"parentId"`
		IDs      []string `json:"ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := c.service.ReorderArchiveGroups(r.Context(), req.ParentID, req.IDs); err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (c *Workflow) MoveArchivedTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GroupID string `json:"groupId"`
	}
	if !decode(w, r, &req) {
		return
	}
	err := c.service.MoveArchivedTask(r.Context(), r.PathValue("id"), req.GroupID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "任务不存在")
		return
	}
	if err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"moved": true})
}

func writeArchiveGroupError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, domain.ErrArchiveGroupNotFound):
		status = http.StatusNotFound
	case errors.Is(err, domain.ErrArchiveGroupDepth), errors.Is(err, service.ErrInvalidArchiveGroupName):
		status = http.StatusBadRequest
	case errors.Is(err, domain.ErrTaskNotArchived), errors.Is(err, domain.ErrArchiveGroupNameExists), errors.Is(err, domain.ErrArchiveGroupOrder), errors.Is(err, domain.ErrDeleteDefaultArchiveGroup):
		status = http.StatusConflict
	}
	writeError(w, status, "archive_group_error", err.Error())
}
