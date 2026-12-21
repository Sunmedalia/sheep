<div align="center">

# Sheep

<p align="center">
  <img src="desktop/assets/icon.png" alt="Sheep" width="128" />
</p>

独立的 macOS 多 Agent 桌面工作台客户端（基于 Wails v3 + React），内置多 Agent 并行、真实 PTY 终端、多文件 Diff 审阅与 Git Worktree 隔离。

## 快速开始（Sheep 桌面客户端）

```sh
# 构建前端并打包签名 build/bin/Sheep.app
make build-desktop

# 启动 Sheep.app
make run-desktop
```

> 说明：Sheep 默认继续兼容读取 `~/.config/dodo` / `~/Library/Application Support/dodo` 配置目录与 `.dodo/` 项目配置，可直接沿用已有的 Provider、API Key 与模型设置。

---

*以下为底层引擎参考文档：*

[![Release](https://img.shields.io/github/v/release/Sunmedalia/dodo?color=2563EB)](https://github.com/Sunmedalia/dodo/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-64748B)](#快速开始)
[![CGO](https://img.shields.io/badge/CGO-free-2E8B57)](#快速开始)

[快速开始](#快速开始) · [核心能力](#核心能力) · [快捷键](#快捷键速查) · [Agent](#原生-agent) · [Agent 群聊](#agent-群聊与-group-mcp) · [多项目控制台](#多项目控制台) · [多 Agent 编排](#多-agent-编排) · [Agent Skills](#agent-skills) · [`dodo mux`](#dodo-mux) · [配置](#配置) · [使用指南](docs/usage.md)

</div>

---

<p align="center">
  <img src="docs/images/workbench-v2.svg" alt="dodo 工作台" width="860" />
</p>

上图为 v0.1.11 在 136 × 32 模拟终端渲染的示例会话（三视图侧栏、双面板分屏与底部状态栏）。[查看改版前的同一场景](docs/images/workbench-before.svg)

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/sidebar-agents.svg" alt="Agents 侧栏按状态排序与权限提醒" /><br />
      <sub><strong>Agents 视图</strong>：按待审批 → 运行中 → 空闲排序，顶部与底栏同步提示权限请求</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/menu-unified.svg" alt="统一分组 Menu 菜单与跨项目提醒" /><br />
      <sub><strong>分组 Menu ▴</strong>：<code>Panes / Create / Workbench</code> 分组、动态快捷键、恢复隐藏面板与跨项目提醒</sub>
    </td>
  </tr>
</table>

**dodo** 把多个 AI Agent、真实终端、代码改动审阅与 Git Worktree 收进同一个终端界面。它以 **纯 Go、零 CGO、单二进制** 交付，在 macOS、Linux、Windows 上开箱即用。

## 为什么是 dodo

- **并行而不混乱**：每个 Workspace 都有独立的分支、终端目录与 Diff 基线，多个 Agent 同时工作互不干扰。
- **自带 Agent，也能编排外部 CLI**：内置 `dodo` Agent，同时可在真实 PTY 终端中并行运行 Claude Code、Codex、Gemini CLI 等外部 Agent 并通过 `dodo hook` 桥接实时状态与审阅体验。
- **改动可控**：每一处 Agent 或 Git 改动都经过逐 Hunk / 逐文件的审阅，接受或拒绝由你决定。
- **可脚本化**：`dodo mux` 提供类 tmux 的命令行接口，方便自动化与 Agent 之间的协作。

## 快速开始

在终端中运行对应的命令，按提示选择是否配置 PATH 和安装 Agent Skill。

**macOS / Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh
```

**Windows x64（PowerShell）**

```powershell
irm https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.ps1 | iex
```

安装后重新打开终端，在项目目录运行 `dodo .` 启动工作台。[安装指南](docs/usage.md#安装与升级)

首次打开空白 Agent 面板，用 `↑/↓` 选择已安装的 Claude Code、Codex、Gemini CLI 或 Terminal，按 `Enter` 在新 Tab 中启动。也可以直接输入，使用内置 Agent。外部 CLI 使用各自的登录和配置。

按 `Ctrl+K` 搜索 **Toggle Zen Mode** 进入专注模式，再次执行即可恢复。原版暖色主题可以在 **Switch Theme** 中选择 `dodo-classic`。

## 核心能力

| 能力 | 说明 |
|---|---|
| **三层工作台与拖拽分屏** | **Workspace → Tab → Pane**：左侧支持 **`Spaces` / `Agents` / `Groups` 三视图侧栏**（`Ctrl+B` 折叠）——顶行一键标签切换（带实时状态徽标）+ 上下文快捷按钮（`⊞`/`⊟`、`⌕`、`+`），窄宽自动降级下拉；行首 `▸`/`▾` 折叠与防误触仅聚焦 `×`；悬停滚轮与交互式滚动条；底部自适应多按钮操作坞；智能点击焦点分流与拖拽预览停靠/分屏 |
| **统一分组 `Menu ▴` 菜单** | 底栏菜单分为 **`Panes` / `Create` / `Workbench`** 三组并动态显示真实快捷键；统一 `Agent` / `Files` / `Diff` / `Term` / `Inbox` / `Groups` / `Settings` / `Floating Term` 开关与返回语义；内置 `Restore Hidden`、`+ Space`、`Switch Project`（侧栏折叠后仍可切换并显示跨项目提醒）、`Tasks`、`Layout Presets` 与 `Switch Theme` |
| **隐藏保活** | 再按一次面板快捷键只是**隐藏**：终端进程、滚动与选中状态全部保留，再按原位恢复；只有 `Alt+W` 或面板 `×` 才真正关闭 |
| **统一快捷键** | Modal → 全局 `Alt+…` → 面板局部键三层路由，所有面板零冲突；`Ctrl+Space` 作为 tmux 风格前缀兜底 |
| **内置 `dodo` Agent** | 纯 Go Agent Harness，支持 Anthropic / OpenAI / Gemini / DeepSeek / Ollama，内联权限审批、`@file` 与 `/cmd` 补全、检查点回滚、多轮工具调用实时进度与 `CTX`/`CACHE` 状态栏 |
| **外部 CLI 桥接与 Inbox** | 在 PTY 终端中运行 Claude Code、Codex、Gemini CLI、Cursor、AGY、Pi、OpenCode 等，通过 `dodo hook` 与 `dodo inbox` 实时同步状态、隔离投递、权限提醒与跨 Harness 协作 |
| **Agent 群聊与 Group MCP** | 按 `Alt+G` 加入或创建讨论，支持并行/顺序/独立评审、`/council` 与 `/critique` 匿名交叉互评、`@file:L1-L2` 代码引用、`/decision` 置顶决策、`/presets` 预设、`/archive` 归档、时间线搜索分页、`/task` Worktree 结果回传与内置 **`dodo mcp group`**。参见[群聊指南](docs/groups.md)与[Group MCP 桥接](docs/group-mcp.md) |
| **多 Agent 任务编排** | `dodo run` / `task` / `worker` / `gate` / `workflow` 支持持久化 Run、任务 DAG 依赖、决策门、Worktree 集成以及定时/CI 触发工作流 |
| **多文件 Diff 审阅** | 逐 Hunk（`a`/`r`）或逐文件（`A`/`R`）接受或拒绝改动，支持 Unified 与 Side-by-Side（`v`） |
| **只读代码预览** | 轻量语法高亮，`v` 选行后按 `Enter` 或 `@` 即可把 `@path:L1-L2` 插入 Agent 输入框 |
| **Git Worktree 隔离** | `Alt+N` 一键创建共享目录或独立 Worktree 的 Workspace，分支、终端与 Diff 基线完全隔离 |
| **守护进程与 `dodo mux`** | macOS / Linux 默认由后台守护进程保活；`dodo mux` 可控制分屏、发送按键、捕获输出、等待条件并执行命令 |
| **主题** | 按 `Ctrl+K` → **Switch Theme** 预览 [Dodo Dark、Mint、Iris、Frost](docs/images/themes.png)、Tokyo Night、Catppuccin Mocha 和 GitHub Light，也可选择 Auto、Terminal Default 或自定义主题 |

## 快捷键速查

全局快捷键在任何面板（包括终端 PTY 与 Agent 输入框）中均一致生效。若终端未把 Option 映射为 Alt，可使用 `Ctrl+Space` 前缀等价触发。

**Workspace 与 Tab**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Alt+1..9` | `Ctrl+Space 1..9` | 切换到第 1–9 个 Workspace |
| `Alt+N` | `Ctrl+Space c` | 新建 Workspace（共享目录或 Git Worktree） |
| `Alt+Shift+N` | `Ctrl+Space +` | 在当前 Workspace 新建 Tab |
| `Alt+,` / `Alt+.` | `Ctrl+Space ,` / `.` | 上一个 / 下一个 Tab |
| `Alt+Shift+W` | `Ctrl+Space &` | 关闭当前 Tab（有运行中进程时确认） |
| `Ctrl+B` | `Ctrl+Space b` | 折叠 / 展开 Workspace 列表 |

**面板**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Alt+A` | `Ctrl+Space a` | 聚焦 Agent 主面板 |
| `Alt+T` | `Ctrl+Space t` | 打开 / 聚焦 / 隐藏 Terminal 副面板 |
| `Alt+D` | `Ctrl+Space d` | 打开 / 聚焦 / 隐藏 Diff 审阅面板 |
| `Alt+F` | `Ctrl+Space f` | 打开 / 聚焦 / 隐藏 Files 只读预览 |
| `Alt+I` | `Ctrl+Space i` | 打开 / 切换 Agent Inbox |
| `Alt+G` | `Ctrl+Space Shift+G` | 打开 / 切换 Agent 群聊 |
| `Alt+Space` | `Ctrl+Space Shift+P` | 开关悬浮终端（Floating Scratchpad） |
| `Alt+h/j/k/l` | `Ctrl+Space h/j/k/l` | 在可见面板与侧栏之间切换焦点 |
| `Alt+Z` | `Ctrl+Space z` | 放大 / 还原当前面板 |
| `Alt+V` / `Alt+S` | `Ctrl+Space v` / `s` | 向右 / 向下分屏 |
| `Alt+W` | `Ctrl+Space x` | 关闭当前面板（有运行中进程时确认，可改为隐藏） |
| `Alt+P` | `Ctrl+Space p` | 跳转到待审批的 Permission 请求 |

**侧边栏导航**（焦点位于侧边栏时）

| 快捷键 | 功能 |
|---|---|
| `Tab` / `Shift+Tab` | 循环切换 `Spaces` / `Agents` / `Groups` 视图 |
| `j` / `k`、`g` / `Shift+G`、`PgUp` / `PgDn` | 移动光标、跳至首/尾、翻页 |
| `Space` / `h` / `l` | 展开 / 折叠树节点（在非 Spaces 视图按 `h` 切回上一视图） |
| `/` | 按当前视图快速检索（跳转 Pane / 查找 Agent / 切换 Group） |
| `n` / `t` / `r` / `x` | 新建（空间/Tab/群组）、新建 Tab、重命名（Groups 编辑主题）、关闭或删除 |
| `a` | 在 `Groups` 视图切换显示已归档群组 |

**其他**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Ctrl+K` / `F1` | `Ctrl+Space :` | 打开统一 Command Palette |
| `Ctrl+P` | `Ctrl+Space o` | Quick Open 文件（只读预览） |
| `Ctrl+Space m` / `e` / `y` | — | 搜索切换项目 / 轮换到上一个或下一个运行中项目 |
| `Ctrl+Space g` | — | 锁定 / 解锁终端按键透传 |
| `Ctrl+Q` | `Ctrl+Space q` | Detach 守护进程（前台模式下退出） |

## 原生 Agent

内置 `dodo` Agent 面向日常开发的完整循环：读代码、改代码、跑验证、等待审批。

- **随时调整**：执行中按 `Enter` 修改当前任务，尚未启动的工具会被跳过；`Ctrl+G` 把消息排到当前任务结束后执行；`Ctrl+C` 中断任务，未送达的消息回到输入框。
- **思考链与推理强度**：`/effort [off|low|medium|high|max]` 设置推理强度；`/thinking [stream_collapse|expanded|collapsed|hidden]` 设置展示方式；`Ctrl+O` 一键展开或折叠最近的思考块。
- **引用文件**：输入 `@main.go:L10-L30` 或 `@"my file.go":L12`。每条消息最多 8 个引用、每个最多 300 行、正文总预算 32 KiB，并受路径与敏感文件策略约束。
- **模式**：按 `Tab` 循环切换 `auto` / `plan` / `ask` / `bypass`。`auto` 自动执行日常开发命令，对高危命令和涉及工作区外路径的命令请求确认。`bypass` 跳过命令和文件操作的审批，包括高危命令、敏感文件和工作区外路径。
- **模型与配置**。输入 `/config` 打开设置，选择 **Providers → Add Provider**，填写名称、API 协议、Base URL 和密钥。保存后可手动输入模型 ID，或按 `f` 获取远程列表，勾选后选择 **Save Selected**。使用 `/model` 切换模型并保留会话。
- **验证提醒**：编辑文件后若未检测到后续的测试、构建或静态检查，工作台会提醒模型一次。

## 常用命令

```sh
dodo .                                 # 启动工作台（macOS/Linux 默认由守护进程保活）
dodo --no-daemon .                     # 前台运行，不启用守护进程
dodo --list-daemons                    # 查看运行中的守护进程
dodo --kill-daemon .                   # 停止当前目录的守护进程
dodo --doctor                          # 检查工具链与内置 dodo Agent
dodo --agent-run "explain main.go"     # 无头运行内置 dodo
```

## 多项目控制台

在 macOS 或 Linux 的本地工作台点击底栏 **Menu → + Project** 并输入另一个项目的目录（支持同级目录浏览、Tab 补全与即时校验）。侧栏展开时点击**左上角项目下拉按钮**即可切换（附带其他项目的待审批/错误/运行提醒徽标）；侧栏收起时可通过底栏 **Menu → Switch Project**（同样展示跨项目提醒徽标）切换，也可以随时按 `Ctrl+Space m` 搜索、`Ctrl+Space e` / `y` 轮换。每个项目保留自己的 daemon，切换后原项目的终端和 Agent 继续运行。参见[多项目切换](docs/usage.md#多项目切换)。

## Agent 群聊与 Group MCP

<p align="center">
  <img src="docs/images/group-chat.svg" alt="dodo Agent 群聊与成员侧栏" width="860" />
</p>

<p align="center"><sub>左侧 <code>Groups</code> 侧栏、中间 <code>#arch-review</code> 讨论与置顶决策、右侧在线成员 <code>Members</code> 栏</sub></p>

按 `Alt+G` 打开多 Agent 群聊，使用 `/add` 接入内置 `dodo` Agent、已安装的外部 CLI 或运行中的 Pane：

- **协作与评审**：支持 `parallel`、`sequential` 与 `independent` 三种派发模式，提供 `/council` 与 `/critique` 匿名交叉互评、`/summarize` 按轮汇总、`/decision` 置顶关键决策、`/task` 派生独立 Git Worktree 任务并回传结果。
- **上下文与生命周期**：消息支持 `@file:L1-L2` 代码引用附件（含敏感路径过滤）；成员关闭后保留模型/思考深度/角色配置支持一键重开；提供 `/presets` 群组预设、成员热编辑、`/archive` 归档恢复（侧栏按 `a` 切换）以及时间线分页、搜索与消息操作。
- **内置 Group MCP（`dodo mcp group`）**：零外部依赖的本地 stdio MCP 桥接，暴露 `group_reply`、`group_read`、`group_members`、`group_decisions`、`group_round`、`group_search` 工具。运行时按 `$DODO_PANE_UID` 严格隔离成员身份，并在独立盲审/匿名互评期间自动禁用读工具。通过 `dodo mcp print-config --client claude|codex|gemini|cursor|opencode` 可一键生成客户端配置。

详见[群聊指南](docs/groups.md)、[群聊 Agent 启动选项](docs/group-agents.md)与[Group MCP 桥接](docs/group-mcp.md)。

## 多 Agent 编排

运行 `dodo mux start .`，再用 `dodo worker start --agent codex --task "检查最近一次提交" --json` 派遣独立 Worker。按 `Ctrl+K` 搜索 **Tasks** 查看进度、处理决策或跳转到终端。参见[编排指南](docs/orchestration.md)和[并行审阅示例](.dodo/workflows/review.yaml)。

## Agent Skills

Dodo 原生 Agent 随二进制内置六个技能，按需加载，无需复制到项目目录。

| 调用示例 | 用途与依赖 |
|---|---|
| `/skill web-search 查找 Go 最新稳定版的发布说明` | 通过 Bing 或 DuckDuckGo 找资料，读取原文并附来源。 |
| `/skill web-fetch 总结 https://go.dev/doc/` | 提取公开网页正文，也可读取纯文本、Markdown 和 JSON。 |
| `/skill docs-search 查 Go 1.26 的 net/http 超时设置` | 按依赖版本查官方文档，可选用已连接的 Context7。 |
| `/skill agent-browser 检查页面的交互流程` | 通过已连接的浏览器工具或已安装的 agent-browser CLI 操作动态页面。 |
| `/skill deep-research 对比 Go 和 Rust 的跨平台编译支持` | 检索多份资料、交叉核对并标注出处。 |
| `/skill find-skills 推荐适合 Go 项目的测试技能` | 优先查本地技能，可联网查询 skills.sh、比较候选。不会因查询自动安装。 |

同名的项目、用户或额外目录技能优先。可在 `nativeAgent.skills.disabled` 中按 ID 禁用，例如 `["web-search", "find-skills"]`。禁用同样适用于同名的外部技能。

### 原生联网工具

原生 `web_search` 和 `web_fetch` 无需 API Key 或外部 CLI。在 **Settings → Safety → Native Web Tools** 中可以关闭这两个工具。关闭时会取消主 Agent 和子 Agent 正在执行的原生联网请求，并停止后续搜索源切换。关闭后即使在 bypass 模式下也无法调用这两个工具。这个设置不控制其他程序、Shell 或外部 MCP 的网络访问。单独禁用技能只会隐藏对应技能。

以下字段可放在 `nativeAgent.web` 下。

| 字段 | 默认值 | 说明 |
|---|---|---|
| `enabled` | `true` | 控制两个原生联网工具。 |
| `searchProvider` | `"auto"` | 先查询 Bing，请求失败或无可用结果时会把相同关键词发送给 DuckDuckGo。配置 `"bing"` 或 `"duckduckgo"` 可固定单一来源。 |
| `requirePermission` | `false` | 此项或 `nativeAgent.requireCommandPermission` 开启时，非 bypass 模式会为每个搜索源和每次网页读取单独申请许可。拒绝后停止。 |
| `timeoutSeconds` | `15` | 单次 HTTP 请求含重定向的超时秒数，支持 1–60。 |
| `maxResults` | `10` | 搜索结果上限，支持 1–10。未指定 `limit` 时最多返回 5 条。 |

搜索词最多 512 个字符，中文按字符计数。只使用公开关键词和 URL。搜索页可能改版、限流或要求验证。原生工具从运行 Dodo 的机器直连公开 HTTP(S) 默认端口，不使用环境代理、登录 Cookie 或网页脚本，每次连接检查目标 IP，最多允许 5 次跳转，跳转时清除 Referer。

`web_fetch` 会合并多篇文章并跳过带隐藏属性或常见隐藏内联样式的内容。纯文本和 Markdown 按响应声明的字符集解码，支持 GBK。响应最多 3 MiB，每次最多返回 12000 个字符，按提示用 `offset` 继续读取。

运行 `DODO_TEST_LIVE_WEB=1 go test ./internal/agent/tools -run TestWebLive -count=1` 可实测中英文查询、go.dev 正文和 skills.sh JSON。搜索会访问 Bing，必要时也会访问 DuckDuckGo。

### 外部 Agent 的 Dodo 协作技能

从 v0.1.2 起，Dodo 将四个协作 Skill 合并为一个 [`dodo` Skill](.agents/skills/dodo/)。Agent 先读取 `SKILL.md`，再按任务打开 `references/` 中的文档。安装内容取决于[所选发布版本](#快速开始)。

| 模块文档 | 用途 |
|---|---|
| [`SKILL.md`](.agents/skills/dodo/SKILL.md) | 统一总入口、模块路由表、核心约定与受管 Worker 速查 |
| [`references/mux.md`](.agents/skills/dodo/references/mux.md) / [`mux-commands.md`](.agents/skills/dodo/references/mux-commands.md) | 通过 `dodo mux` 控制守护进程、PTY 分屏、Worktree、事件流、交互式 CLI 与无头 `--agent-run` |
| [`references/hooks.md`](.agents/skills/dodo/references/hooks.md) / [`hooks-protocol.md`](.agents/skills/dodo/references/hooks-protocol.md) | 通过 `dodo hook` 安装、校验与管理外部 Agent 生命周期 Hook 与协议细节 |
| [`references/inbox.md`](.agents/skills/dodo/references/inbox.md) / [`inbox-protocol.md`](.agents/skills/dodo/references/inbox-protocol.md) | 通过 `dodo inbox` 与原生 `Inbox` 工具在多 Agent / 多 Pane 间异步收发消息与交接任务 |
| [`references/group.md`](.agents/skills/dodo/references/group.md) | 群组回复、显式交接、按轮查看与安全限制 |
| [`references/orchestration.md`](.agents/skills/dodo/references/orchestration.md) | 通过 `dodo run` / `task` / `worker` / `gate` / `workflow` 编排与回报任务 |

## `dodo mux`

`dodo mux`（别名 `dodo mx`）是工作台的命令行接口，适合脚本、CI 与 Agent 之间的协作。

```sh
dodo mux start .                                   # 无界面启动（或复用）项目守护进程
dodo mux ls --json                                 # 列出 Workspace、Tab、Pane 及实时 CWD / 前台进程 / Agent 状态
dodo mux new-tab --agent pi                       # 在新标签页启动已安装 Hook 的 Pi
dodo mux split -x --agent codex                   # 在右侧分屏启动 Codex，改用 -v 向下分屏
dodo mux split -v -k terminal -c ./api --title srv # 垂直分屏并打开终端
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                      # 无状态快速执行（加 --in-pane 可在真实 Shell 中执行）
dodo mux capture -t srv -S 200 -J --last-cmd --json
dodo mux events --json                             # 订阅工作台实时事件
dodo mux permissions && dodo mux approve --allow   # 查看并批准待审批请求
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
dodo mux attach                                    # 重新附着到交互式 TUI
```

## 架构

```
┌──────────────────────────────────────────────────────────┐
│  internal/tui      表现层：Chrome · 三视图侧栏 · 分组 Menu │
│                    多面板（Agent · Terminal · Diff · Files │
│                    Inbox · Groups · Settings · Floating）  │
├──────────────────────────────────────────────────────────┤
│  internal/core     无头编排内核：WorkspaceManager · 布局 · │
│                    Agent 控制器 · Review · Files · mux RPC │
├──────────────────────────────────────────────────────────┤
│  agent · terminal · review · git · daemon · workspace     │
│  group · groupmcp · orchestration · inbox · syntax ·      │
│  search · config                                          │
└──────────────────────────────────────────────────────────┘
```

- **`internal/core`** 完全不依赖终端 UI，可独立进行竞态单测。
- **`internal/tui`** 基于 `tcell/v3`，只负责渲染与输入。

## 配置

配置文件位于系统的用户配置目录下的 `dodo/config.json`：

| 平台 | 路径 |
|---|---|
| macOS | `~/Library/Application Support/dodo/config.json` |
| Linux | `~/.config/dodo/config.json` |
| Windows | `%AppData%\dodo\config.json` |

- 完整示例见 [`config.example.json`](config.example.json)。
- API 密钥保存在配置文件旁、权限为 `0600` 的 `config.json.agent-secrets.json` 中，也可在应用内通过 `/apikey` 设置。
- 从 v0.1.2 起，模型保存在 `nativeAgent.providers.<id>.models` 下。旧配置可直接读取，下次保存内置 Agent 设置时会自动迁移。详见[模型与 API Key](docs/usage.md#模型与-api-key)。

## 开发

```sh
make build           # 构建
make test            # go test ./...
make check           # go test -race ./... && go vet ./...
make build-windows   # 交叉构建 Windows 版本（含版本资源）
```

贡献指南见 [CONTRIBUTING.md](CONTRIBUTING.md)，性能说明见 [docs/performance.md](docs/performance.md)。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
