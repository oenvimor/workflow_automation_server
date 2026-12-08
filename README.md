# Codex Workflow Workbench

本机 Codex 开发工作流工作台，拆分为两个同级项目：本目录是 Go API 服务，`../workflow_automation_frontend` 是独立前端。后端使用 MySQL 保存八阶段流程状态、审批、风险及发布结果，通过本机 `codex app-server` 建立 Codex 会话。

## 代码结构

```text
cmd/main.go                程序入口与启动编排
internal/config/           环境变量和 .env 配置
internal/bootstrap/        数据、服务、控制器和路由依赖装配
internal/server/           HTTP 服务启动与优雅退出
internal/route/            路由注册，只绑定 URL 和控制器
internal/controller/       HTTP 请求解析、响应与错误映射
internal/service/          任务、审批与发布流程
internal/data/             数据访问接口与 MySQL 实现
internal/domain/            任务、审批、事件等领域模型
internal/codex/             本机 Codex app-server JSON-RPC 客户端
```

HTTP 请求依赖调用方向为 `route → controller → service → data`。进程启动由 `main → config → MySQL → bootstrap → server` 负责；配置读取、数据库连接、依赖装配和优雅退出分别位于独立目录。控制器不直接访问数据库，Codex 客户端由服务层调用。

## 启动后端

需要 Go 1.24+、MySQL 8+ 和已登录的 Codex CLI。创建本机数据库及其用户后：

```sh
cp .env.example .env
export MYSQL_DSN='workflow:password@tcp(127.0.0.1:3306)/workflow_automation?parseTime=true&charset=utf8mb4&collation=utf8mb4_unicode_ci'
export HTTP_ADDR='127.0.0.1:8787'
go install github.com/air-verse/air@latest
./scripts/dev.sh
```

`air` 会监听后端 Go 源码，代码改动后自动重新构建并重启服务。服务默认仅监听 `127.0.0.1:8787`，只提供 `/api/*` 接口，不再托管前端静态文件。首次启动只会创建缺失的表并应用版本化隐私迁移，不会删除任务或审批数据。

API 响应统一使用 `{ "code": "200", "data": {}, "msg": "", "detail": "" }` 外层格式；成功结果放在 `data` 中，错误信息放在 `msg` 中。状态接口把运行状态收在 `data.connections` 对象下。

## 启动前端

另开终端进入同级前端项目：

```sh
cd ../workflow_automation_frontend
npm install
npm run dev
```

浏览器打开 `http://127.0.0.1:5173`。Vite 将 `/api/*` 代理到 `http://127.0.0.1:8787`；如后端地址不同，可设置 `WORKFLOW_API_TARGET`。前端构建产物位于前端项目的 `dist/`，由独立静态服务器部署。

## 当前集成边界

- MySQL 是必需依赖；未配置或连接失败时进程明确报错，不切换到内存存储。
- MySQL 保存任务状态、审批意见、方案/Review/风险摘要、发布步骤结果及 Codex 会话 ID；不会保存会话正文、对话历史或上下文副本。页面需要展示对话时，按会话 ID 从 app-server 查询。升级时旧版 `user`/`codex` 事件正文会被摘要标记替代，保留事件记录和时间。
- 工作流阶段为 `plan → development → dev_review → code_review → risk_review → release → done`。Plan 阶段使用 app-server Plan collaboration mode 和只读 sandbox；开发/整改使用 workspace-write sandbox，Review 使用只读 sandbox。
- 工作流事件使用 Codex 回复中的结构化 `WORKFLOW_EVENT` 行推进。Plan 与开发审核阶段允许普通对话；自动阶段无事件时暂停，不自动放行。
- Apifox 更新由 Codex 会话使用本机 Apifox CLI 执行。工作台在 CLI 更新并回读验证后接收结构化成功事件。发布环境需预先安装并登录 CLI。
- Talkin 发布覆盖任务目录内的 `talkin_buddy` 和 `talkingo`。程序逐仓库执行 `git add .`，由只读 Codex CLI 根据暂存差异生成提交标题，再提交并推送开发分支、切换到 `dev`、合并、推送和切回原分支。远程开发分支前进时尝试 rebase。合并 `dev` 时发现冲突会立即交给 Codex 在合并工作区处理。程序确认仅修改冲突文件且全部已暂存后创建合并提交并继续推送。处理失败时可以重试。其他仓库仍按任务文件清单在独立工作区发布。
- 发布前可用 `WORKFLOW_RELEASE_SQL_CHECK_CMD` 和 `WORKFLOW_RELEASE_CONFIG_CHECK_CMD` 配置只读检查，分别校验目标环境中的迁移结果和服务配置。命令为 JSON 字符串数组，从任务仓库目录执行，每项限时 30 秒。已配置的检查失败会保留当前审核阶段，通过后才会开始 Apifox 或 Git 步骤。
- 构建与部署通过 `WORKFLOW_RELEASE_DEPLOY_CMD` 执行，可选的 `WORKFLOW_RELEASE_BUILD_CMD` 先执行一次独立构建。命令配置为 JSON 字符串数组，程序直接执行，不经过 shell。表单中填写的部署启动参数按原参数边界追加给部署命令。部署脚本负责把参数传递给服务并在 rollout 检查结束后返回。
- 已执行旧版 Git 节点的历史任务继续使用原有命令配置和步骤记录。

## 任务源代码管理

打开或创建任务后，左侧「源代码管理」自动扫描任务目录及其前 4 层子目录，识别普通 Git 仓库和 worktree；支持一个任务目录包含多个独立仓库。扫描跳过 `.git`、`node_modules`、`vendor` 和常见构建目录，最多访问 5000 个目录项、展示 32 个仓库，扫描受限时页面会提示。切换仓库后单独展示当前分支、上游关系、领先/落后提交数和改动文件。

- 文件按已暂存、工作区改动、未跟踪分组；点击打开差异窗口，已暂存和未暂存差异分别查看。未跟踪文本可预览，二进制文件显示说明，较大文本只预览前 2MB。
- 支持切换本地分支、跟踪远程分支、新建并切换分支、获取远程、`pull --ff-only`，以及将当前分支领先上游的提交推送到其上游。切换分支、拉取和推送均有确认提示；只有存在上游且本地有领先提交时才可推送。工作区有未提交改动时不执行切换或拉取。未首次提交的仓库可查看文件，但暂不支持分支切换或创建。
- Codex 正在执行或任务已归档时，分支操作禁用，文件状态和差异仍可查看。手动 Git 操作按仓库串行处理；页面约每 10 秒刷新状态，也可手动刷新重新扫描。
- 后端只接受任务目录范围内的相对仓库选择器，不接受任意外部仓库路径。不会自动暂存、提交、推送、重置文件或自动处理合并冲突。

任务接口使用固定路径。GET 使用 query，例如 `GET /api/tasks/detail?taskId=任务ID`，任务列表仍使用 `GET /api/tasks`。POST 的任务 ID 放到 JSON body，例如 `POST /api/tasks/stop` 提交 `{"taskId":"任务ID"}`。归档相关的 PATCH 和 DELETE 同样通过 JSON body 传入 `taskId` 或 `groupId`。

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| GET | `/api/tasks/git/repositories?taskId=任务ID` | 扫描，返回 `list` 和扫描是否受限的 `limited` |
| GET | `/api/tasks/git?taskId=任务ID&repository=backend` | 读取指定仓库状态，任务目录本身的仓库使用 `repository=.` |
| GET | `/api/tasks/git/diff?taskId=任务ID&repository=backend&path=app.go` | 返回 `staged`、`unstaged`、`content`、`binary`、`truncated` |
| POST | `/api/tasks/git` | JSON：`taskId`、`repository`、`operation`、可选 `branch` |

`operation` 可取 `checkout`（本地分支）、`track`（远程分支）、`create`（新建分支）、`fetch`、`pull`、`push`（推送到当前分支上游）。Git 操作不等待终端密码输入，错误会显示在源代码管理面板。

新建任务时，项目路径可通过本机目录选择器填写；目录选择器从用户主目录开始浏览，选中目录后将绝对路径填入任务表单。对应接口为 `GET /api/directories?path=/absolute/path`，省略 `path` 时返回用户主目录。
