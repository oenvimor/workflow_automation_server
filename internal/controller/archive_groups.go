package controller

import (
	"errors"
	"net/http"
	"strings"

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
		GroupID string `json:"groupId"`
		Name    string `json:"name"`
	}
	if !decode(w, r, &req) || !validateArchiveGroupID(w, req.GroupID) {
		return
	}
	if err := c.service.RenameArchiveGroup(r.Context(), req.GroupID, req.Name); err != nil {
		writeArchiveGroupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": req.Name})
}

func (c *Workflow) DeleteArchiveGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GroupID string `json:"groupId"`
	}
	if !decode(w, r, &req) || !validateArchiveGroupID(w, req.GroupID) {
		return
	}
	if err := c.service.DeleteArchiveGroup(r.Context(), req.GroupID); err != nil {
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
		taskRequest
		TaskIDs []string `json:"taskIds"`
		GroupID string   `json:"groupId"`
	}
	if !decodeLimited(w, r, &req, 16<<10) {
		return
	}
	if req.TaskID != "" && len(req.TaskIDs) == 0 {
		req.TaskIDs = []string{req.TaskID}
	} else if req.TaskID != "" || len(req.TaskIDs) == 0 || len(req.TaskIDs) > 200 {
		writeError(w, http.StatusBadRequest, "invalid_task_ids", "请选择 1 至 200 个归档任务")
		return
	}
	seen := make(map[string]bool, len(req.TaskIDs))
	for _, id := range req.TaskIDs {
		if !validateTaskID(w, id) {
			return
		}
		if seen[id] {
			writeError(w, http.StatusBadRequest, "invalid_task_ids", "归档任务不能重复选择")
			return
		}
		seen[id] = true
	}
	err := c.service.MoveArchivedTasks(r.Context(), req.TaskIDs, req.GroupID)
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
	case errors.Is(err, domain.ErrArchiveTrashProtected), errors.Is(err, domain.ErrTaskNotArchived), errors.Is(err, domain.ErrArchiveGroupNameExists), errors.Is(err, domain.ErrArchiveGroupOrder), errors.Is(err, domain.ErrDeleteDefaultArchiveGroup):
		status = http.StatusConflict
	}
	writeError(w, status, "archive_group_error", err.Error())
}

func validateArchiveGroupID(w http.ResponseWriter, groupID string) bool {
	if strings.TrimSpace(groupID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_archive_group_id", "请提供归档分组 ID")
		return false
	}
	return true
}
