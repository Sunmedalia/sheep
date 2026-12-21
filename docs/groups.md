# Agent 群聊

在工作台按 Alt+G 打开群聊，用 /add 添加原生 Agent、已安装的 CLI 或正在运行的 Agent。点击成员可跳转到对应窗格处理授权。切换群时，每个群分别保留草稿和输入历史。

## 添加成员与切换群

- 点击左侧栏顶部的下拉菜单，在 **Spaces、Agents、Groups** 之间切换。侧栏聚焦时用 Tab 和 Shift+Tab 循环切换。
- 在 **Groups** 中点击群名打开群聊，右键可管理成员、归档/取消归档及切换显示已归档群（已归档群为只读，取消归档后恢复发消息、派发与成员变更）。点击 **+ Group** 或按 `n` 新建群（可在弹窗中选择编队预设），按 `a` 切换显示已归档群。仍可使用 `/new review`、`/new review --preset review-council`、`/presets`、`/archive` 和 `/switch`。同一工作区的每个群都有独立标签页，重复打开会回到原来的标签页。
- 编队预设（`groupPresets`）内置 `review-council` 与 `pair-dev`，可在全局 `config.jsonc` 或受信任项目 `.dodo/config.jsonc` 中按名称合并覆盖，一次配置 `description`、`topic`、`policy` 与 `members`（含 `agent`/`alias`/`role`/`provider`/`model`/`effort`/`privilegeMode`/`worktree`/`hidden`）。若某外部 CLI 未安装，建群仍会成功并汇总已添加与跳过成员。
- 输入 `/add`，选择 **Launch** 后点击模型、推理强度或工作区字段，从弹窗中选择。模型列表支持搜索。没有合适的选项时，可输入完整模型 ID 或保留 CLI 默认值。Tab 切换字段，Enter 打开选项，Esc 返回，Ctrl+S 添加。**Attach** 沿用运行中会话的设置。各工具的参数见[启动方式](group-agents.md)。
- 在成员 **Edit** 表单中，对新建（spawned）成员可热编辑别名、角色、模型、推理强度与工作区模式，并保留原成员 ID 与会话记忆（`group_member_memory`）。离线成员保存后下次 **Reopen** 直接生效；在线成员可选择“仅保存（下次 Reopen 生效）”或“保存并立即重启窗格”。附加（attached）成员仍禁止覆盖启动参数。
- 右侧栏顶部同一行提供 **Members N** 与 **Manage** 两个标签页，在侧栏内直接完成成员搜索、**Open / Reopen / Hide / Edit / Remove** 操作，不再弹出遮挡聊天记录的大弹窗；输入 `/members` 或按 `m` 会直接切换到 **Manage** 标签页并聚焦搜索框。窄屏（无法展开右侧栏）下仍自动使用居中弹窗。Ctrl+N 添加成员。
- 从群聊打开成员会话后，群聊创建的成员窗格顶部会常驻 **Hide** 按钮（单窗格标签页顶部与分屏窗格工具栏均保留），也可按底栏 **Hide & return to group** 或依次按 Ctrl+Space、Backspace。隐藏会保留进程和成员，下次点击同一成员即可继续。若成员独占标签页，Dodo 会将它收回同工作区的群聊标签页，或在原位置显示群聊。工作区重启恢复后仍会保留归属关系。
- 手动关闭 Agent 窗格不会删除群成员：成员会转为 **Offline** 并保留原有 Agent、模型、思考强度与角色配置。点击离线成员卡片、**Manage** 标签页中的 **Reopen** 或右键菜单中的 **Reopen pane / Restart in background** 即可重新打开。点击成员旁的 `×`（ASCII 下 `[x]`）、**Remove** 或输入 `/remove @pi`，经确认后才会真正移除成员。
- 新建 Codex 成员时，**Privilege mode** 默认选中 `full`，关闭命令沙箱和审批。只在可信工作区使用。也可选 `workspace-write`、`read-only` 或 `default`（沿用 Codex 设置）。旧成员升级后保留原设置。修改后可用 **Save & Restart now** 立即生效。
- Codex 启动时，Dodo 会等待输入框就绪。看到 **Needs approval** 时，打开成员窗格查看并处理信任或授权提示。Codex 直接收到当前任务，生成中的正文可在群里预览，只有完整回复进入历史。
- Codex 和 agy 的群聊回复通过本轮专用标记从 Stop 事件或终端回收，沙箱内无需执行回复命令、连接 socket 或写入 Dodo 数据库。缺少标记或有多份完整答复时，Dodo 不会把终端历史当作回复。此路径不支持命令式交接。

## 查看成员与消息

- 群聊窗格的可用宽度达到 108 列时，右侧显示成员侧栏，卡片展示成员状态（原生 Agent 运行中会显示当前工具/步骤摘要、外部 CLI 显示当前工具）、已耗时、模型、思考强度（如 `high` / `xhigh` / `medium`）、原生 token 用量汇总以及角色、后台/worktree 标签。待授权的成员排在最前面，支持滚轮和滚动条浏览。点击成员跳转到对应窗格，右键打开查看详情与管理菜单，点击 `×`（ASCII 下为 `[x]`）移除成员。
- 右侧成员栏支持收起与拖拽调整宽度：点击标题栏右侧的 `◨`（ASCII 下为 `>`）或在浏览模式下按 `]` 收起/展开侧栏（收起后顶部状态栏右侧保留 `◨ Members N` 入口，存在审批/运行中成员时高亮显示，输入框上方仍会提示活动状态）；按住左侧分隔线（`⋮`）左右拖动可调整宽度，向右拖过阈值自动收起。
- 窄屏下，正在工作的成员、当前工具/步骤与已耗时以及授权提示显示在输入框上方。
- 点击 Members 或输入 `/members` 搜索全部成员。按 Tab 进入浏览模式，按 `m` 打开成员列表，按 `/` 打开群内消息搜索，按 `i` 回到输入框。补全菜单打开时，Tab 接受当前候选，Esc 关闭菜单。
- 顶部显示全群或当前聚焦轮次（宽度允许时附带轮次已耗时/总耗时），并保留 `Decisions N` 入口；底部预览收件人。输入框与 Dodo 原生 Agent 输入框一致，随内容自动扩展（最多 15 行正文加滚动条），支持 Shift+Enter 换行、长粘贴折叠预览、`Ctrl+Z`/`Ctrl+Y` 撤销重做、`Ctrl+R` 反向搜索历史以及 `@`/`/` 模糊高亮补全。看到 Note only 时，发送消息不会唤醒 Agent。
- 群命令会与群聊创建的成员会话联动：`/stop [@alias]` 取消派发并向运行中的外部 CLI 发送 `Esc`；`/clear` 清空消息与上下文摘要并重置群聊创建的成员窗格（不触碰附加的外部窗格）；`/compact [@alias]`（或 `dodo group compact <group> [@alias]`）触发群聊创建的成员压缩并刷新静态上下文摘要。
- 时间线默认加载最近 120 条消息，存在更早历史时顶部显示可点击的 `↑ Load earlier messages...` 行（浏览模式滚动到顶时按 `Enter` / `Up` 也可增量加载上一页，并保持滚动锚点不跳动）。每群独立保留已展开的分页窗口。
- 右键消息头（或点击右侧 `#N` 元信息）可打开消息操作菜单：**Focus round #N**（聚焦该消息所属轮次）、**Reply to #N**（直接回复所选消息，空草稿会自动填入该成员的 @提及）、**Copy message**（复制原始 Markdown 并显示 Toast 提示）。
- 输入 `/search [query]`（或在浏览模式按 `/`）可按正文、发送者别名或消息代码实时搜索全群历史（安全转义 SQLite LIKE 通配符），点击结果聚焦对应轮次。
- 消息中的 `@path` / `@path:L1-L2`（含带空格的 `@"my file.go":L12`）会在时间线下方显示紧凑的文件引用条；点击引用可在只读文件预览窗格中打开对应文件并定位到起始行，文件缺失或路径越界时以 Toast 提示。
- 多轮同时暂停时，点击暂停提示并选择轮次，查看上下文后点击 Continue 恢复该轮。

## 一次联合评审

在 /policy 里选择 independent。假设群里已有 codex、claude 和负责汇总的 dodo，先发送第一行，等两位评审结束后再执行后续操作。

```text
@codex 检查行为回归，@claude 检查测试遗漏。只读评审，列出路径、行号和证据。
/round
/critique
/summarize @dodo
/council @codex @claude --chair @dodo 检查 auth 中间件安全性，只读并列证据。
/decision 先补并发回归测试，再改调度逻辑。
/decisions
/task @codex 为并发派发补回归测试，只修改测试文件。
/tasks
/round all
```

- 输入时，底栏预览将唤醒的成员。普通消息默认只有提及成员才派发。群内人类发言可以使用 @all。
- /round 聚焦最新一轮，/round 12 定位到第 12 条消息所属的讨论。聚焦期间发送的消息继续该轮。点击顶部轮次栏切换聚焦，/round all 返回全群。默认时间线显示最近 120 条，/export 导出全部。
- /retry @成员 [编号] 仅重试该成员最后一次失败或超时的人类请求。也可以点击请求下方的 Retry。确认前请检查外部程序是否已完成部分工作。重试仍受原轮时限和次数限制。
- /critique [@成员...] [编号] [--no-anonymous] 在当前轮次无活跃派发且已有至少 2 份不同评审员初审答复时，发起 Stage 2 匿名交叉质询。默认匿名模式会将同伴答复去标识化并按确定性哈希打乱为 `Response A / Response B / ...`（隐藏真实 `@alias` 与 `agentId`，转义 HTML 并标注 `untrusted="true"`，同时排除自身答复以消除自恋偏差），要求按 `P0-P3` 严重度、置信度与证据位置指出误报、遗漏与分歧，并严格禁止再次交接（防无限互评循环）。
- /council @评审1 @评审2 --chair @汇总人 <指令> 一键启动三阶段 Council 评审闭环：Stage 1 强制冻结 `independent` 盲审 -> 至少 2 份有效初审回复后自动进入 Stage 2 匿名 `/critique` -> 至少 2 份有效质询回复后自动触发 Stage 3 `/summarize @chair` 综合裁决。任一阶段因超时/失败不足 2 份有效答复或被 `/stop` 取消时，自动发布系统通知并优雅中止后续阶段。
- /summarize @成员 [编号] 只唤醒指定成员，要求区分共识、分歧、证据与待决事项。当轮次包含 `critique` 阶段答复时，会自动为“原问题 + Stage 1 初审 + Stage 2 交叉质询”分层预留预算，并提示输出共识、分歧、已证伪误报、按 `P0-P3` 排级的最终清单与待决事项。汇总占一次预算。/decision 记录结论，不会唤醒成员；已确认的人类决策会作为 `<group_decisions>` 常驻注入后续上下文信封（独立配额 `min(contextMaxBytes/5, 2048)`，普通模式与 independent 模式均可见，超出配额保留最新决策并标明省略条数），与 Discussion context 自动去重。通过 `/decisions` 或顶部 `Decisions N` 可查看最近 50 条决策并点击聚焦对应轮次（CLI `dodo group decisions --limit` 最高可查 500 条）。
- /task @成员 指令 经确认后使用该成员的 Agent 类型启动独立 Worker，基于项目 HEAD 新建 Git worktree。默认仅发送你填写的任务指令；若当前轮次存在人类通过 `/decision` 记录的结论，确认弹窗会展示这些结论全文，并提供“仅发送指令启动”和“附带本轮已确认决策启动”两个选项（同伴讨论消息绝不会被自动带入 Worker 指令）。群里先显示已创建和 Run、Task 编号，收到启动回执后再显示已启动或失败；三分钟内未收到回执时会提示启动状态待确认。当 Worker 进入终态（`succeeded` / `failed` / `cancelled`）或 `blocked`（等待决策门/权限）时，系统会以 `system` 身份幂等回流一条结果消息到原群原轮次（含状态、Run/Task ID、分支/worktree、结果摘要或原因、可用的 `git diff --stat` 简短摘要，以及 `/tasks` 查看 Diff 或 `@成员` 复审提示），即使 daemon 重启也会自动补发且绝不重复发帖、不会自动唤醒任何 Agent。通过 /tasks 查看结果、Diff 和审批。支持 dodo、codex、claude 和 gemini，详见[任务编排](orchestration.md)。
- /stop [@成员] 在聚焦时只停止该轮，返回全群后作用于所有轮次。停止会清除范围内的待交接请求，取消仍在执行的原生调用并保留已有回复。外部程序可能仍在运行，必要时跳转检查。移除附加成员会保留原窗格。

## 从 CLI 操作

```sh
dodo group presets [--json]
dodo group create review --preset review-council
dodo group create review --mode independent --max-dispatches 12 --max-parallel 3 --round-timeout 600
dodo group list --all | --archived
dodo group archive review
dodo group unarchive review
dodo group edit review dodo --model provider/model --effort high [--worktree shared|worktree] [--restart]
dodo group candidates --group review
dodo group add review --agent codex
dodo group add review --agent claude
dodo group add review --agent dodo
dodo group send review '@codex @claude 独立评审当前分支，只读并列证据' --wait --timeout 5m --json
dodo group round review --json
dodo group critique review [--targets @codex,@claude] [--no-anonymous] --json
dodo group council review --reviewers @codex,@claude --chair @dodo [--no-anonymous] [--wait] [--timeout 10m] "评审当前分支并发安全" --json
dodo group summarize review @dodo
dodo group decision review "先补并发回归测试，再改调度逻辑。"
dodo group decisions review --json
dodo group search review "100%_" --limit 30 --json
dodo group history review --before 121 --limit 50 --json
```

新消息默认开启一轮。可用 send --reply-to 指定父消息编号或代码。round 可传该轮任意消息编号或代码，省略时选最近一条人类消息所在的讨论。新建原生成员可用 `--agent dodo --model provider/model` 选择已启用的模型。

`send --wait` 仅等待初始收件人。全部回复时退出码为 0，任一派发失败、取消或到达派发时限时为 1，命令本身等待超时时为 124。等待超时后可再查看 round 确认进度。

多轮同时暂停时，先用 `dodo group show review` 查看轮次，再通过 `dodo group continue review --round 12` 恢复指定轮次。`dodo group stop review @codex --round 12` 只停止这一轮中 codex 的工作。省略 `--round` 的 stop 作用于全群。

## 恢复离线成员的记忆

点击 **Reopen** 后，群里创建的 Dodo 原生成员会优先恢复它在当前工作区的原会话。看到 “previous session restored” 时，可以直接在窗格中接着聊。手动附加的个人会话不会被复制。

外部 CLI、升级前未保存会话编号的成员，或原会话不可用时，重新打开后在群里发一条 `@成员 继续上次的工作`。Dodo 会把近期群聊记录随这条新请求一起发送，包括之前的讨论和回答。重新打开本身不会发起模型调用，也不会重新执行旧任务。之后的普通消息恢复增量发送。

普通群聊默认最多回看 20 条消息，历史上下文预算为 12 KiB。长消息会截断。聚焦轮次和独立评审仍遵循下方的上下文规则。移除成员再用同名添加不会继承原成员的会话。清空群聊会解除保存的会话关联，不会删除本地原生会话文件。

## 让成员按顺序讨论

在 parallel 或 sequential 群里输入 `/discuss @codex @claude 这个改动还有哪些边界情况？`。Codex 先回答，Claude 会看到它的答复，再补充新证据或指出分歧。至少指定两位成员，也可以使用 `@all`。每位成员只收到一次初始请求，本轮禁用自动交接。这个命令会新开并聚焦一轮，保留群的默认策略。需要追问时直接在本轮 @成员，输入 `/round all` 返回全群。

```sh
dodo group send dev --discuss '@codex @claude 这个改动还有哪些边界情况？' --wait
```

## 控制上下文和成本

新讨论只带上本次请求的前序答复和固定决策。在同一轮追问时，Dodo 优先保留原问题和直接引用的消息，再补入该成员上次回答以来的新内容。长回复共享历史预算，超长时保留开头和结论。压缩仅影响发给成员的上下文，群聊记录仍保留全文。

| 模式 | 派发和上下文 |
| --- | --- |
| parallel | 默认并行，初始提示不包含发送后才出现的回复 |
| sequential | 依次执行，后面的成员可以看到前面的答复 |
| independent | 为评审提供人类上下文，排除同伴答复并禁用交接。汇总时再读取对应轮次的回复 |

已有 Agent 会保留自身会话记忆。独立评审只隔离自动注入的讨论内容。如需全新上下文，请新建成员。

每轮沿用开始时的派发模式和整轮时限。调整群策略可以收紧交接权限，已发起的独立评审始终禁止交接。升级前已有轮次以升级时的群策略为准。待交接的目标绑定到原成员和窗格。旧版只记录了别名的交接会保留在暂停列表，需停止对应轮次后重新发送。

默认每轮最多 12 次派发，每群最多同时运行 3 个成员，整轮限时 600 秒（含排队时间），最多连续交接 3 次。等待权限期间单次回复计时暂停，整轮时限仍然有效。/continue 1 允许恢复后的链再交接一次，不会增加整轮预算。额度用尽后可另开一轮或调整 /policy。

消息附带的 `@file[:L1-L2]` 引用会经工作区根目录校验（拒绝绝对路径、`..` 越界及指向仓外的符号链接）后消费：原生 Agent 会同时收到去重后的 `focusPaths`；上下文信封会注入独立的 `<referenced_files>` 区块（带行号的指定行范围片段或仅路径元数据），跳过二进制、超大及敏感文件内容，字节预算不超过剩余上下文预算的 1/3 且总计不超过 3072 字节，并按 UTF-8 与 HTML 转义边界安全截断。

Agent 回复默认通过 GroupPost 的 handoff_to 或 group reply --handoff 显式交接。--agent-mentions off 禁止交接，--auto-mentions on 开启正文提及自动派发，--agent-broadcast on 允许代理广播。Hook 和 PTY 兜底文本不会自动派工。

外部终端需要可验证的前台 Agent 和括号粘贴支持。Windows 本地终端只允许直接运行的 Agent .exe，且必须能确认它是对应作业中的唯一进程。通过 shell 或脚本启动的进程无法接收自动派发。重启工作台恢复出普通 shell 后，先重新运行 Agent，再移除旧绑定并附加当前进程。无法确认轮次的 Stop 不会直接提交为回复。优先使用[显式回复协议](../.agents/skills/dodo/references/group.md)。

外部 CLI（Claude Code、Codex、Gemini、OpenCode、Cursor、AGY 等）也可挂载内置本地 Group MCP Server（`dodo mcp group`），通过标准 MCP 工具（`group_reply` / `group_read` / `group_members` / `group_decisions` / `group_round` / `group_search`）直接收发与交接，详见 [Group MCP Server 指南](group-mcp.md)。
