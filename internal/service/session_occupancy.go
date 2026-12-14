package service

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"workflow-automation/internal/codex"
	"workflow-automation/internal/data"
	"workflow-automation/internal/domain"
)

const conversationSessionLockTTL = 60 * time.Second

func workbenchEnvironment() string {
	if environment := strings.TrimSpace(os.Getenv("WORKFLOW_ENVIRONMENT")); environment != "" {
		return environment
	}
	if address := strings.TrimSpace(os.Getenv("HTTP_ADDR")); strings.HasSuffix(address, ":8787") {
		return "stable"
	} else if strings.HasSuffix(address, ":8788") {
		return "iteration"
	}
	if address := strings.TrimSpace(os.Getenv("HTTP_ADDR")); address != "" {
		return address
	}
	return "local"
}

func (w *Workflow) acquireConversationSession(ctx context.Context, taskID string) error {
	store, ok := w.repo.(data.SessionLockStore)
	if !ok {
		return nil
	}
	environment := workbenchEnvironment()
	owner, occupied, err := store.AcquireSessionLock(ctx, taskID, environment, time.Now().UTC().Add(conversationSessionLockTTL))
	if err != nil {
		return err
	}
	if occupied {
		return &domain.SessionOccupiedError{Environment: owner}
	}
	return nil
}

func (w *Workflow) renewConversationSession(ctx context.Context, taskID string) error {
	store, ok := w.repo.(data.SessionLockStore)
	if !ok {
		return nil
	}
	return store.RenewSessionLock(ctx, taskID, workbenchEnvironment(), time.Now().UTC().Add(conversationSessionLockTTL))
}

func (w *Workflow) RefreshConversationSession(ctx context.Context, taskID string) error {
	return w.renewConversationSession(ctx, taskID)
}

func (w *Workflow) releaseConversationSession(ctx context.Context, taskID string) error {
	store, ok := w.repo.(data.SessionLockStore)
	if !ok {
		return nil
	}
	return store.ReleaseSessionLock(ctx, taskID, workbenchEnvironment())
}

func (w *Workflow) applySessionOccupancy(ctx context.Context, task *domain.Task) error {
	store, ok := w.repo.(data.SessionLockStore)
	if !ok {
		return nil
	}
	lock, exists, err := store.GetSessionLock(ctx, task.ID, time.Now().UTC())
	if err != nil {
		return err
	}
	if exists && lock.Environment != workbenchEnvironment() {
		task.SessionOccupied = true
		task.SessionEnvironment = lock.Environment
		return nil
	}
	if task.Status == "running" && !task.CodexActive && (!exists || lock.Environment != workbenchEnvironment()) {
		task.SessionOccupied = true
		task.SessionEnvironment = lock.Environment
	}
	return nil
}

func (w *Workflow) ensureSessionAvailable(ctx context.Context, task domain.Task) error {
	store, ok := w.repo.(data.SessionLockStore)
	if !ok {
		return nil
	}
	lock, exists, err := store.GetSessionLock(ctx, task.ID, time.Now().UTC())
	if err != nil {
		return err
	}
	if exists && lock.Environment != workbenchEnvironment() {
		return &domain.SessionOccupiedError{Environment: lock.Environment}
	}
	if task.Status == "running" && !codex.IsActive(task.CodexThreadID) && (!exists || lock.Environment != workbenchEnvironment()) {
		return &domain.SessionOccupiedError{Environment: lock.Environment}
	}
	return nil
}

func isSessionOccupied(err error) bool { return errors.Is(err, domain.ErrSessionOccupied) }
