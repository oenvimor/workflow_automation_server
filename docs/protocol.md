# 工作流协议规范

> 本文定义工作台与 Codex 之间的结构化信号契约，以及工作台的阶段状态机。它是 REQUIREMENTS.md 第 5、6 节通向 `internal/service/protocol.go`、`internal/service/workflow.go`（`handleTurn`）与发布执行器的桥梁。字段为草案；标注「待验证」处需按本机 Codex 版本确认。

## 1. 阶段模型

| 阶段 key | 中文 | 进入方式 | 离开方式 |
|---|---|---|---|
| `plan` | Plan 讨论 | 创建任务 | 用户「确认并开发」 |
| `development` | 开发阶段 | 用户「确认并开发」 | Codex 发出 `development_complete` |
| `dev_review` | 开发结果审核 | 收到 `development_complete` 或 `fix_complete` | 用户「验收」 |
| `code_review` | 自动 Code Review | 用户「验收」 | Codex 发出 `review_complete` |
| `risk_review` | 风险审核 | 收到 `review_complete` | 用户「确认风险」或「整改」 |
| `release` | 自动发布 | 用户「确认风险」 | 全部步骤成功或某步失败 |
| `done` | 完成 | 发布成功 | — |

阶段流转（整改循环已包含在内）：

```text
创建 → plan（讨论 → 给出方案 → 确认或要求修改）──确认并开发──▶ development
development ──development_complete──▶ dev_review ──验收──▶ code_review
        ▲                                 ▲                   │
        │                          fix_complete        review_complete
        │                                 │                   ▼
        └──────────────整改（Codex 修复）◀──risk_review ◀───────┘
                                            │ 确认风险
                                            ▼
                                          release ──成功──▶ done
```

## 2. WORKFLOW_EVENT（Codex → 工作台）

Codex 每轮在回复末尾输出**恰好一行**：

```text
WORKFLOW_EVENT: <json>
```

工作台解析该行推进状态；字段用 camelCase。事件类型即 `json.type`。

### 2.1 plan_ready

```json
{"type":"plan_ready","summary":"最终方案摘要","apiChange":true}
```

- `summary`：方案摘要，作为「方案审核」展示内容与开发依据。
- `apiChange`：方案阶段的接口变更预判，发布以实际开发或修复完成时的申报为准。

### 2.2 development_complete

```json
{"type":"development_complete","summary":"开发总结","apiChange":true,"changes":[{"file":"src/x.go","summary":"修改说明"}]}
```

- `changes`：代码改动列表。
- `apiChange`：`development_complete` 和 `fix_complete` 必须显式提供布尔值，按本轮待发布的全部实际改动判断。已有接口的请求或响应字段变更也应标记为 `true`。缺失时留在开发阶段并请求重新提交。

### 2.3 review_complete

```json
{"type":"review_complete","summary":"评审结论","checks":["测试通过"],"risks":[
  {"id":"r1","category":"security","title":"标题","location":"src/x.go:12","impact":"影响","suggestion":"建议处置"}
]}
```

- `checks`：通过的检查/测试结果。
- `risks`：风险项列表，逐项需用户决策。

### 2.4 fix_complete

```json
{"type":"fix_complete","summary":"整改完成说明"}
```

- 用户要求整改、Codex 完成修复后发出；工作台收到后回到 `dev_review`。

### 2.5 apifox_updated

```json
{"type":"apifox_updated","summary":"Apifox 文档更新说明"}
```

- 发布阶段「更新 Apifox 文档」步骤由 Codex 经其 MCP 执行，成功后发出。

## 3. 风险项 schema

```json
{"id":"r1","category":"security","title":"...","location":"...","impact":"...","suggestion":"..."}
```

- `id`：稳定标识，工作台据此跟踪逐项接受/整改。
- `category`：`bug` | `business_risk` | `performance` | `compatibility` | `security` | `other`。

## 4. 门禁与用户动作（工作台 API，非 Codex 事件）

### 4.1 方案确认（plan）

- `approve`：确认并开发。保存通过方案，进入 `development`。
- `request_changes`：要求修改。带意见继续同一 `plan` 阶段并生成新版方案。

### 4.2 开发结果审核（dev_review）

- 自由消息：继续与 Codex 沟通；Codex 修改后仍留在 `dev_review`。
- `accept`：验收。进入 `code_review`。

### 4.3 风险审核（risk_review）

- 逐项 `accept`：接受某风险。
- 逐项 `fix`：整改某风险（带意见），交给 Codex 修复；经 `fix_complete` 回到 `dev_review`。
- `confirm`：确认风险。仅当不存在「待整改」风险时允许，进入 `release`。

## 5. 各阶段 prompt 契约（工作台 → Codex）

工作台按阶段向 Codex 发送指令。所有阶段都附加共通约束，然后叠加阶段指令，最后附上用户输入或评审意见。

**共通约束（base）**：

- 遵循仓库中适用的 AGENTS.md 指令。
- 除 `development`、整改与发布阶段外，不得修改文件。
- 最终回复末尾输出**恰好一行** `WORKFLOW_EVENT: ...`；事件字段只放简洁摘要，不塞会话正文。

**各阶段指令与期望事件**：

| 阶段/场景 | 指令要点 | 期望事件 |
|---|---|---|
| `plan` | 只读分析代码/业务/文档/需求，与用户多轮澄清，形成方案，不修改文件 | 方案成熟后输出 `plan_ready` |
| `development` | 按审核通过的方案实现，完成必要测试与验证 | `development_complete` |
| `code_review` | 审查当前代码变更，输出结构化评审与风险 | `review_complete` |
| 整改 | 按用户意见修复指定风险 | `fix_complete` |
| 发布·Apifox | 更新 Apifox 文档并核对 | `apifox_updated` |

`plan` 与 `dev_review` 为对话式阶段：普通消息不推进阶段，只有结构化事件（或门禁动作）才推进。

Plan 阶段收到 app-server 的 `item/tool/requestUserInput` 时，工作台将问题与选项通过会话 SSE 转发到前端；前端提交的答案通过 `POST /api/tasks/user-input`（JSON body 包含 `taskId`、`requestId`、`answers`）回传为原 JSON-RPC 请求响应，Codex 随后继续当前 Plan 回合。

## 6. 无结构化信号时的处理（按阶段）

Codex 每轮结束后，工作台检查是否解析到 `WORKFLOW_EVENT`；若没有，按阶段决定：

| 阶段 | 无信号时的处理 |
|---|---|
| `plan` | 视为一次普通对话回复，停留 `plan`，不推进 |
| `dev_review` | 视为一次普通对话回复，停留 `dev_review`，不推进 |
| `development` | 视为异常：记录错误，进入 `needs_review`（等待检查），不自动放行 |
| `code_review` | 视为异常：记录错误，进入 `needs_review` |
| 整改中 | 视为异常：记录错误，进入 `needs_review` |
| 发布·Apifox | 视为异常：该步骤记为失败，暂停发布 |

> 与现有 `handleTurn` 的差异：当前实现把「无法解析事件」一律置为 `needs_review`；新协议要求按阶段区分，避免对话式阶段被误判为异常。

## 7. Plan 模式接入

- `thread/start` 使用 `sandbox: "read-only"`；Plan turn 通过 `turn/start.collaborationMode.mode = "plan"` 设置模式，并通过 `sandboxPolicy.type = "readOnly"` 限制文件访问。
- 客户端先以 `model/list` 选择本机默认模型，为 collaboration mode 的 `settings.model` 提供值。迭代环境的所有 turn 使用 `sandboxPolicy.type = "dangerFullAccess"` 和 `approvalPolicy = "never"`。Plan 和 Code Review 的只读约束由阶段指令表达。
- 以上字段已根据本机 `codex-cli 0.167.0` 生成的 app-server JSON Schema 实现。仍需在真实 Codex 会话中验收模式切换与权限行为；prompt 中的只读/可写约束作为补充。

## 8. 发布步骤执行（工作台侧）

`release` 阶段由工作台编排执行，除 Apifox 更新外不经 Codex。步骤顺序：

1. `update_apifox`：更新 Apifox 文档（`apiChange` 为 false 时跳过）；由 Codex 经 MCP 执行，成功返回 `apifox_updated`。
2. `git_commit`：按既定 Git 流程提交。
3. `git_push`：推送远程。
4. `git_merge`：分支合并。
5. `build`：构建。
6. `deploy`：部署。
7. `notify`：钉钉通知。

每步记录：`{ id, name, status, startedAt, finishedAt, error }`，`status` ∈ `pending | running | success | failed | skipped`。

- 任一步 `failed`：记录错误并暂停后续步骤，`release` 保持失败态，等待人工介入；不自动重试或跳过。
- 具体命令/脚本/凭证（git 流程、构建/部署命令、钉钉 Webhook）由本机安全配置提供，**待确认**（见 REQUIREMENTS.md 第 9 节）。

## 9. 持久化映射

以下信号写入 MySQL（字段名为示意，具体 schema 实现阶段确定）：

| 信号/动作 | 持久化内容 |
|---|---|
| `plan_ready` + `approve` | 通过方案摘要、`apiChange` 标记 |
| `development_complete` | 开发总结、代码改动列表 |
| `review_complete` | 评审结论、checks、风险列表 |
| 逐项 `accept`/`fix` | 每项风险的状态与意见 |
| `fix_complete` | 整改完成说明 |
| 发布各步 | 每步状态与结果 |
| `done` | 汇总后的完整任务报告 |

会话正文与对话历史不入 MySQL（见 REQUIREMENTS.md 6.8）。

## 10. 待验证项

- 在真实 Codex 会话中验收 app-server Plan 模式和 sandbox 权限切换；「涉及 API 变更」由 Codex `plan_ready.apiChange` 标记，仍需结合实际任务验证。
- `review_complete` 风险字段（category 取值、location 粒度）是否足够支撑逐项决策。
- 发布各步的确切命令/脚本与凭证配置。
- 会话恢复（`thread/resume`）是否需重新带 `approvalPolicy`/`sandbox`/Plan 模式参数。
