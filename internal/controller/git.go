package controller

import "net/http"

func (c *Workflow) GitRepositories(w http.ResponseWriter, r *http.Request) {
	info, err := c.service.GitRepositories(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 409, "git_error", err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (c *Workflow) GitInfo(w http.ResponseWriter, r *http.Request) {
	info, err := c.service.GitInfo(r.Context(), r.PathValue("id"), r.URL.Query().Get("repository"))
	if err != nil {
		writeError(w, 409, "git_error", err.Error())
		return
	}
	writeJSON(w, 200, info)
}
func (c *Workflow) GitDiff(w http.ResponseWriter, r *http.Request) {
	diff, err := c.service.GitDiff(r.Context(), r.PathValue("id"), r.URL.Query().Get("repository"), r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, 409, "git_error", err.Error())
		return
	}
	writeJSON(w, 200, diff)
}
func (c *Workflow) GitOperation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operation  string `json:"operation"`
		Branch     string `json:"branch"`
		Repository string `json:"repository"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := c.service.GitOperation(r.Context(), r.PathValue("id"), req.Repository, req.Operation, req.Branch); err != nil {
		writeError(w, 409, "git_error", err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
