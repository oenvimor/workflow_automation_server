package controller

import (
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type stableReleaseProgress struct {
	Step   int `json:"step"`
	Total  int `json:"total"`
	Events []struct {
		Message string    `json:"message"`
		At      time.Time `json:"at"`
	} `json:"events"`
}

type stableReleaseState struct {
	Progress  *stableReleaseProgress `json:"progress,omitempty"`
	Status    string                 `json:"status"`
	Message   string                 `json:"message"`
	UpdatedAt *time.Time             `json:"updatedAt,omitempty"`
}

func stableReleasePaths() (script, stateDirectory string, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	local := filepath.Dir(filepath.Dir(cwd))
	return filepath.Join(cwd, "scripts", "release-stable.py"),
		filepath.Join(local, "workflow", ".workbench-release"), nil
}

func localReleaseRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func (c *Workflow) StableReleaseStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !localReleaseRequest(r) {
		http.Error(w, "仅支持从本机访问", http.StatusForbidden)
		return
	}
	_, directory, err := stableReleasePaths()
	if err != nil {
		writeError(w, 500, "release_status_unavailable", "无法定位本机发布状态")
		return
	}
	state := stableReleaseState{Status: "idle"}
	file, err := os.Open(filepath.Join(directory, "state.json"))
	if err == nil {
		defer file.Close()
		err = json.NewDecoder(file).Decode(&state)
		info, statErr := file.Stat()
		if statErr == nil {
			updatedAt := info.ModTime().UTC()
			state.UpdatedAt = &updatedAt
		}
		if err == nil && state.Status == "running" {
			lock, lockErr := os.Open(filepath.Join(directory, "release.lock"))
			if lockErr == nil {
				if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
					state.Status = "failed"
					state.Message = "更新流程已中断，请查看发布日志后重试。"
				}
				_ = lock.Close()
			}
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, 500, "release_status_unavailable", "无法读取本机发布状态")
		return
	}
	writeJSON(w, 200, state)
}

func (c *Workflow) StartStableRelease(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	origin := r.Header.Get("Origin")
	switch origin {
	case "http://127.0.0.1:5173", "http://127.0.0.1:5174", "http://localhost:5173", "http://localhost:5174":
	default:
		http.Error(w, "请从本机工作台发起稳定版更新", http.StatusForbidden)
		return
	}
	if !localReleaseRequest(r) || contentType != "application/json" {
		http.Error(w, "请从本机工作台发起稳定版更新", http.StatusForbidden)
		return
	}
	script, _, err := stableReleasePaths()
	if err != nil {
		writeError(w, 500, "release_start_failed", "无法定位本机发布脚本")
		return
	}
	output, err := exec.CommandContext(r.Context(), "python3", script, "--start").Output()
	var state stableReleaseState
	if err != nil || json.Unmarshal(output, &state) != nil {
		writeError(w, 500, "release_start_failed", "无法启动本机发布脚本")
		return
	}
	writeJSON(w, http.StatusAccepted, state)
}
