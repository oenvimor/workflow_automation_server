package service

import (
	"context"
	"errors"
	"workflow-automation/internal/codex"
	d "workflow-automation/internal/diagnostics"
	"workflow-automation/internal/domain"
)

type usageTrigger struct{ initiator, source, reason string }

type triggerKey struct{}

func withTrigger(ctx context.Context, initiator, source, reason string) context.Context {
	return context.WithValue(ctx, triggerKey{}, usageTrigger{initiator, source, reason})
}

func (w *Workflow) observeCall(ctx context.Context, task domain.Task, cb codex.Callbacks, initiator, source, reason string) codex.Callbacks {
	if w.usage == nil {
		return cb
	}
	if trigger, ok := ctx.Value(triggerKey{}).(usageTrigger); ok {
		initiator, source, reason = trigger.initiator, trigger.source, trigger.reason
	}
	cb.UsageSink = w.usage.Submit
	cb.Usage = d.Context{Task: task.ID, Phase: task.Phase, Initiator: initiator, Source: source, Reason: reason}

	switch reason {
	case "release_conflict", "release_apifox":
		cb.Usage.Phase = "release"
	case "risk_fix", "deployment_repair", "revision_requested":
		cb.Usage.Phase = "development"
	case "plan_revision":
		cb.Usage.Phase = "plan"
	}
	if split := taskSplit(task); split.State == "executing" {
		cb.Usage.Split = split.Current + 1
	}
	return cb
}

func (w *Workflow) call(ctx context.Context, task domain.Task, initiator, source, reason string) codex.Callbacks {
	return w.observeCall(ctx, task, w.callbacks(task.ID), initiator, source, reason)
}

func (w *Workflow) TaskUsage(ctx context.Context, id string, filter d.Filter) (d.Report, error) {
	var empty d.Report
	task, err := w.repo.GetTask(ctx, id)
	if err != nil {
		return empty, err
	}
	store, ok := w.repo.(d.Store)
	if !ok {
		return empty, errors.New("diagnostics unavailable")
	}
	rows, err := store.ReadUsage(ctx, id)
	if err != nil {
		return empty, err
	}
	w.usage.MarkGaps(rows)
	for i := range rows {
		r := &rows[i]
		if r.Status == "running" && (r.Thread != task.CodexThreadID || !codex.IsActive(r.Thread) || i != len(rows)-1) {
			r.Mark("completion_missing")
			r.Status = "unknown"
		}
	}
	return d.Build(id, rows, filter, w.usage.Lost()), nil
}
