# shadcn/ui MCP 接入说明

## Codex 配置

在 Codex 用户配置 `~/.codex/config.toml` 中加入：

```toml
[mcp_servers.shadcn]
command = "npx"
args = ["shadcn@latest", "mcp"]
```

保存后重启 Codex，使 MCP 服务加载。首次启动需要 Node.js/npm 与 registry 网络访问。

## 本项目状态

- 已将 shadcn MCP 加入用户级 Codex 配置，并通过 MCP `initialize` 与 `tools/list` 握手，确认服务可启动且暴露组件检索、查看和添加命令等工具。
- Codex 需要重启后，交互会话才会加载新配置中的 MCP 工具。
- 当前仓库只有需求和 UI 设计文档，尚无 React 前端、Tailwind 配置或 `components.json`。shadcn MCP 的 registry 浏览/搜索工具需要项目先有 `components.json`；组件接入工作应在前端项目初始化后继续。
- 标准 shadcn registry 不需要额外 registry 配置；如接入私有 registry，再单独配置 `components.json` 和本机环境变量。

## 来源

- [shadcn/ui MCP Server](https://ui.shadcn.com/docs/mcp)
