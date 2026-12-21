# 多 Agent 任务编排

源码构建后可在项目根目录执行 `export PATH="$PWD:$PATH"`，仅影响当前 shell 及子进程。受管 Pane 也可通过 `DODO_CLI` 取得守护进程的可执行文件路径。

在项目根目录用 `dodo mux start .` 启动守护进程。确保当前版本的 `dodo` 和需要的 CLI 在 PATH 中，外部 Agent 已登录，原生 Agent 已配置模型。工作台内按 Ctrl+K 搜索 Tasks，查看状态、活动记录、Worker、Diff、决策和重试选项。

## 从一条任务开始

```sh
dodo worker start --agent codex --task "为解析器补充边界测试" --request-id parser-tests-01 --json
dodo run list --json
```

保存回执里的 `runId`、`taskId` 和 `workerId`。`dispatching` 表示已经受理，`delivery=argv` 表示程序已用任务参数启动。外部 CLI 可能还在等待登录、信任或权限。相同请求重发时复用原参数和请求 ID，最新状态以 `task show` 为准。

## 并行与依赖

```sh
dodo run create --title "登录改造" --max-parallel 3 --json
# 将回执中的 runId 赋给 RUN
dodo task create --run "$RUN" --id api --agent codex --task "实现 API"
dodo task create --run "$RUN" --id ui --agent claude --task "实现页面"
dodo task create --run "$RUN" --id review --depends-on api,ui --agent dodo --task "检查上游接口契约"
dodo task wait review --run "$RUN" --timeout 10m --json
dodo run events "$RUN" --since-seq 0 --json
```

默认每个 Run 最多并行三个任务。上游全部成功后，下游会收到摘要、文件引用和工作目录路径。不同 Worktree 的文件需要单独集成。默认 `new` 从项目根目录的 HEAD 创建，`new-child` 从协调者工作目录的 HEAD 创建，均不包含未提交内容。`current` 复用当前目录，`existing:<工作区>` 指定已有工作区。非 Git 项目显式选择 `current`。

`task wait` 超时返回 124，任务继续。`--retries N` 为失败设置最多 N 次额外尝试，默认 0。守护进程重启、进程消失且无法确认结果时标记 `unknown`，先核查旧进程和工作目录，再用 `dodo task retry api --run "$RUN" --agent claude` 重派。`dodo worker stop <workerId>` 只针对该次派遣。数据库位于配置目录下的 `orchestration`，按项目保存任务、提示词、结果和事件，请勿在任务中写入密钥。

## 回报、决策和唤醒

在 Worker 的环境中执行以下命令。请求决策后等待答复，再继续执行并回报。

```sh
dodo task ask --question "使用哪套接口？" --option v1 --option v2
dodo worker done --status succeeded --summary "接口和测试已完成" --evidence "go test ./api" --artifact api/api.go
```

主控通过 `dodo gate list` 查看问题，执行 `dodo gate resolve <gateId> --choice 2` 选择第二项。没有选项时直接填写答案。失败用 `--status failed`，普通 Stop Hook 和 Inbox 消息均不能提交任务结果。

```sh
dodo inbox send --to "run:$RUN" --kind question "需要确认接口版本"
dodo inbox send --to task:api --kind status "前端已更新"
```

逻辑地址支持 run、task、dispatch、worker。多个 Run 共用同名任务时使用唯一 worker ID。消息注入、已读和回复分别记录。question、reply、blocked、dispatch、handoff、worker_done、worker_failed 会请求唤醒，status 静默送信。

从 Dodo 管理的 Agent Pane 创建 Run 可绑定协调者。原生 Agent 忙时使用后续消息队列。外部 Agent 需要配置 `dodo hook`，且前台程序、空闲状态和输入安全检查通过后才会收到主动投递。普通 shell、无 Hook 或未确认空闲时，使用显式查询。

收到通知后，在接收方 Pane 执行 `dodo run ack <noticeId>`，原生 Agent 可以调用 `NoticeAck`。同一批通知可以重复确认。把文本送进 PTY 只表示已排队，5 分钟内未确认会使用原通知 ID 重投。确认只代表收到通知，任务完成仍需独立回报。重复通知应先核对 Run 状态，避免重复执行。

未解决的决策在进程丢失或守护进程重启后仍有效。必须先回答，再提交成功或重试。回答决策不会将 `unknown` 自动恢复为运行中。重派任务会带上已有的决策答案。

## 审阅与集成

```sh
dodo run artifacts "$RUN"
dodo run diff "$RUN"
dodo run integrate "$RUN"
dodo run verify "$RUN"
```

集成要求所有任务成功，使用相同基线的独立 Worktree。读取当前工作目录，包括未忽略的新文件。路径重叠时暂停并记录冲突。成功后改动保留在单独的集成 Worktree，不自动提交、合并或删除原分支。`verify` 使用临时 Git 索引检查工作目录相对 HEAD 的空白错误，包含未忽略的新文件，并保留原有暂存状态。项目测试仍需在集成目录另行运行。

## 工作流、定时与远程

```sh
dodo workflow validate .dodo/workflows/review.yaml
dodo workflow run .dodo/workflows/review.yaml
dodo workflow schedule .dodo/workflows/review.yaml --every 24h
dodo workflow list
dodo workflow unschedule <scheduleId>
dodo worker start --remote user@host --dir /srv/project --agent codex --task "检查测试" --json
```

[示例](../.dodo/workflows/review.yaml) 使用角色模板和任务依赖。运行及定时工作流要求项目在 Settings 中受信任。定时器使用注册时的 YAML 快照，最短一分钟，守护进程运行时每 15 秒检查，离线错过的多轮合并为一次。同一计划的上次运行仍在执行或阻塞时会跳过本轮，下一周期重新检查。远程命令使用现有 SSH 连接，在目标主机的 Daemon 上创建和查询 Run。

GitHub Actions 在受信任的作业中显式调用 `dodo workflow trigger <file>`。它读取 `GITHUB_EVENT_NAME` 和 `GITHUB_EVENT_PATH`，支持新建 Issue、新建 PR 和失败的 workflow_run，仅传递编号。使用受信任版本的工作流和隔离执行环境，不把外部 PR 中的配置当作可信指令。没有自动安装 webhook 或启用计划任务。
