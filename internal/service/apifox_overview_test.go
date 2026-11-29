package service

import (
	"testing"

	"workflow-automation/internal/codex"
)

func TestLatestApifoxOverviewRecoversLegacyEndpoints(t *testing.T) {
	messages := []codex.Message{
		{Role: "codex", Text: `WORKFLOW_EVENT: {"type":"apifox_updated","summary":"earlier"}`},
		{Role: "codex", Text: "| `GET /example` | Updated response |\n" +
			`WORKFLOW_EVENT: {"type":"apifox_updated","summary":"latest"}`},
		{Role: "user", Text: `WORKFLOW_EVENT: {"type":"apifox_updated","summary":"quoted"}`},
	}
	event, ok := latestApifoxOverview(messages)
	if !ok || event.Summary != "latest" {
		t.Fatalf("unexpected overview: %+v", event)
	}
	want := apifoxReleaseEndpoint{Method: "GET", Path: "/example", Summary: "Updated response"}
	if len(event.Endpoints) != 1 || event.Endpoints[0] != want {
		t.Fatalf("unexpected endpoints: %+v", event.Endpoints)
	}
}
