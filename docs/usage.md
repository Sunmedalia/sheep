# dodo 使用指南

dodo 是终端原生的 AI Agent 工作台。本文按“先建立概念 → 再看界面 → 再看每个面板 → 最后是命令行与配置”的顺序介绍日常用法。快捷键速查也可以看 [README](../README.md#快捷键速查)。

- [安装与升级](#安装与升级)
- [核心概念：Workspace → Tab → Pane](#核心概念workspace--tab--pane)
- [界面布局](#界面布局)
- [面板的打开、隐藏与关闭](#面板的打开隐藏与关闭)
- [全局快捷键](#全局快捷键)
- [各面板操作](#各面板操作)
- [鼠标](#鼠标)
- [Agent](#agent)
- [Workspace 与 Git Worktree](#workspace-与-git-worktree)
- [后台守护进程](#后台守护进程)
- [`dodo mux` 自动化](#dodo-mux-自动化)
- [无头运行](#无头运行)
- [配置](#配置)

---

## 安装与升级

### macOS / Linux

```sh
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh
```

安装脚本会检测系统（`darwin` / `linux`）和架构（`amd64` / `arm64`），默认从 [GitHub Releases](https://github.com/Sunmedalia/dodo/releases/latest) 获取最新版本，按 `SHA256SUMS` 校验压缩包后将程序安装到 `~/.local/bin/dodo`。

在交互式终端中，脚本会在下载前询问尚未指定的选项。直接回车表示同意。非交互环境、CI 或使用 `-y` 时，未指定的选项默认开启。

- **配置 PATH**。若安装目录已在 `PATH` 中，脚本会跳过询问和写入。否则可选择更新当前 Shell（`zsh` / `bash` / `fish` / `sh`）的配置文件。
- **安装 Agent Skills**。脚本从**所选版本**的源码包中安装到 `~/.agents/skills`。检测到 `~/.claude` 目录或 `claude` 命令时，也会安装到 `~/.claude/skills`。选择跳过后不会下载源码包。

从 v0.1.1 升级到 v0.1.2 或更高版本并安装[统一 Skill](../README.md#agent-skills) 时，脚本会将旧的 `dodo-mux`、`dodo-hooks`、`dodo-inbox` 和 `dodo-orchestration` Skill 移到目标目录下的 `.dodo-backup.*` 备份目录。同名 Skill 内容有变化时也会先备份再替换。

常用可选参数与环境变量：

```sh
# 非交互安装（直接采用默认选项：配置 PATH + 安装对应版本的 Skills）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- -y

# 指定版本或安装目录
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --version v0.1.6 --bin-dir "$HOME/bin"

# 跳过 Skill 安装并保留 Shell 配置（亦可用 --install-skills / --modify-path 显式开启）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --skip-skills --no-modify-path

# 通过环境变量控制（DODO_MODIFY_PATH=0/1、DODO_INSTALL_SKILLS=0/1、DODO_YES=1）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | DODO_MODIFY_PATH=0 DODO_INSTALL_SKILLS=1 sh

# 自定义 Skill 目标目录（覆盖默认目录，可重复指定，仍遵循 --skip-skills）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --skills-dir "$HOME/.agents/skills" --skills-dir "$HOME/.claude/skills"
```

安装完成后重新打开终端（或 `source` 脚本提示的配置文件），运行 `dodo .` 即可在当前目录启动工作台。

### Windows x64

在 PowerShell 中运行以下命令，无需管理员权限。

```powershell
irm https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.ps1 | iex
```

脚本下载最新正式版并按 `SHA256SUMS` 校验，将 `dodo.exe` 安装到 `$HOME\.local\bin`。可选择更新当前用户的 PATH 和安装对应版本的 Agent Skill。升级前请先退出正在运行的 Dodo。

如需手动安装，可从 [GitHub Releases](https://github.com/Sunmedalia/dodo/releases/latest) 下载 `dodo_<version>_windows_amd64.zip`，解压后将 `dodo.exe` 所在目录加入系统 `PATH`。

### 从源码构建

需要 **Go 1.26.2+**：

```sh
git clone https://github.com/Sunmedalia/dodo.git && cd dodo
make build
./dodo .                 # 在当前目录启动工作台
```

也可以使用 `go install ./cmd/dodo` 安装到 Go bin 目录。建议使用支持 UTF-8、鼠标与真彩色的终端。

## 核心概念：Workspace → Tab → Pane

| 层级 | 含义 | 典型操作 |
|---|---|---|
| **Workspace** | 一项独立的工作，绑定一个目录：共享仓库根目录，或独立的 Git Worktree（独立分支）。每个 Workspace 有自己的 Diff 审阅基线。与命令行、`dodo mux` 中的 *workspace* 一致。 | `Alt+N` 新建，`Alt+1..9` 切换，侧栏 `r` 重命名、`x` 关闭 |
| **Tab** | Workspace 内的一个布局页。每个 Tab 有独立的分屏、焦点与缩放状态，适合把“写代码”和“跑测试”分开摆放。 | `Alt+Shift+N` 新建，`Alt+,` / `Alt+.` 切换 |
| **Pane** | Tab 中的一个面板，共四种：**Agent**、**Terminal**、**Diff**、**Files**（只读）。 | `Alt+A/T/D/F` 打开或聚焦，`Alt+V/S` 自由分屏 |

启动后默认有一个 Workspace（`main`），里面一个 Tab，Tab 里一个 Agent 面板。

## 界面布局

![工作台示例](images/workbench-v2.svg)

这组[改版前](images/workbench-before.svg)和[改版后](images/workbench-v2.svg)的预览使用相同的模拟终端、示例对话与命令输出。

### 开始工作

空白 Agent 面板显示 **Start a session**。使用 `↑/↓` 选择，按 `Enter` 确认，也可以直接点击。有输入历史时，直接按 `↑` 调回上一条输入，按 `↓` 开始选择启动项。输入文字会回到内置 Agent 输入框。选择 **dodo Agent** 后，如果还没有 Provider，会直接打开新增表单。

- dodo 在工作台运行的机器上异步查找 Claude Code、Codex 和 Gemini CLI。选择已发现的程序会在新的 PTY 标签页中直接启动它。需要用别名、脚本或特殊参数时，请选择 **Terminal**。
- **New workspace** 新建工作区，**Resume a conversation** 选择内置 Agent 的历史对话。**Recent** 列出当前视图最近访问且仍打开的其他工作区，最多三个。
- `Ctrl+K` → **Agent: Session Details** 查看内置 Agent 的上下文占用、缓存命中、Token、费用和推理强度。输入框下方的 CTX 显示上下文已用百分比，CACHE 显示缓存命中率。模型窗口未知时，内置 Agent 按当前默认窗口计算。使用默认窗口或估算输入量时，CTX 带有 `~` 标记，例如 `~42%`。没有可用数据时显示 `-`。窄面板中两项移至下一行。没有定价时不显示费用。
- `Ctrl+K` → **Switch Theme** 切换主题。用 ↑ / ↓ 实时预览，Enter 保存，Esc 恢复。默认使用 Dodo Dark，冷灰实色背景配浅蓝色焦点边框。如果灰字看不清，在设置页的 Theme 中关闭 **Transparent Background**。切换主题会保留已有的透明设置。字体、字号和抗锯齿由外层终端控制。

![Dodo Dark、Mint、Iris 和 Frost 的菜单与终端配色](images/themes.png)

### 切换工作

点击侧栏顶部的 **Spaces**、**Agents** 或 **Groups** 切换视图。侧栏获得焦点时也可按 `Tab`。Spaces 显示工作区树，Agents 按工作区顺序列出所有内置 Agent 和已识别的 CLI。点击名称或下方的工作区即可跳转。切换视图会保留工作区的展开状态。

![Agents 侧栏预览](images/sidebar-agents.svg)

点击 Agents 底部的 **Find agent** 或按 `Ctrl+K` 搜索 **Jump to Agent**。搜索列表优先显示待审批和出错的任务，可按名称、工作区、分支或状态搜索。按 `Enter` 聚焦目标，隐藏面板会自动恢复。没有 hook 状态时，`Open` 表示 CLI 已打开，`Active` 表示近期有输出或进度，`Blocked` 表示检测到确认提示。这些提示不计入运行任务数。

![跨工作区切换 Agent 的模拟终端示例](images/agent-switcher.svg)

点击底栏的 **active** 或 **done** 数字可以只看运行中或未读完成的任务。只有一个匹配项时直接跳转。列表显示打开时的状态，跳转不会向目标发送按键或处理审批。

从完成通知、底栏 **done** 或 **blocked**、收件箱消息跳转到其他面板后，点击底栏 **Back to p…**（窄窗口显示 **Back**）或按 `Ctrl+Space` 再按 `Backspace` 回到跳转前的面板，并恢复原来的放大状态。Zen 模式下也可使用该快捷键。手动切换到其他面板后，返回按钮消失。

**顶栏**显示当前工作区的 Tab。点击 `+` 新建，双击活动 Tab 重命名。右侧显示审批、完成提醒、Inbox 和连接信息。

**侧栏**显示工作区、分支和状态。单击侧栏可将键盘焦点移到侧栏，共用分隔线的圆角会朝左。单击面板可将焦点切回面板。工作区徽标优先提示待审批、错误、运行、未读完成及待审阅。进入侧栏后按 `j/k` 移动，选中工作区时显示关闭按钮，`Enter` 跳转，`Space` 展开或收起，`p` 切换面板列表，`Esc` 返回正文。

**面板右上角**的 `◫` 向右分屏，`⊟` 向下分屏，`□` 放大面板。放大或进入专注模式后，点击高亮的 `❐`（ASCII 模式下为 `R`）返回。面板变窄时先隐藏两个分屏按钮，再隐藏放大按钮。仍可用 `Alt+V`、`Alt+S` 分屏。关闭按钮 `×` 与布局按钮之间留有空隙。当前面板的标题和相邻分隔线使用主题高亮色，拖动侧栏或分屏的分隔线时，所有平铺面板和侧栏都隐藏圆角，松手后恢复当前焦点的圆角。上下调整分屏高度时，直线会暂时覆盖下方面板的标题栏。

![宽面板、放大、分屏和窄面板的按钮预览](images/pane-toolbar.svg)

**底栏**左侧是菜单和焦点，中间显示待审阅数量、Agent 状态或临时消息，右侧显示分支。点击改动数进入 Diff。按 `Alt+P` 跳转到待审批请求。

**底栏分支选择器**　点击列出当前仓库的全部本地分支（当前分支置顶，标注 `current` / `worktree` / 上游）。可输入过滤；选中其他分支并确认后执行 `git switch`，被其他 worktree 占用的分支不可切换。切换会同步更新所有共用该目录的 Workspace，并按新 HEAD 重建它们的 Diff 审阅基线；重建完成前 Accept / Reject 暂不可用；同一目录同时只能进行一次切换。若 `git switch` 报错（例如 `post-checkout` hook 失败）但 HEAD 实际已改变或无法确认，仍会按实际 checkout 更新 Workspace 并重建（或清空）审阅基线，并单独提示该错误。基线无法安全读取的改动文件（读取失败、二进制或过大）不会进入审阅列表，以免 Reject 误删或覆盖内容，而是在 Diff 面板顶部列出，按 `g` 重试。侧栏 Worktree Workspace 下的分支行同样可点击。命令面板中为 `Git: Local Branches…`。

### 窗口尺寸与专注模式

低于 90 列时侧栏自动收起，可按 `Ctrl+B` 手动打开。90–119 列默认侧栏宽 20 列，更宽窗口默认 24 列。宽度不足 120 列且高度至少 18 行时，打开首个副面板优先上下排列。手动分屏仍按指定方向操作。窄窗口内分屏过小时临时只显示当前面板，放宽后恢复原比例。

在命令面板执行 **Toggle Zen Mode** 隐藏上下栏和侧栏，仅显示当前面板。再次执行即可恢复。独立客户端模式下，专注模式只影响当前客户端。

Diff 正文不足 76 列时自动使用统一视图。宽度达到 40 列即可按 `v` 手动选择分栏。审阅单个 Hunk 成功后，视图跟随剩余改动。

## 面板的打开、隐藏与关闭

| 操作 | 方式 | 效果 |
|---|---|---|
| 打开 / 聚焦 | `Alt+T` / `Alt+D` / `Alt+F`，`Alt+A`（Agent） | 未打开则新建并聚焦；已显示则聚焦；已隐藏则原位恢复 |
| 隐藏 | 在已聚焦的面板上再按一次 `Alt+T/D/F`；或使用底栏菜单；或命令面板 **Hide Pane** | 面板离开布局，但**终端进程、Agent 会话、滚动与选中状态全部保留** |
| 恢复 | 再按一次对应快捷键；使用底栏菜单；或命令面板 **Restore Hidden Pane…** | 回到隐藏前的位置和比例；如果原来的相邻面板已关闭，则放到默认的副面板位置 |
| 关闭 | `Alt+W`，或面板标题栏 `×` | 销毁面板，终止其中的 shell 或 Agent 会话。面板中有运行中的 shell 或 Agent 时会先确认，确认框里也可以改选“隐藏” |
| 自由分屏 | `Alt+V`（向右）/ `Alt+S`（向下），或标题栏 `◫` / `⊟` | 弹出选择框，选择新面板类型 |
| 放大 | `Alt+Z` | 当前面板占满窗口，再按一次还原 |

一个 Tab 至少保留一个可见面板，最后一个面板不能隐藏或关闭。

## 全局快捷键

全局快捷键在任何面板（包括终端 PTY 和 Agent 输入框）中都生效。如果终端没有把 Option 映射为 Alt（macOS 常见），先按 `Ctrl+Space`，再按右列的键。

| 快捷键 | `Ctrl+Space` 后 | 功能 |
|---|---|---|
| `Ctrl+K` / `F1` | `:` 或 `Space` | 命令面板（所有操作的总入口，支持输入过滤） |
| `Ctrl+P` | `o` | Quick Open：模糊搜索文件并在 Files 面板只读打开 |
| `Ctrl+B` | `b` | 显示 / 隐藏 Workspace 列表 |
| `Alt+A` | `a` | 聚焦 Agent 面板 |
| `Alt+T` / `Alt+D` / `Alt+F` | `t` / `d` / `f` | Terminal / Diff / Files：打开 → 聚焦 → 隐藏 → 恢复 |
| `Alt+V` / `Alt+S` | `v` `\` `%` / `s` `-` `"` | 向右 / 向下分屏 |
| `Alt+W` | `x` / `w` | 关闭当前面板 |
| `Alt+Z` | `z` | 放大 / 还原当前面板 |
| `Alt+h/j/k/l` 或 `Alt+方向键` | `h/j/k/l` 或方向键 | 在面板之间移动焦点（向左越过最左侧面板会进入侧栏） |
| `Alt+Shift+h/j/k/l` | — | 调整当前面板大小 |
| `Alt+Shift+N` | `+` | 新建 Tab |
| `Alt+,` / `Alt+.` | `,` / `.` | 上一个 / 下一个 Tab（循环） |
| `Alt+Shift+W` | `&` | 关闭当前 Tab（有运行中的进程时先确认） |
| `Alt+N` | `c` / `n` | 新建 Workspace |
| `Alt+1..9` | `1..9` | 切换到第 n 个 Workspace |
| `Alt+P` | `p` | 跳转到待审批的权限请求（会自动恢复被隐藏的 Agent 面板） |
| — | `Backspace` | 返回通知跳转前的面板 |
| `Ctrl+Q` / `Alt+Q` | `q` | 守护进程模式下 detach；前台模式下退出 |

## 各面板操作

### Agent

**输入框**（默认焦点）

内置 Agent 的文字输入区固定为两行。长文本随光标滚动，也可以用滚轮或右侧滚动条浏览。面板高度不足时会收缩为一行。

| 键 | 功能 |
|---|---|
| `Enter` | 发送；dodo 执行中时作为引导（Steer）调整当前任务 |
| `Ctrl+G` | dodo 执行中时将消息排入队列，在当前任务结束后继续执行 |
| `Alt+Enter` / `Shift+Enter` / `Ctrl+J` | 换行 |
| `Tab` | 切换模式：`auto` → `plan` → `ask` → `bypass` |
| `/` | 弹出 slash 命令补全；`@` 弹出文件补全（支持 `@path:L10-L30` 与带空格路径 `@"my file.go":L12`）。补全弹窗中 `↑/↓` 选择，`Tab` / `Enter` 确认，`Esc` 关闭 |
| `↑` / `↓` | 多行输入时在行间移动光标；位于首/末行时浏览输入历史 |
| `Ctrl+O` | 一键展开 / 折叠最近一条思考链（无思考块时回退到最近工具项） |
| `Ctrl+C` | Agent 运行中时中断本轮（未送达的队列消息会恢复到输入框）；否则清空输入 |
| `Esc` | 清空输入；输入为空时进入对话滚动模式 |
| `PgUp` / `PgDn` | 滚动对话 |
| `Ctrl+A` / `Ctrl+E` / `Ctrl+U` | 行首 / 行尾 / 清空到行首 |

**权限审批**：Agent 请求执行命令或写文件时，输入框上方出现审批卡片（多行展示详情，多条待审时显示 `1/N`）。输入框为空时按 `a` 允许一次、`A` 本会话总是允许、`r` 拒绝、`Esc` 取消。

**对话滚动模式**：`[` / `]` 在工具分组与思考记录之间选择，`Space` 折叠 / 展开选中项（也可直接点击记录标题原地切换不跳屏），`t` 一键展开 / 折叠全部思考链，`j/k` 逐行，`Ctrl+D` / `Ctrl+U` 翻页，`g` 到顶、`G` 到底，`Esc` / `i` / `Enter` 回到输入框。

### Inbox 协作

每个项目共用一个 JSONL 文件。`-w 2` 选择工作区 2 的记录，`inbox path -w 2` 返回同一项目文件。内置 Dodo 的 Inbox 工具默认列出工作区内的对话，包括其他 Agent 之间的消息。`unread_only` 默认只查自己的收件箱。发送者名称仅供识别，不能作为授权依据。

```sh
dodo inbox send --to pi-2 --body-file handoff.md
dodo inbox send -t w1:t2:p5 "请检查测试结果"
dodo inbox unread --to pi-2 -w 1
dodo inbox count --to pi-2 --json
dodo inbox watch --to pi-2 --direct --kind message --json
dodo inbox watch --events delivered,acked --once --timeout 2m   # 超时退出码 124
dodo inbox send --to pi-2 --wait-reply --timeout 10m "请确认迁移方案"  # request/reply
dodo inbox ack --reader pi-2 -w 1 --all
dodo inbox unack --reader pi-2 -w 1 --all
```

`-t` 接受面板引用或 UID，在线投递时绑定目标面板。离线写入无法查询面板名称，优先用 `--to pi-2`。省略收件人会广播。`-` 和 `--stdin` 都从标准输入读取正文，`--file` 只附上已存在文件的路径。标题限 160 字节，正文限 4096 字节，超出会拒绝发送。

`list` 与 `unread` 默认都显示最近 30 条，`total` 给出完整匹配数，超出时 `truncated` 为 true。`--json` 输出始终包含 `messages`（为空时是 `[]`）、`total`、`unread`、`truncated`，其中 `unread` 与列表使用同一组过滤条件，与 `count` 一致。用 `--since <消息 ID>` 增量查询。行首星号表示未读，时间使用 UTC。`ack` 和 `unack` 需要明确指定 `--reader` 和消息 ID、`--up-to` 或 `--all`。普通读者只更改自己的直达消息和广播，`human` 可以标记全部可见消息。批量删除默认整批校验，`delete --skip-invalid` 会列出跳过的 ID。

安装 hook 时，若 PATH 中有 `dodo`，配置会直接使用命令名。否则使用当前可执行文件的路径。可用 `--binary` 指定路径。启动本地工作台或无头守护进程时，dodo 会检查用户和目标项目中已安装的 hook，自动替换失效的绝对路径，保留仍可执行的路径。已运行的 Agent 可能需要重启才能重新加载配置。若面板状态仍未更新，可运行 `dodo hook status` 或 `dodo hook status --project`，再用 `dodo hook test <agent>` 验证事件投递。

运行 `dodo hook install pi` 后重新加载 Pi 扩展或重启 Pi。将不同面板命名为 `pi-1`、`pi-2` 可区分实例。扩展在 Dodo 面板内实时提示新消息，下一轮开始时读取最多五条未读直达消息。广播只提示。收到通知不会自动执行指令。未 ack 的直达消息每 5 分钟最多重新注入一次，同一读者累计最多 3 次，`list` 中以 `[injected n/3]` 显示。注入时产生 `inbox.delivered` 事件，ack 时产生 `inbox.acked` 事件。

权限请求、回合结束、错误等 hook 生命周期通知只投递给 `human`，不再广播给其他 Agent；存储达到上限时优先淘汰这类通知。收件面板关闭后，发给它的消息标记为 `expired`，不再计入未读。在面板内以自身名字查询（如 `--to claude`）时，也会包含发往该面板地址的消息。若收件方没有 hook 上报，`send` 仍会保存消息，但会给出警告（JSON 中的 `warning` 字段），对方需要自行运行 `dodo inbox unread`。

### Terminal

终端是真实 PTY，除全局快捷键外的所有按键都直接发给 shell。`Shift+PgUp` / `Shift+PgDn` 浏览回滚缓冲区，任意其他按键回到底部。完整支持子应用的鼠标报告（SGR/Normal/Motion/Wheel，以及 AltScreen 下的 `AltScroll` 滚轮映射）、括号粘贴（`?2004`）、焦点事件通知（`?1004`）、热调整回滚行数（`terminalScrollback`）以及子进程 OSC 52 剪贴板同步（本地 / SSH / tmux / GNU screen 透传）。

shell 以 0 退出时自动关闭该终端会话；非 0 退出时面板保留，按 `r` 重启，按 `Enter` / `Esc` / `q` / `Ctrl+D` 关闭。命令面板 **New Terminal Session** 可在同一个终端面板中再开一个 shell。

### Diff 审阅

Diff 面板汇总当前 Workspace 中 Agent 的改动以及 Git 工作区的改动，左侧是文件列表，右侧是内容。

| 键 | 功能 |
|---|---|
| `Tab` | 在文件列表和内容之间切换焦点（`h` / `l`、`Enter` 也可以） |
| `j/k`、`Ctrl+D/U` | 在文件列表中选择文件；在内容中滚动 |
| `n` / `N` | 下一个 / 上一个 Hunk（跨文件） |
| `a` / `r` | 接受 / 拒绝当前 Hunk。拒绝会把磁盘上的内容还原 |
| `A` / `R` | 接受 / 拒绝整个文件 |
| `v` | 切换 Unified / Side-by-Side |
| `o` | 在 Files 面板中打开当前文件 |
| `p` | 在 `Changes` 与 `Pull Request` 视图之间切换（也可点击面板顶部的标签） |

Diff 审阅基线绑定到当时的 checkout（HEAD 与分支）。如果在终端里提交或切换了分支，下次刷新或执行 Accept / Reject 时会发现 checkout 已变化：审阅按新 HEAD 重建，本次操作被拒绝，所有共用该目录的 Workspace 的分支名同步更新。Git 新增文件的基线优先取 HEAD，HEAD 中没有时取暂存区（stage 0），因此对已暂存的新文件执行 Reject 会恢复为暂存内容，而不是删除文件。Reject 写盘前会核对磁盘内容是否与审阅时一致；工作区文件变为二进制或在刷新后又被修改时会拒绝写入，并提示按 `g` 刷新。

**Pull Request 视图**通过 GitHub CLI（需安装 `gh` 并 `gh auth login`）展示当前分支的 PR：编号、标题、状态（Open / Draft / Merged / Closed）、作者、`head → base`、增删行数与文件数、评论数、Review 结论、可合并状态、CI Checks 明细、各 Reviewer 最新结论和描述正文；下方列出仓库的 Open PR（每次加载最新 30 条，超出时按 `m` 再加载 30 条，或按 `#` 输入编号直接打开任意 PR），点击可查看任一 PR 的详情。每个 Diff 面板独立记住自己正在查看的 PR；切换分支后自动重新获取。命令面板中为 `Git: Pull Request`。

| 键 | 功能 |
|---|---|
| `g` | 重新拉取 PR 信息 |
| `j/k`、`Ctrl+D/U`、鼠标滚轮 | 滚动 |
| `n` / `N` | 查看下一个 / 上一个 Open PR |
| `c` | 回到当前分支的 PR |
| `m` | 加载更多 Open PR |
| `#` | 按编号打开 PR |
| `w` | 在浏览器中打开 PR（`gh pr view --web`） |
| `p` / `Esc` | 返回改动列表 |

### Files（只读）

左侧是文件树，右侧是带语法高亮的代码预览。文件内容只读，不会被修改。

| 位置 | 键 | 功能 |
|---|---|---|
| 文件树 | `j/k` | 移动 |
| | `Enter` / `l` | 展开目录或打开文件 |
| | `h` / `Backspace` | 折叠目录，或跳到上级目录 |
| | `/` | 过滤文件名（`Enter` 确认，`Esc` 清除） |
| | `Esc` | 清除过滤；没有过滤时回到 Agent |
| 代码 | `j/k`、`Ctrl+D/U`、`g` / `G` | 移动、翻页、到首行 / 末行 |
| | `/`、`n` | 文件内搜索、下一个匹配 |
| | `v` | 开始 / 取消行选择 |
| | `Enter` | 把 `@path`（有选区时为 `@path:L1-L2`）插入 Agent 输入框 |
| | `@` | 同上；没有选区时插入当前行 `@path:Ln` |
| | `Esc` / `h` / `Backspace` | 取消选区或搜索，然后回到文件树 |
| 两者 | `Tab` | 在文件树和代码之间切换 |

面板很窄时只显示文件树或代码中的一个，代码视图顶部会显示 `← Files` 按钮，用于返回文件树。

### Workspace 列表（侧栏）

`Alt+h` 从最左侧的面板进入侧栏。`j/k` 选择，`Enter` 切换，`n` 新建，`r` 重命名（留空恢复为分支名 / 目录名），`x` 关闭（会先确认），`Esc` / `l` 返回面板。命令面板中也有 “Rename Workspace”。

### 弹窗

命令面板、Quick Open 等选择类弹窗：直接输入即可过滤，`↑/↓` 选择，`Enter` 执行，`Esc` 关闭，也可以用鼠标点击。确认框支持 `y` 确认、`n` 取消。

## 鼠标

需要配置 `mouseCapture: true`（默认开启）。

- 点击面板即可聚焦；点击顶栏按钮、Tab、侧栏条目、标题栏 `◫ ⊟ ×` 执行对应操作。
- 拖动面板之间的分隔线可以调整比例。
- 滚轮滚动鼠标所在的面板：Agent 对话、终端回滚、Diff 内容；在 Files 面板中，鼠标位于文件树还是代码区就滚动哪一边。
- 点击弹窗外部关闭弹窗。

## Agent

### 模型与 API Key

1. 打开 **Settings → Providers → Add Provider**，填写唯一名称、API 协议、Base URL 和密钥。协议默认选用 `openai-chat`，也支持 `openai-responses`、`anthropic` 和 `gemini`。可在 Advanced 中指定密钥环境变量。
2. 保存后手动输入模型 ID，或按 `f` 拉取列表，用 `/` 搜索、Enter 勾选多个模型，再选择 **Save Selected**。第一项自动成为默认模型。接口不支持列举模型时仍可手填。
3. 用 `/model` 切换模型，`/apikey` 更新密钥。回到 Provider 详情可编辑或禁用模型、设置超时和自定义请求头。

每个 Provider 的 `models` 数组只需填写模型的 `id`，示例见 [config.example.json](../config.example.json)。旧版顶层模型与 Provider 内的同名模型同时存在时，优先保留顶层定义。读取旧文件不会写盘，下次保存内置 Agent 配置时会转换为嵌套格式。找不到对应 Provider 的旧模型会暂时保留在顶层，不参与模型选择。

### 模式

| 模式 | 行为 |
|---|---|
| `auto` | 默认。自动执行工作区内的常规读写、构建和测试。高危命令和引用外部路径的命令需单次确认。敏感文件按 `sensitiveFilePolicy` 处理。外部工作目录和直接访问外部文件仍受限制。 |
| `plan` | 只读调研，输出结构化的实施计划 |
| `ask` | 严格只读的问答，不改文件也不执行命令 |
| `bypass` | 跳过工具审批。前台和后台命令、高危操作、敏感文件读写、外部工作目录及跨工作区文件操作均无需确认。 |

`bypass` 仍遵守工作区只读限制、显式拒绝的钩子和已启用的命令沙箱。启用 `nativeAgent.sandboxCommands` 时，前后台命令引用外部路径或切换到外部目录都不会扩大沙箱的可写范围。命令沙箱不限制直接使用文件工具进行的编辑。工作区外的修改无法通过 `/rewind` 恢复。

输入框中按 `Tab` 循环切换，也可以用 `/mode <name>` 或 `/bypass` 直接设置。配置中也可以通过 `nativeAgent.defaultMode` 指定默认模式。

内置 Agent 运行时也可以点击模式名称切换。新模式对后续工具调用和下一次模型请求生效。已开始的操作和正在等待审批的请求沿用原模式。取消当前任务后，该面板仍保留新模式。

**auto 模式下需要审批的高危命令**：`sudo` / `su` 等提权；`rm -rf`、删除或覆盖工作区外（根目录、`~`、`/etc`、`/usr` 等系统目录、`..`）的路径；`git push --force`、`git push --prune`（普通 `git push` 直接执行）、`git reset --hard`、`git rebase`、`git commit --amend`、`git clean -f`、`git checkout [<版本>] [--] <文件>`、`git restore <文件>` 等可能覆盖工作区或暂存区改动的操作（普通取消暂存 `git restore --staged <文件>` 或 `git restore -S <文件>` 默认放行，指定恢复来源时需确认）；`npm/cargo/twine publish`、`gh release/repo delete/pr merge`；`docker system prune/rm -f/push`、`kubectl delete/apply`、`helm`、`terraform apply/destroy`、云资源删除；`DROP TABLE` 等破坏性 SQL；关机重启、`killall`、停用系统服务；`curl … | sh` 或 `bash <(curl …)` 等远程脚本执行；重定向写入工作区外的路径（`/dev/null` 除外）。无法静态判定实际执行内容的写法也按高危处理：命令名来自变量或命令替换（`$CMD …`）、把程序文本管道或重定向给裸解释器（`base64 -d | sh`、`python3 <<EOF`）、命令行内联的解释器代码（`python3 -c`、`node -e`、`perl -pe`、`ruby -e`、`php -r` 等，包括经 `uv run` / `npx` 等转发，以及 `python3.13`、`pythonw`、`py -3.13`、`ruby3.3`、`php8.3` 等带版本号或替代实现的解释器）、会执行命令的 awk（`system()`、管道到命令）与 sed（`e` 命令 / `s///e`）；运行工作区内的脚本或模块（如 `python3 scripts/x.py`、`python3 -m pytest`）不受影响。`bash -c "…"` / `eval "…"` 会解析内层命令后再判定，多行命令会按语句逐条检查，`\` 续行按 shell 规则拼接后再判定。高危命令只能“允许一次”，不提供“总是允许”。如需恢复“普通命令也要审批”的严格策略，设置 `nativeAgent.requireCommandPermission: true`。

### Slash 命令

| 命令 | 功能 |
|---|---|
| `/mode` | 切换或设置模式 |
| `/model` | 选择 Provider 与模型 |
| `/apikey` | 配置 API Key |
| `/worktree` | 新建 Git Worktree Workspace |
| `/theme` | 切换主题 |
| `/rewind [ID]` | 默认回滚最近的检查点。发现外部修改时停止，若中断则用同一 ID 重试 |
| `/rewind --confirm-legacy ID` | 仅用于缺少写入后哈希的旧检查点。先备份有价值的修改，确认后可能覆盖或删除文件 |
| `/compact` | 压缩对话上下文 |
| `/clear` | 清空对话，开始新会话 |
| `/help` | 在对话中列出快捷键 |

### 引用文件

在输入框中输入 `@` 补全文件路径；或者在 Files 面板中选中若干行后按 `Enter` / `@`，把 `@path:L1-L2` 插入输入框。

### Windows 原生工具

在本地 Windows 工作区，内置 Agent 调用一次 `SystemInfo` 即可查看系统、代码页和可用程序，并在后续请求中加载四个工具。使用默认工具集时无需安装插件。远程 SSH 会话沿用远端工具。

| 工具 | 用法 |
|---|---|
| `FileInfo` | 查看文件大小和只读属性。4 MiB 以内的文本文件还会显示编码、BOM、行尾和原始字节的 SHA-256。此操作不授予编辑权限。 |
| `ReadMany` | 在 `files` 中提供 1–10 个不同文本文件的 Read 参数。最多并发读取 4 个文件，按原顺序返回，共享 32 KiB 输出。 |
| `Exec` | 用 `program` 和 `args` 数组启动 .exe。参数中的空格、引号、百分号和 & 按字面值传递。 |
| `PowerShell` | 用 `script` 执行非交互脚本。优先使用 pwsh，找不到时使用 Windows PowerShell。沿用命令权限与超时控制。 |

Windows 上的 `Bash` 使用 cmd 语法，可用于批处理。Ask 和 Plan 模式禁止执行命令。JSON 路径可写成 `src/中文目录/main.cpp`。

**读写中文文件**。Read 自动识别 UTF-8 和带 BOM 的 UTF-16。旧项目可显式指定 `gbk`、`gb18030`、`utf16le` 或 `utf16be`。例如先读取指定函数，再用 Edit 修改。

```json
{"file_path":"src/main.cpp","encoding":"gbk","around":"InitializeWindow","context":10}
```

Edit 和 MultiEdit 可提供 `expected_hash` 校验读到的版本。已有文件默认保留格式。若 GBK 无法表示新增字符，写入会停止。需要转换时，先 Read 再用 Write 明确指定目标编码和完整内容。Write 的 `mode` 支持 `create`、`overwrite` 和默认的 `upsert`。新文件默认 UTF-8 无 BOM 和 LF。混合行尾文件建议局部 Edit，整体覆盖需指定 `newline` 为 `lf` 或 `crlf`。仅改变编码或换行的写入可能没有可见文本差异，可通过检查点回滚原始字节。

**查找与预览**。Grep 的 `context` 最多为 10 行。目录搜索默认走索引，设置 `encoding: "auto"` 可逐文件识别 BOM，旧编码可指定 `gbk` 等。此模式跳过无法解码或大于 4 MiB 的文件。ListDir 支持 1–5 层及 `file`、`dir`、`symlink` 类型过滤。大于 4 MiB 的本地文本可通过 Read 的 `offset` 或 `limit` 流式预览，不能凭预览覆盖原文件。

### Linux 原生工具与效率优化

在本地 Linux 工作区，内置 Agent 默认保持轻量工具列表，调用一次 `SystemInfo` 即可返回发行版、内核、架构、容器/WSL 标记、默认 shell、`bwrap` 沙箱状态及可用开发工具链，并在后续请求中按需加载三个工具（追加至工具列表末尾，不破坏 Prompt Cache 前缀）。

| 工具 | 用法 |
|---|---|
| `FileInfo` | 查看文件大小、只读属性、八进制权限（`mode`）、可执行位（`exec=true`）与符号链接目标（`symlink->...`）。4 MiB 以内的文本文件同时返回编码、行尾和 SHA-256，不授予编辑权限。 |
| `ReadMany` | 一次请求并发读取 1–10 个文本文件（共享 32 KiB 输出预算），大幅减少多文件探索轮次与 token 占用。 |
| `Exec` | 通过 `execve` 直接启动可执行文件并按字面值传递 `args`，跳过 shell 展开与引号转义风险，同时完整受模式限制、风险审批与 `bwrap` 沙箱约束。 |

**命令与搜索加速**：

- **无 shell 直连与无噪输出**：`Bash` 会自动对不含 shell 元字符与内建命令的简单调用走直接 `execve` 快路径；默认注入 `NO_COLOR=1`、`PIP_PROGRESS_BAR=off`、`NPM_CONFIG_PROGRESS=false`、`CARGO_TERM_PROGRESS_WHEN=never`、`PYTHONUTF8=1` 等环境变量，并在返回前折叠 `\r` 进度条覆盖帧、压缩长命令回显头、双向提取省略中段的编译/测试关键错误行。
- **Spill 文件直接检索**：命令超长输出保存至会话临时 spill 文件后，可直接对其调用 `Grep(path=<spill>, pattern=...)` 一步定位错误行，或通过 `Read` 使用 `around`/`offset`/`limit` 流式分页，避免反复整页读取浪费 token。
- **搜索与目录剪枝**：`Grep` 支持 `fixed_strings`（字面量搜索）与 `exclude_glob`（排除测试/构建文件），在 `files_with_matches` 与 `count` 模式下分别直走 `rg --files-with-matches` / `--count-matches`，避免单文件大量命中导致截断；`ListDir` 在 `depth > 1` 时自动跳过 `.git`、`node_modules`、`vendor`、`target`、`__pycache__` 等噪声目录内部展开；Linux 文件监听会感知 `/proc/sys/fs/inotify/max_user_watches` 上限避免耗尽配额。
- **`bwrap` 沙箱探测与凭据隔离**：启用命令沙箱时，会一次性探测 `bwrap` 是否允许创建 user namespace；在受限容器或 Ubuntu AppArmor 环境中自动平滑降级并给出单行警告，且同时遮蔽 `$HOME` 下的凭据目录（`--tmpfs`）与凭据文件（如 `.netrc`/`.npmrc`/`.pypirc`，`--ro-bind /dev/null`）。

### 审阅 Agent 的改动

Agent 写入的文件会进入当前 Workspace 的 Diff 审阅列表，底栏和侧栏显示 `Δn`。按 `Alt+D` 逐个 Hunk 接受或拒绝。

## Workspace 与 Git Worktree

`Alt+N`（或 `/worktree`、侧栏底部 `+ Space`）提供两种 Workspace：

- **Git Worktree Workspace**（推荐）：在 `<仓库>/.worktrees/<名称>` 下创建独立工作树和 `dodo/<名称>` 分支。终端工作目录、Files 预览与 Diff 基线都限定在这个工作树内，多个 Agent 可以并行修改而互不干扰。在受信任的仓库中，可通过 `.dodo/config.jsonc` 配置 `worktree.copyFiles`（如 `[".env", ".env.local"]`，自动防路径穿越与 symlink 逃逸）、`worktree.setup`（创建后自动初始化，支持 `DODO_REPO_ROOT`/`DODO_WORKTREE_ROOT`/`DODO_WORKTREE_BRANCH`/`DODO_WORKSPACE_REF` 环境变量）与 `worktree.teardown`（删除前清理）。
- **Shared Workspace**：与主仓库共享同一目录，适合不需要隔离的辅助工作。

关闭 Worktree Workspace 时，确认框中可以选择 **Close & remove worktree** 同时删除工作树目录（分支保留）。确认框打开后会在后台检查工作树：有未提交改动时，该选项变为 **Close & force-remove worktree**，并列出将丢弃的改动数和文件。强制删除只会丢弃确认框里列出的改动：Workspace 关闭、终端和 Agent 停止后会重新核对一次，如果改动有变化（新增、替换、内容被修改，或暂存了新的版本），工作树会保留，并弹出列出当前改动的新确认框。删除失败时 Workspace 照常关闭，底栏提示工作树被保留的原因。

## 多项目切换

在 macOS 或 Linux 上运行 `dodo .`，点击底栏 **Menu → + Project**，或在顶部栏项目下拉菜单中选择 **+ Open Project…**（也可按 `Ctrl+K` 搜索 **Open Project**）。打开对话框为空时默认列出父目录下的同级项目目录；输入绝对路径、`~/` 开头的路径或相对当前项目根目录的路径时会实时列出匹配子目录，支持 `Tab` 补全与自动剥离首尾引号。显式打开子目录也会将它作为独立项目。已有的项目复用原 daemon，停止的项目会重新启动；若路径不存在，输入框会保留内容供直接修改。

Git worktree 使用主仓库的目录名作为项目名。同名项目在切换器中附带分支名，分离 HEAD 时显示短提交号。如果两者仍然相同，使用目录路径区分。每个 worktree 按自己的路径独立运行，切换器会以 `~/` 缩写显示路径并支持按完整路径检索。

侧栏展开时，顶部栏左侧会显示当前项目切换按钮（`dodo ▾`）；收起侧栏（`Ctrl+B`）时该按钮自动隐藏，为标签栏留出更多空间。当其他运行中项目存在待审批（`!N`）、错误（`×N`）、未读完成（`✓N`）或运行中任务（`●N`）时，展开状态下按钮旁会展示最高优先级的跨项目汇总徽章。左键点击按钮弹出锚定下拉菜单，右键点击弹出当前项目快捷菜单（打开项目、切换项目、复制路径、停止当前项目）。按 `Ctrl+Space` 再按 `m` 打开居中搜索选择器；按 `Ctrl+Space` 后按 `e` 或 `y`，可按路径顺序循环访问上一个或下一个运行中的项目。三个可配置动作依次为 `project.switch`、`project.prev`、`project.next`。

下拉菜单与选择器按「当前项目 → 需关注运行中（`pending` > `error` > `active` > `done`）→ 空闲运行中（MRU）→ 已停止历史（MRU，缺失目录置底）」排序；若存在其他可切换项目，初始光标默认停在首个可切换项目上，便于一键往返切换。各状态使用语义配色区分（当前项目若存在审批或错误仍保留告警色）。在选择器内按 `Ctrl+X` 或右键点击项目行，可直接停止运行中项目（经确认；停止当前项目会提示 detach 当前终端）、将已停止项目移出历史或复制路径。点击已删除的历史目录（`? Missing`）会弹出清理确认框，支持一键从历史移除。最近访问的 50 个目录保存在全局配置旁的 `<配置文件名>.projects.json`。

本功能适用于相同配置下的本地 daemon，包括本地 `dodo mux attach`。旧版 daemon 需要在任务结束后用新版二进制重新启动才能支持切换。`--no-daemon` 和远程连接保留原有界面。

## 后台守护进程

在 macOS / Linux 上，`dodo .` 默认启动或复用该目录的后台守护进程，再把界面附着上去。**支持多个终端同时附着到同一个守护进程同步展示与操作**：在 B 终端运行 `dodo .`（或 `dodo mux attach`）时，A 终端不会关闭，所有终端按最小公共窗口尺寸实时同步画面（较大窗口边缘显示边框与尺寸提示，顶栏显示 `⧉ N clients`），任一终端缩放或脱离后其余终端自动调整尺寸。关闭单个终端窗口或按 `Ctrl+Q` 只会 detach 当前终端并输出后台运行提示，其余终端以及 Workspace、终端和 Agent 继续保持运行。Windows 上不支持守护进程，始终以前台模式运行。

```sh
dodo --no-daemon .          # 前台运行，退出即结束
dodo --list-daemons         # 列出运行中的守护进程与已连接终端数（CLIENTS）
dodo mux ls --daemons       # 同上，支持 --json 输出完整状态
dodo --remote user@host /srv/repo   # 通过 SSH 桥接附着（或自动拉起）远端守护进程，零新增公网端口
dodo mux --remote user@host ps      # 任意 dodo mux 命令均支持 --remote 通过 SSH 控制远端工作台
dodo search-sessions "jwt" --all    # 跨会话全文搜索内置 dodo Agent 历史记录（支持 --role / --regex / --since / --json）
dodo --kill-daemon .        # 停止当前目录的守护进程（--force 强制）
dodo --kill-all-daemons     # 停止所有守护进程
```

在界面中，命令面板的 **Shutdown Daemon** 会停止守护进程、断开全部附着终端并关闭其中的所有面板。

## 多 Agent 任务编排

[编排指南](orchestration.md)包含 Worker 派遣、DAG、任务回报、决策、集成及定时工作流。

## `dodo mux` 自动化

在 dodo 面板内无法嵌套启动交互界面，包括 `dodo --no-daemon`、`dodo --remote` 和 `dodo mux attach`。要新开面板可用 `dodo mux split`，要另开工作台请从外部终端启动。面板内仍可使用非交互命令。

`dodo mux`（别名 `dodo mx`）是类 tmux 的 AI 工作台命令行控制面，支持无头编排、事件驱动等待、OSC 133 Shell Integration、流式订阅与 Agent 远程审批。完整参数见 `dodo mux help`。

```sh
dodo mux start .                                   # 无界面启动（或复用）守护进程
dodo mux stop .                                    # 停止守护进程（-f 强制，--idle 仅空闲时）
dodo mux ls --json                                 # 列出 Workspace、Tab 与面板（含实时 CWD/前台进程/AI Agent 检测）
dodo mux list-panes                                # 表格列出面板；* 聚焦，Z 放大，H 已隐藏
dodo mux new-tab --agent pi                       # 在新标签页启动已安装 Hook 的 Pi
dodo mux split -x --agent codex                   # 在右侧分屏启动 Codex，改用 -v 向下分屏
dodo mux split -v -k terminal -c ./api --title srv # 向下分出终端，支持自定义目录、标题、--ratio、-b
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                      # 无状态快速执行，返回干净输出与退出码
dodo mux exec --in-pane -t srv "pwd"               # 在真实终端 Shell 中执行，保留 cd/export/venv 状态
dodo mux capture -t srv -S 200 -J --last-cmd --json # 抓屏（-J 拼接软换行，--last-cmd 仅取上次 OSC 133 命令输出）
dodo mux wait -t agent --idle --blocked --stall 120s --error  # 事件驱动等待完成/审批阻塞(10)/卡顿(11)/错误(12)/超时(124)
dodo mux prompt -t claude "fix failing tests" --wait --stall 120s --json  # 一等 Agent 提问并区分 completed/blocked/stalled/error
dodo mux ports --all                                     # 零 CGO 探测各终端进程树监听 TCP 端口（--all 汇总所有守护进程）
dodo mux ps --all                                        # 跨 Worktree 总览：Git dirty/ahead/behind、Agent/阻塞状态、Diff 与端口
dodo mux events --json                             # 订阅工作台实时事件流（NDJSON）
dodo mux follow -t srv                             # 流式跟踪终端新增输出
dodo mux shell-init zsh                            # 输出 OSC 133 + OSC 7 Shell 集成脚本
dodo mux permissions --json                        # 列出待审批权限请求
dodo mux approve --allow                           # 远程审批（--allow | --always | --deny | --cancel）
dodo mux agent mode plan                           # 控制 Agent（cancel|mode|model|switch|queue|clear|compact|rewind）
dodo mux new-workspace --worktree fix-auth --wait-setup  # 新建 Worktree 并等待 copyFiles/setup 完成（可传 --no-setup）
dodo mux kill-workspace w2 --remove-worktree             # 关闭并清理 Worktree（先执行 teardown，可传 --no-teardown）
dodo mux scripts                                         # 列出项目快捷命令（.dodo/config.jsonc + package.json / Makefile）
dodo mux run-script test --wait                          # 执行项目快捷命令（支持 --restart / --popup / --in-pane / --wait）
dodo mux open main.go:42                           # 在 Files 只读预览面板打开指定文件
dodo mux hide -t srv && dodo mux show -t srv       # 隐藏保活 / 恢复面板（或 toggle terminal|diff|files|agent）
dodo mux new-tab -k terminal --title logs          # 三层模型 Tab 管理（list-tabs/switch-tab/rename-tab/kill-tab；kill-tab 支持 `-t w1:t2` 或面板引用）
dodo mux swap-pane w1:t1:p1 w1:t1:p2               # 交换面板位置；另有 respawn-pane / rename-pane / rename-workspace
dodo mux kill-pane w1:t1:p4                        # 关闭面板（忙碌的 Agent/终端需传 -f/--force）
dodo mux dump-layout > layout.json                 # 导出声明式布局模板
dodo mux apply --new-workspace layout.json         # 一键重建多 Tab/分屏工作区
dodo mux batch < ops.jsonl                         # 单连接批量执行多条控制 RPC
```

目标（`-t`）写法：留空 / `active` / `.` 表示当前面板（在 dodo 终端与内置 Agent 子进程内默认注入 `$DODO_DAEMON_SOCK` / `$DODO_PANE_REF` / `$DODO_PANE_UID` / `$DODO_WORKSPACE_REF`）；**规范稳定句柄**为带作用域的 `w1:t1:p2`（以及 `w1:t1`、`w1`）或跨重启持久化的不透明 UID（`pn_<hex>`、`tb_<hex>`、`ws_<hex>`）；`last` / `next` / `prev` / `left` / `right` / `up` / `down` 表示相对/方向定位；`term` / `agent` / `diff` / `files` 会依次检索当前 Tab 可见面板、隐藏保活面板、其他 Tab 与其他 Workspace；`ws:pane` 支持跨工作区定位（如 `w1:term`、`fix-auth:t2:p3`）；还支持 `uid:`、`ref:`、`title:`、`cwd:`、`agent:`、`state:busy|idle|perm|hidden` 谓词选择器。

## 无头运行

```sh
dodo --doctor                                   # 检查工具链与内置 dodo Agent
dodo --agent-run "explain main.go"              # 无头运行一次内置 dodo
dodo --agent-run "fix the failing test" \
     --agent-mode auto --agent-auto-approve \
     --agent-max-steps 50 --agent-max-cost 2 --agent-timeout 30m --agent-json
```

`--agent-run` 的退出码：`0` 完成，`1` 出错，`2` 取消、达到步数或预算上限、`max_tokens` 或模型拒绝。`--agent-provider` / `--agent-model` 可临时覆盖模型；`--agent-trust-workspace-mcp` 允许启动工作区里 `.dodo/mcp.json` / `.mcp.json` 声明的 MCP 服务器。

## 配置

配置文件：`<UserConfigDir>/dodo/config.json`

- macOS：`~/Library/Application Support/dodo/config.json`
- Linux：`~/.config/dodo/config.json`
- Windows：`%AppData%\dodo\config.json`

可以用 `--config <path>` 指定其他位置。API Key 保存在配置文件旁的 `config.json.agent-secrets.json`（权限 `0600`），可以用 `/apikey` 写入，也可以通过各 Provider 的 `apiKeyEnv` 环境变量提供。在界面中保存的设置（主题、模型、API Key 等）会通知同目录的其他守护进程重新加载；手动编辑配置文件后，需要重启守护进程（`dodo --kill-daemon .` 后再运行 `dodo .`）才会生效。

完整示例见 [`config.example.json`](../config.example.json)。常用字段：

| 字段 | 说明 |
|---|---|
| `theme.name` | 选择 Dodo Dark（`dodo`）、Dodo Mint（`dodo-mint`）、Dodo Iris（`dodo-iris`）、Dodo Frost（`dodo-frost`）、Tokyo Night（`tokyo-night`）、Catppuccin Mocha（`catppuccin-mocha`）、GitHub Light（`github-light`）或自定义主题。Auto（`auto`）跟随终端明暗，默认配对 Dodo Dark 和 GitHub Light。Terminal Default（`terminal-default`）沿用终端配色。旧主题仍可通过配置名使用，当前选用的旧主题会出现在对应的选择列表中。切换主题时保留已设置的 `theme.dark` 和 `theme.light`。 |
| `mouseCapture` | 是否捕获鼠标（默认 `true`）。关闭后可以用终端原生的方式选择文字，但点击和拖动不再生效 |
| `activityIcons` | `auto`（默认，按终端能力选择）/ `nerd` / `unicode` / `ascii`；终端字体缺少符号时用 `ascii` |
| `shell` / `shellArgs` | 终端面板使用的 shell |
| `terminalScrollback` | 终端回滚行数（默认 10000，修改或热重载后会即时作用于运行中的终端） |
| `extraPaths` | 查找外部工具（`git`、`rg`、`gh` 及内置 Agent 命令）时额外搜索的目录，支持在 Settings 中热修改 |
| `tools` | 按工具 ID 显式覆盖可执行文件路径（如 `git`、`rg`、`gh`），支持在 Settings → General → Tools 中管理 |
| `keybindings` | 全局快捷键自定义映射（`"<按键>": "<命令ID>"`，设为空字符串 `""` 可解绑默认快捷键，例如 `{"alt+t": "", "ctrl+alt+t": "pane.terminal", "f9": "app.settings"}`）。修改后会实时反映在命令面板的快捷键徽标中 |
| `worktree` | Git Worktree 生命周期（仅受信任项目生效）：`copyFiles`（如 `[".env", ".env.local"]`）、`setup`（创建后脚本）、`teardown`（删除前脚本）、`setupTimeoutSec` / `teardownTimeoutSec` |
| `scripts` | 项目快捷命令（仅受信任项目生效）：支持字符串简写（`"test": "go test ./..."`）或对象（`cmd`/`cwd`/`env`/`mode`: `once`/`service`/`popup`/`title`）；支持在 `Ctrl+K` 命令面板与 `dodo mux scripts` / `run-script` 中一键执行，并自动只读发现 `package.json` / `Makefile` 目标 |
| `agentReview.defaultViewMode` | Diff 审阅默认视图模式（`unified` / `split`） |
| `agents.<id>` | 外部终端 CLI Agent（如 `claude`、`codex`、`gemini`）在 `dodo hook` 下的钩子策略：`hooks`、`inheritHooks`、`disabled` |
| `nativeAgent.defaultProvider` / `defaultModel` / `defaultMode` | dodo 默认的 Provider、模型与模式 |
| `nativeAgent.providers.<id>` | Provider 定义：`kind`（`anthropic` / `openai-chat` / `openai-responses` / `gemini`）、`baseURL`、`apiKeyEnv`、`models`、`headers` |
| `nativeAgent.maxStepsPerTurn` / `maxCostUSDPerTurn` | 每轮步数与费用上限，`0` 表示不限 |
| `nativeAgent.autoCompact` / `compactionThreshold` | 上下文达到阈值时自动压缩 |
| `nativeAgent.backgroundCompaction` | 默认关闭。开启自动压缩且未设置单轮费用上限时，在接近阈值时提前生成摘要。未使用的摘要也可能计费 |
| `nativeAgent.sensitiveFilePolicy` | 访问 `.env*`、`*.pem`、`*.key` 等敏感文件时的策略 |
| `nativeAgent.requireCommandPermission` | `false`（默认）时 auto 模式只对高危命令弹审批；`true` 时构建、测试等普通命令也需审批 |
| `nativeAgent.mcpServers` | MCP 服务器（`stdio` 或 `http`）。在 Settings → MCP 中增删改、切换信任工作区或配置绑定凭据（`0600` `.agent-secrets.json` 中的 `mcpSecrets`）会自动热重载运行中的会话，无需重启 |
| `nativeAgent.hooks` | 在 `PreToolUse` / `PostToolUse` / `PostEdit` / `Stop` 事件上运行的命令 |
| `nativeAgent.skills` | Skills 开关与额外目录。默认会读取项目内的 `.dodo/skills`、`.claude/skills`、`.agents/skills`，以及 `~/.claude/skills`、`~/.agents/skills` |
| `nativeAgent.ui.thinkingDisplay` | thinking 的显示方式：`stream_collapse`（默认）/ `collapsed` / `expanded` |

旧版本配置中多余的字段会被静默忽略，不会报错。命令面板中的 **Reload Config** 或 Unix `SIGHUP` 会热重载 `config.json` 与 `.agent-secrets.json`（含主题、快捷键、工具路径、终端回滚行数与 MCP 连接）。
