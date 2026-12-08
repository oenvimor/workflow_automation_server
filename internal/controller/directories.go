package controller

import "net/http"

func (c *Workflow) BrowseDirectories(w http.ResponseWriter, r *http.Request) {
	listing, err := c.service.BrowseDirectories(r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "directory_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (c *Workflow) AnswerUserInput(w http.ResponseWriter, r *http.Request) {
	var req struct {
		taskRequest
		RequestID string              `json:"requestId"`
		Answers   map[string][]string `json:"answers"`
	}
	if !decode(w, r, &req) || !validateTaskID(w, req.TaskID) {
		return
	}
	if err := c.service.AnswerUserInput(r.Context(), req.TaskID, req.RequestID, req.Answers); err != nil {
		writeError(w, http.StatusConflict, "user_input_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
