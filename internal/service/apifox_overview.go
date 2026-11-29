package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"workflow-automation/internal/codex"
)

// BackfillApifoxOverviews lets older tasks return their verified summaries with task details.
func (w *Workflow) BackfillApifoxOverviews(ctx context.Context) error {
	tasks, err := w.repo.ListTasks(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, task := range tasks {
		if task.CodexThreadID == "" {
			continue
		}
		for index, step := range releaseStepsFrom(task.Result["releaseSteps"]) {
			summary, _ := step["summary"].(string)
			if step["id"] != "update_apifox" || step["status"] != "success" || summary != "" {
				continue
			}
			messages, err := codex.Read(ctx, task.CodexThreadID)
			if err == nil {
				if event, ok := latestApifoxOverview(messages); ok {
					endpoints, marshalErr := json.Marshal(event.Endpoints)
					if marshalErr != nil {
						return marshalErr
					}
					err = w.repo.SaveMissingApifoxOverview(ctx, task.ID, index, event.Summary, endpoints)
				}
			}
			if err != nil {
				failures = errors.Join(failures, fmt.Errorf("task %s: %w", task.ID, err))
			}
			break
		}
		if ctx.Err() != nil {
			return errors.Join(failures, ctx.Err())
		}
	}
	return failures
}

var apifoxEndpointRoute = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+(/[^\s?]+)$`)

func latestApifoxOverview(messages []codex.Message) (workflowEvent, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Role != "codex" {
			continue
		}
		lines := strings.Split(message.Text, "\n")
		for j := len(lines) - 1; j >= 0; j-- {
			event, ok := parseWorkflowEvent(lines[j])
			if !ok || event.Type != "apifox_updated" || strings.TrimSpace(event.Summary) == "" {
				continue
			}
			if event.Endpoints == nil {
				event.Endpoints = apifoxEndpointsFromTable(lines)
			}
			return event, true
		}
	}
	return workflowEvent{}, false
}

func apifoxEndpointsFromTable(lines []string) []apifoxReleaseEndpoint {
	var endpoints []apifoxReleaseEndpoint
	seen := make(map[string]int)
	for _, line := range lines {
		columns := strings.Split(strings.TrimSpace(line), "|")
		if len(columns) < 3 || columns[0] != "" {
			continue
		}
		route := apifoxEndpointRoute.FindStringSubmatch(strings.ReplaceAll(strings.TrimSpace(columns[1]), "`", ""))
		if route == nil {
			continue
		}
		endpoint := apifoxReleaseEndpoint{Method: route[1], Path: route[2], Summary: strings.ReplaceAll(strings.TrimSpace(columns[2]), "`", "")}
		if index, ok := seen[route[0]]; ok {
			endpoints[index] = endpoint
			continue
		}
		seen[route[0]] = len(endpoints)
		endpoints = append(endpoints, endpoint)
	}
	return endpoints
}
