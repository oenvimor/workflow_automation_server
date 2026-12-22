package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"workflow-automation/internal/diagnostics"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"workflow-automation/internal/codex"
	"workflow-automation/internal/domain"
	"workflow-automation/internal/service"
)

type Workflow struct {
	service   *service.Workflow
	assistant assistantSession
}

func (c *Workflow) DeploymentLog(w http.ResponseWriter, r *http.Request) {
	taskID := taskIDFromQuery(w, r)
	if taskID == "" {
		return
	}
	logFile, err := c.service.OpenDeploymentLog(r.Context(), taskID, r.URL.Query().Get("log"))
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, gorm.ErrRecordNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "无法读取部署日志", http.StatusInternalServerError)
		return
	}
	defer logFile.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "deployment.log", time.Time{}, logFile)
}

func NewWorkflow(s *service.Workflow) *Workflow {
	return &Workflow{
		service: s,
	}
}
func (c *Workflow) Health(w http.ResponseWriter, r *http.Request) {
	if err := c.service.Health(r.Context()); err != nil {
		writeError(w, 503, "mysql_unavailable", "MySQL 不可用")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (c *Workflow) Status(w http.ResponseWriter, r *http.Request) {
	v, _ := c.service.Status(r.Context())
	writeJSON(w, 200, v)
}
func (c *Workflow) DashboardSummary(w http.ResponseWriter, r *http.Request) {
	summary, err := c.service.DashboardSummary(r.Context())
	if err != nil {
		writeError(w, 503, "dashboard_unavailable", "暂时无法读取仪表盘数据")
		return
	}
	writeJSON(w, 200, summary)
}
func (c *Workflow) ListTasks(w http.ResponseWriter, r *http.Request) {
	v, err := c.service.List(r.Context())
	if err != nil {
		writeError(w, 503, "mysql_unavailable", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"list": v})
}
func (c *Workflow) CreateTask(w http.ResponseWriter, r *http.Request) {
	log.Printf("http create_task: stage=request_received")
	var req struct {
		RepositoryPath         string   `json:"repositoryPath"`
		Requirement            string   `json:"requirement"`
		ImplementationApproach string   `json:"implementationApproach"`
		RequirementID          string   `json:"requirementId"`
		SplitMode              bool     `json:"splitMode"`
		Images                 []string `json:"images"`
	}
	if !decodeLimited(w, r, &req, messageBodyLimit) {
		log.Printf("http create_task: stage=decode failed")
		return
	}
	if req.RequirementID != "" && (len(req.RequirementID) != 36 || uuid.Validate(req.RequirementID) != nil) {
		writeError(w, http.StatusBadRequest, "invalid_requirement_id", "需求 ID 无效")
		return
	}
	log.Printf("http create_task: stage=service_create started")
	id := uuid.NewString()
	var options codex.TurnOptions
	if len(req.Images) > 0 {
		paths, err := saveMessageImages(os.Getenv("WORKFLOW_IMAGE_DIR"), id, req.Images)
		if err != nil {
			writeError(w, 400, "invalid_images", err.Error())
			return
		}
		options.ImagePaths = paths
	}
	t, err := c.service.CreateWithStartup(r.Context(), id, req.RepositoryPath, req.Requirement, req.ImplementationApproach, req.RequirementID, options, req.SplitMode, r.URL.Query().Get("early") == "true")
	if err != nil {
		if t.ID == "" {
			removeMessageImages(options.ImagePaths)
		}
		var converted *domain.RequirementConverted
		if errors.As(err, &converted) {
			task, loadErr := c.service.Get(r.Context(), converted.TaskID)
			if loadErr != nil {
				writeRequirementError(w, loadErr)
				return
			}
			writeJSON(w, http.StatusOK, task)
			return
		}
		if errors.Is(err, domain.ErrRequirementNotFound) {
			writeRequirementError(w, err)
			return
		}
		log.Printf("http create_task: stage=service_create failed err=%v", err)
		status := 400
		code := "validation_error"
		var persistenceErr *service.PersistenceError
		if errors.As(err, &persistenceErr) {
			status = 503
			code = "mysql_unavailable"
		}
		writeError(w, status, code, err.Error())
		return
	}
	log.Printf("http create_task: stage=complete task_id=%s status=%s", t.ID, t.Status)
	writeJSON(w, 201, t)
}
func (c *Workflow) GetTask(w http.ResponseWriter, r *http.Request) {
	taskID := taskIDFromQuery(w, r)
	if taskID == "" {
		return
	}
	t, err := c.service.Get(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeError(w, 404, "not_found", "任务不存在")
		} else {
			writeError(w, 500, "internal_error", err.Error())
		}
		return
	}
	writeJSON(w, 200, t)
}
func (c *Workflow) Conversation(w http.ResponseWriter, r *http.Request) {
	taskID := taskIDFromQuery(w, r)
	if taskID == "" {
		return
	}
	messages, err := c.service.Conversation(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeError(w, 404, "not_found", "任务不存在")
		} else {
			writeError(w, 502, "codex_unavailable", err.Error())
		}
		return
	}
	dir := os.Getenv("WORKFLOW_IMAGE_DIR")
	for i := range messages {
		names := messages[i].Images[:0]
		for _, path := range messages[i].Images {
			name := filepath.Base(path)
			if filepath.IsAbs(dir) && filepath.Clean(path) == filepath.Join(dir, name) &&
				(validMessageImageName(messageImagePrefix(taskID), name) || validMessageImageName("workbench-image-", name)) {
				names = append(names, name)
			}
		}
		messages[i].Images = names
	}
	writeJSON(w, 200, messages)
}
func (c *Workflow) ConversationEvents(w http.ResponseWriter, r *http.Request) {
	taskID := taskIDFromQuery(w, r)
	if taskID == "" {
		return
	}
	replay, updates, cancel, err := c.service.SubscribeConversation(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeError(w, 404, "not_found", "任务不存在")
		} else if errors.Is(err, domain.ErrSessionOccupied) {
			writeError(w, http.StatusConflict, "session_occupied", "已有会话占用，请退出其他会话后继续")
		} else {
			writeError(w, 500, "conversation_stream_error", err.Error())
		}
		return
	}
	defer cancel()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "stream_unsupported", "当前服务器不支持实时会话")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	writeUpdate := func(update service.ConversationUpdate) bool {
		payload, marshalErr := json.Marshal(responseEnvelope{
			Code: "200",
			Data: update,
		})
		if marshalErr != nil {
			return false
		}
		if _, writeErr := fmt.Fprintf(w, "event: conversation\ndata: %s\n\n", payload); writeErr != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	for _, update := range replay {
		if !writeUpdate(update) {
			return
		}
	}

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case update, open := <-updates:
			if !open || !writeUpdate(update) {
				return
			}
		case <-heartbeat.C:
			if err := c.service.RefreshConversationSession(r.Context(), taskID); err != nil {
				writeUpdate(service.ConversationUpdate{Type: "session_occupied"})
				return
			}
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
func (c *Workflow) SendMessage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		taskRequest
		Message   string            `json:"message"`
		Images    []string          `json:"images"`
		Documents []messageDocument `json:"documents"`
		codex.TurnOptions
	}
	if !decodeLimited(w, r, &req, messageBodyLimit) || !validateTaskID(w, req.TaskID) || !validateTurnOptions(w, req.TurnOptions) {
		return
	}
	if len(req.Documents) > 0 && len(req.Images)+len(req.Documents) > maxMessageImages {
		writeError(w, 400, "invalid_attachments", "每条消息最多添加 4 个附件")
		return
	}
	documents, err := readMessageDocuments(req.Documents)
	if err != nil {
		writeError(w, 400, "invalid_documents", err.Error())
		return
	}
	req.TurnOptions.Documents = documents
	if len(req.Images) != 0 {
		paths, err := saveMessageImages(os.Getenv("WORKFLOW_IMAGE_DIR"), req.TaskID, req.Images)
		if err != nil {
			writeError(w, 400, "invalid_images", err.Error())
			return
		}
		req.TurnOptions.ImagePaths = paths
	}
	if err := c.service.Send(r.Context(), req.TaskID, req.Message, req.TurnOptions); err != nil {
		removeMessageImages(req.TurnOptions.ImagePaths)
		if errors.Is(err, domain.ErrSessionOccupied) {
			writeError(w, http.StatusConflict, "session_occupied", "已有会话占用，请退出其他会话后继续")
		} else {
			writeError(w, 409, "codex_error", err.Error())
		}
		return
	}
	response := map[string]any{"accepted": true}
	if len(req.TurnOptions.ImagePaths) > 0 {
		names := make([]string, 0, len(req.TurnOptions.ImagePaths))
		for _, path := range req.TurnOptions.ImagePaths {
			names = append(names, filepath.Base(path))
		}
		response["images"] = names
	}
	writeJSON(w, 202, response)
}

func validateTurnOptions(w http.ResponseWriter, options codex.TurnOptions) bool {
	switch options.ServiceTier {
	case "", "default", "priority":
	default:
		writeError(w, 400, "invalid_service_tier", "速度仅支持普通或快速")
		return false
	}
	if err := codex.ValidateReasoningEffort(options.Model, options.ReasoningEffort); err != nil {
		writeError(w, 400, "invalid_reasoning_effort", err.Error())
		return false
	}
	return true
}

func (c *Workflow) Stop(w http.ResponseWriter, r *http.Request) {
	var req taskRequest
	if !decode(w, r, &req) || !validateTaskID(w, req.TaskID) {
		return
	}
	if err := c.service.Stop(r.Context(), req.TaskID); err != nil {
		writeError(w, 409, "codex_stop_error", err.Error())
		return
	}
	writeJSON(w, 202, map[string]bool{"accepted": true})
}

func (c *Workflow) ReleaseSessionLock(w http.ResponseWriter, r *http.Request) {
	var req taskRequest
	if !decode(w, r, &req) || !validateTaskID(w, req.TaskID) {
		return
	}
	if err := c.service.ReleaseSessionLock(r.Context(), req.TaskID); err != nil {
		writeError(w, 409, "codex_lock_release_error", err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"released": true})
}

func (c *Workflow) ReloadCodex(w http.ResponseWriter, r *http.Request) {
	if err := codex.ReloadConfiguration(); err != nil {
		writeError(w, http.StatusConflict, "codex_reload_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reloaded": true})
}

func (c *Workflow) Models(w http.ResponseWriter, r *http.Request) {
	models, err := codex.Models()
	if err != nil {
		writeError(w, 502, "codex_unavailable", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"list": models})
}
func (c *Workflow) AccountUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := codex.ReadAccountUsage()
	if err != nil {
		writeError(w, 502, "codex_unavailable", err.Error())
		return
	}
	writeJSON(w, 200, usage)
}
func (c *Workflow) AccountRateLimits(w http.ResponseWriter, r *http.Request) {
	limits, err := codex.ReadAccountRateLimits()
	if err != nil {
		writeError(w, 502, "codex_unavailable", err.Error())
		return
	}
	writeJSON(w, 200, limits)
}
func (c *Workflow) SQLMigrationPreview(w http.ResponseWriter, r *http.Request) {
	taskID := taskIDFromQuery(w, r)
	if taskID == "" {
		return
	}
	preview, err := c.service.SQLMigrationPreview(r.Context(), taskID)
	if err != nil {
		writeError(w, 409, "sql_migration_preview_error", err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, preview)
}

func (c *Workflow) Approval(w http.ResponseWriter, r *http.Request) {
	var req struct {
		taskRequest
		domain.ApprovalAction
		codex.TurnOptions
	}
	if !decode(w, r, &req) || !validateTaskID(w, req.TaskID) || !validateTurnOptions(w, req.TurnOptions) {
		return
	}
	if err := c.service.Approve(r.Context(), req.TaskID, req.ApprovalAction, req.TurnOptions); err != nil {
		if errors.Is(err, domain.ErrSessionOccupied) {
			writeError(w, http.StatusConflict, "session_occupied", "已有会话占用，请退出其他会话后继续")
		} else {
			writeError(w, 409, "approval_error", err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]string{"status": "updated"})
}
func (c *Workflow) ArchiveTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		taskRequest
		GroupID string `json:"groupId"`
	}
	if !decode(w, r, &req) || !validateTaskID(w, req.TaskID) {
		return
	}
	c.setTaskArchived(w, r, req.TaskID, true, req.GroupID)
}
func (c *Workflow) RestoreTask(w http.ResponseWriter, r *http.Request) {
	var req taskRequest
	if !decode(w, r, &req) || !validateTaskID(w, req.TaskID) {
		return
	}
	c.setTaskArchived(w, r, req.TaskID, false, "")
}
func (c *Workflow) setTaskArchived(w http.ResponseWriter, r *http.Request, taskID string, archived bool, groupID string) {
	if err := c.service.SetArchived(r.Context(), taskID, archived, groupID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeError(w, 404, "not_found", "任务不存在")
		} else if errors.Is(err, domain.ErrArchiveGroupNotFound) || errors.Is(err, domain.ErrArchiveTrashProtected) {
			writeArchiveGroupError(w, err)
		} else {
			writeError(w, 500, "archive_error", err.Error())
		}
		return
	}
	status := "restored"
	if archived {
		status = "archived"
	}
	writeJSON(w, 200, map[string]string{
		"status": status,
	})
}

type taskRequest struct {
	TaskID string `json:"taskId"`
}

func taskIDFromQuery(w http.ResponseWriter, r *http.Request) string {
	taskID := r.URL.Query().Get("taskId")
	if !validateTaskID(w, taskID) {
		return ""
	}
	return taskID
}

func validateTaskID(w http.ResponseWriter, taskID string) bool {
	if strings.TrimSpace(taskID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_task_id", "请提供任务 ID")
		return false
	}
	return true
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeLimited(w, r, dst, 1<<20)
}

func decodeLimited(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	defer r.Body.Close()
	if err := jsonNewDecoder(r.Body).Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, 413, "request_too_large", "请求内容超过大小限制")
			return false
		}
		writeError(w, 400, "invalid_json", "请求内容无效")
		return false
	}
	return true
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = encodeJSON(w, responseEnvelope{
		Code: "200",
		Data: v,
	})
}
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = encodeJSON(w, responseEnvelope{
		Code: code,
		Data: map[string]any{},
		Msg:  message,
	})
}

type responseEnvelope struct {
	Code   string `json:"code"`
	Data   any    `json:"data"`
	Msg    string `json:"msg"`
	Detail string `json:"detail"`
}

func (c *Workflow) TaskUsage(w http.ResponseWriter, r *http.Request) {
	id := taskIDFromQuery(w, r)
	if id == "" {
		return
	}
	q := r.URL.Query()
	cursor, _ := strconv.Atoi(q.Get("cursor"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	report, err := c.service.TaskUsage(r.Context(), id, diagnostics.Filter{Phase: q.Get("phase"), Source: q.Get("source"), Initiator: q.Get("initiator"), TurnID: q.Get("turnId"), Cursor: cursor, Limit: limit})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(w, 404, "not_found", "任务不存在")
		return
	}
	if err != nil {
		writeError(w, 503, "usage_unavailable", "暂时无法读取用量")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, report)
}
