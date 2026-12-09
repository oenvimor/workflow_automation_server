package codex

import (
	"context"
	"encoding/json"
	"time"
)

// CheckConnections checks the session API and discovers tools on each requested MCP server.
func CheckConnections(ctx context.Context, servers ...string) (bool, map[string]bool) {
	available := make(map[string]bool, len(servers))
	p, err := newProcess()
	if err != nil {
		return false, available
	}
	defer p.close()

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, sessionErr := p.requestContext(ctx, "thread/list", map[string]int{"limit": 1})

	type serverStatus struct {
		name      string
		available bool
	}
	results := make(chan serverStatus, len(servers))
	for _, name := range servers {
		go func(name string) {
			raw, err := p.requestContext(ctx, "mcpServerStatus/list", map[string]string{
				"serverName": name,
				"detail":     "toolsAndAuthOnly",
			})
			var status struct {
				Data []struct {
					Name       string                     `json:"name"`
					Tools      map[string]json.RawMessage `json:"tools"`
					ToolsError *string                    `json:"toolsError"`
				} `json:"data"`
			}
			if err == nil && json.Unmarshal(raw, &status) == nil {
				for _, server := range status.Data {
					if server.Name == name && server.ToolsError == nil && len(server.Tools) > 0 {
						results <- serverStatus{name, true}
						return
					}
				}
			}
			results <- serverStatus{name, false}
		}(name)
	}
	for range servers {
		result := <-results
		available[result.name] = result.available
	}
	return sessionErr == nil, available
}
