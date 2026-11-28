package codex

import (
	"encoding/json"
	"strings"
)

// Step describes an observable action, never private reasoning content.
type Step struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Status  string `json:"status"`
	Command string `json:"command,omitempty"`
}

func stepFromItem(raw json.RawMessage, completed bool) (Step, bool) {
	var item struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Text    string `json:"text"`
		Phase   string `json:"phase"`
		Command string `json:"command"`
		Tool    string `json:"tool"`
		Server  string `json:"server"`
		Query   string `json:"query"`
		Status  string `json:"status"`
		Changes []struct {
			Path string `json:"path"`
		} `json:"changes"`
	}
	if json.Unmarshal(raw, &item) != nil || item.ID == "" {
		return Step{}, false
	}
	step := Step{ID: item.ID, Status: "running"}
	if completed {
		step.Status = "completed"
	}
	if item.Status == "failed" || item.Status == "declined" {
		step.Status = "failed"
	}
	switch item.Type {
	case "commandExecution":
		step.Command = item.Command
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
		step.Label = "调用工具：" + strings.Trim(item.Server+"/"+item.Tool, "/")
	case "webSearch":
		step.Label = "搜索：" + item.Query
	case "agentMessage":
		if item.Phase != "commentary" || !completed {
			return Step{}, false
		}
		step.Label = item.Text
	default:
		return Step{}, false
	}
	if len([]rune(step.Label)) > 2000 {
		step.Label = string([]rune(step.Label)[:2000]) + "…"
	}
	return step, true
}
