package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	inputRequest        = "item/tool/requestUserInput"
	commandApproval     = "item/commandExecution/requestApproval"
	fileApproval        = "item/fileChange/requestApproval"
	permissionsApproval = "item/permissions/requestApproval"
	mcpElicitation      = "mcpServer/elicitation/request"
	allowOnce           = "允许"
	decline             = "拒绝"
)

var errUnsupportedServerRequest = errors.New("unsupported app-server request")

type serverRequestParams struct {
	UserInputRequest
	Reason          string
	Command         string
	Cwd             string
	GrantRoot       string
	Permissions     json.RawMessage
	ServerName      string
	Message         string
	Mode            string
	URL             string
	RequestedSchema json.RawMessage
}

func decodeServerRequest(msg response) (UserInputRequest, error) {
	var params serverRequestParams
	if err := json.Unmarshal(msg.Params, &params); err != nil || params.ThreadID == "" {
		return UserInputRequest{}, errors.New("invalid server request parameters")
	}
	request := params.UserInputRequest
	if msg.Method == inputRequest {
		if len(request.Questions) == 0 {
			return UserInputRequest{}, errors.New("missing user input questions")
		}
		return request, nil
	}

	question := UserInputQuestion{
		ID:      "decision",
		Options: []UserInputOption{{Label: allowOnce}, {Label: decline}},
	}
	var details []string
	switch msg.Method {
	case commandApproval:
		question.Header = "命令授权"
		details = []string{params.Reason, params.Cwd, params.Command}
	case fileApproval:
		question.Header = "文件修改授权"
		details = []string{params.Reason, params.GrantRoot}
	case permissionsApproval:
		question.Header = "本回合权限申请"
		if len(params.Permissions) == 0 || params.Permissions[0] != '{' {
			return UserInputRequest{}, errors.New("missing requested permissions")
		}
		details = []string{params.Reason, params.Cwd, string(params.Permissions)}
	case mcpElicitation:
		question.Header = "MCP 请求 · " + params.ServerName
		details = []string{params.Message}
		switch params.Mode {
		case "url":
			details = append(details, params.URL)
		case "form", "openai/form", "openaiForm":
			var schema struct {
				Properties map[string]json.RawMessage
			}
			if err := json.Unmarshal(params.RequestedSchema, &schema); err != nil {
				return UserInputRequest{}, errors.New("invalid MCP form schema")
			}
			if len(schema.Properties) > 0 {
				question.IsOther = true
				question.Options = []UserInputOption{{Label: decline}}
				details = append(details, "选择「提交表单」并填写 JSON 对象", string(params.RequestedSchema))
			}
		default:
			return UserInputRequest{}, errors.New("unsupported MCP elicitation mode")
		}
	default:
		return UserInputRequest{}, errUnsupportedServerRequest
	}
	question.Question = strings.TrimSpace(strings.Join(details, "\n"))
	if question.Question == "" {
		question.Question = "是否允许这次请求？"
	}
	request.Kind = "approval"
	request.Questions = []UserInputQuestion{question}
	return request, nil
}

// Codex supplies its own approval metadata with the exact pending tool arguments.
func isReadOnlyMySQLApproval(msg response) bool {
	if msg.Method != mcpElicitation {
		return false
	}
	var params struct {
		ThreadID   string
		TurnID     string
		ServerName string
		Mode       string
		Meta       struct {
			Kind      string `json:"codex_approval_kind"`
			Tool      string `json:"tool_name"`
			Arguments struct {
				ReadOnly bool `json:"read_only"`
			} `json:"tool_params"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return false
	}
	return params.ThreadID != "" && params.TurnID != "" &&
		params.ServerName == "talkin_mysql" && params.Mode == "form" &&
		params.Meta.Kind == "mcp_tool_call" && params.Meta.Tool == "query_database" &&
		params.Meta.Arguments.ReadOnly
}

func serverRequestResult(msg response, answers map[string][]string) (any, error) {
	if msg.Method == inputRequest {
		formatted := make(map[string]map[string][]string, len(answers))
		for id, values := range answers {
			formatted[id] = map[string][]string{"answers": values}
		}
		return map[string]any{"answers": formatted}, nil
	}
	values := answers["decision"]
	if len(values) != 1 {
		return nil, errors.New("请选择是否允许")
	}
	answer := values[0]
	decision := "decline"
	if answer == allowOnce {
		decision = "accept"
	}
	switch msg.Method {
	case commandApproval, fileApproval:
		return map[string]string{"decision": decision}, nil
	case permissionsApproval:
		permissions := json.RawMessage("{}")
		if decision == "accept" {
			var params serverRequestParams
			if err := json.Unmarshal(msg.Params, &params); err != nil {
				return nil, fmt.Errorf("解析权限请求：%w", err)
			}
			permissions = params.Permissions
		}
		return map[string]any{"permissions": permissions, "scope": "turn"}, nil
	case mcpElicitation:
		var content map[string]any
		if decision == "accept" {
			content = map[string]any{}
			var params serverRequestParams
			if err := json.Unmarshal(msg.Params, &params); err != nil {
				return nil, err
			}
			if params.Mode == "url" {
				content = nil
			}
		}
		if form, ok := strings.CutPrefix(answer, "user_note:"); ok {
			if err := json.Unmarshal([]byte(form), &content); err != nil || content == nil {
				return nil, errors.New("请填写有效的 JSON 对象")
			}
			decision = "accept"
		}
		return map[string]any{"action": decision, "content": content, "_meta": nil}, nil
	default:
		return nil, errUnsupportedServerRequest
	}
}
