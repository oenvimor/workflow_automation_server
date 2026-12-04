package codex

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Step describes an observable action, never private reasoning content.
type Step struct {
	Kind      string   `json:"kind,omitempty"`
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Status    string   `json:"status"`
	Command   string   `json:"command,omitempty"`
	ReadPaths []string `json:"readPaths,omitempty"`
	Arguments string   `json:"arguments,omitempty"`
	Output    string   `json:"output,omitempty"`
	Error     string   `json:"error,omitempty"`
	ExitCode  *int     `json:"exitCode,omitempty"`
}

func stepFromItem(raw json.RawMessage, completed bool) (Step, bool) {
	var item struct {
		ID             string `json:"id"`
		Type           string `json:"type"`
		Command        string `json:"command"`
		CommandActions []struct {
			Type string `json:"type"`
			Path string `json:"path"`
			Name string `json:"name"`
		} `json:"commandActions"`
		AggregatedOutput string          `json:"aggregatedOutput"`
		Arguments        json.RawMessage `json:"arguments"`
		Result           json.RawMessage `json:"result"`
		ContentItems     json.RawMessage `json:"contentItems"`
		Error            json.RawMessage `json:"error"`
		ExitCode         *int            `json:"exitCode"`
		Success          *bool           `json:"success"`
		Namespace        string          `json:"namespace"`
		Tool             string          `json:"tool"`
		Server           string          `json:"server"`
		Query            string          `json:"query"`
		Status           string          `json:"status"`
		Changes          []struct {
			Path string `json:"path"`
		} `json:"changes"`
	}
	if json.Unmarshal(raw, &item) != nil || item.ID == "" {
		return Step{}, false
	}
	step := Step{ID: item.ID, Kind: item.Type, Status: "running"}
	if completed || item.Status == "completed" {
		step.Status = "completed"
	}
	if item.Status == "failed" || item.Status == "declined" || (item.ExitCode != nil && *item.ExitCode != 0) || (item.Success != nil && !*item.Success) {
		step.Status = "failed"
	}
	switch item.Type {
	case "commandExecution":
		step.Command = item.Command
		// A mixed command stays a terminal step. Only use the book icon for
		// commands the app server identifies entirely as file reads.
		for _, action := range item.CommandActions {
			path := action.Path
			if path == "" {
				path = action.Name
			}
			if action.Type != "read" || path == "" {
				step.ReadPaths = nil
				break
			}
			step.ReadPaths = append(step.ReadPaths, path)
		}
		step.Output = limitStepOutput(item.AggregatedOutput)
		step.ExitCode = item.ExitCode
		preview := strings.Join(strings.Fields(item.Command), " ")
		if len([]rune(preview)) > 80 {
			preview = string([]rune(preview)[:80]) + "…"
		}
		step.Label = "执行命令：" + preview
	case "fileChange":
		paths := []string{}
		for _, change := range item.Changes {
			paths = append(paths, change.Path)
		}
		step.Label = "修改文件：" + strings.Join(paths, "、")
	case "mcpToolCall", "dynamicToolCall":
		server := item.Server
		if server == "" {
			server = item.Namespace
		}
		step.Label = "调用工具：" + strings.Trim(server+"/"+item.Tool, "/")
		step.Arguments = stepJSON(item.Arguments)
		step.Output = stepJSON(item.Result)
		if item.Type == "dynamicToolCall" {
			step.Output = stepJSON(item.ContentItems)
		}
		step.Error = stepJSON(item.Error)
	case "webSearch":
		step.Label = "搜索：" + item.Query
	default:
		return Step{}, false
	}
	if len([]rune(step.Label)) > 2000 {
		step.Label = string([]rune(step.Label)[:2000]) + "…"
	}
	return step, true
}

func stepJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return limitStepOutput(string(raw))
}

func limitStepOutput(value string) string {
	const maxBytes = 64 << 10
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end] + "\n…（详情超过 64 KiB，已截断）"
}
