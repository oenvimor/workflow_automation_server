package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"workflow-automation/internal/codex"
)

type assistantHistory struct {
	TaskID    string    `json:"taskId"`
	Cwd       string    `json:"cwd,omitempty"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updatedAt"`
	Thread    string    `json:"thread,omitempty"`
}

func assistantHistoryDir() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "workflow-workbench", "assistant"), err
}

func readAssistantHistory(dir, id string) (assistantHistory, error) {
	var entry assistantHistory
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return entry, os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return entry, err
	}
	err = json.Unmarshal(raw, &entry)
	return entry, err
}

func saveAssistantHistory(dir string, entry assistantHistory) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".assistant-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(entry)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(file.Name(), filepath.Join(dir, entry.ID+".json"))
}

func (c *Workflow) AssistantHistory(w http.ResponseWriter, r *http.Request) {
	taskID := r.URL.Query().Get("taskId")
	if taskID == "" {
		writeError(w, 400, "missing_task", "请选择任务")
		return
	}
	dir, err := assistantHistoryDir()
	if err != nil {
		writeError(w, 500, "history_directory", err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if id := r.URL.Query().Get("session"); id != "" {
		entry, err := readAssistantHistory(dir, id)
		if errors.Is(err, os.ErrNotExist) || (err == nil && entry.TaskID != taskID) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			writeError(w, 500, "history_read", err.Error())
			return
		}
		messages, err := codex.Read(r.Context(), entry.Thread)
		if err != nil {
			writeError(w, 502, "history_read", err.Error())
			return
		}
		for i := range messages {
			messages[i].Images = slices.DeleteFunc(messages[i].Images, func(path string) bool {
				return filepath.Dir(path) != filepath.Join(dir, id)
			})
			for j, path := range messages[i].Images {
				messages[i].Images[j] = filepath.Base(path)
			}
		}
		writeJSON(w, 200, messages)
		return
	}
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeError(w, 500, "history_list", err.Error())
		return
	}
	entries := []assistantHistory{}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok {
			continue
		}
		if entry, err := readAssistantHistory(dir, id); err == nil && entry.TaskID == taskID {
			entry.Thread = ""
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, func(a, b assistantHistory) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	writeJSON(w, 200, entries)
}

func (c *Workflow) AssistantImage(w http.ResponseWriter, r *http.Request) {
	dir, err := assistantHistoryDir()
	id, name := r.PathValue("session"), r.PathValue("name")
	if err != nil || filepath.Base(name) != name || !strings.HasPrefix(name, messageImagePrefix(id)) {
		http.NotFound(w, r)
		return
	}
	if _, err := readAssistantHistory(dir, id); err != nil {
		http.NotFound(w, r)
		return
	}
	switch filepath.Ext(name) {
	case ".png", ".jpg", ".gif", ".webp":
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeFile(w, r, filepath.Join(dir, id, name))
	default:
		http.NotFound(w, r)
	}
}
