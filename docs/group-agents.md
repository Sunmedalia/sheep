# 群组 Agent 的启动方式

`/add` 里的 **Launch** 启动交互式会话。**Attach** 只设置成员别名和角色。选用默认模型或默认强度时，Dodo 省略对应覆盖项，沿用该工具的设置。

也可在终端中指定同样的选项。下面以 Pi 为例，请把模型换成 `pi --list-models` 列出的 ID。

```sh
dodo group add review --agent pi --as reviewer --model provider/model --effort high
```

## Codex 权限

在 **Launch** 或 **Edit** 中选择 **Privilege mode**，或在预设成员中填写 `privilegeMode`。新成员默认使用 `full`，具备当前用户的文件和命令权限。仅在可信环境中使用。原有成员沿用原设置，已运行的附加窗格保持自身权限。

| 选项 | Codex 启动参数 |
| --- | --- |
| `full` | `--sandbox danger-full-access --ask-for-approval never` |
| `workspace-write` | `--sandbox workspace-write --ask-for-approval on-request` |
| `read-only` | `--sandbox read-only --ask-for-approval on-request` |
| `default` | 沿用 Codex 配置 |

```sh
dodo group add review --agent codex --privilege-mode read-only
dodo group edit review codex --privilege-mode workspace-write --restart
```

省略 `--restart` 时，修改在下次重新打开成员时生效。权限选项不代替项目或 hook 信任确认。

## 参数与选项来源

下表的 `ID` 和 `LEVEL` 为占位符。参数以交互模式为准。工具版本、项目配置、账号权限都可能影响可用模型。外部 Agent 还会显示同一项目群成员用过的同类模型 ID，历史记录不保证仍可用。

| Agent | 启动参数 | 弹窗的模型来源与限制 |
| --- | --- | --- |
| Dodo | 创建原生会话，设置 provider、model 和 effort | 已启用的提供商与模型，使用 `provider/model` |
| agy | `agy --model ID --effort LEVEL` | `agy models`，列表可能需要几秒才能返回 |
| [Pi](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/cli.md) | `pi --model provider/ID --thinking LEVEL` | `pi --list-models`，不支持思考时只提供默认和 off |
| OMP | `omp --model ID --thinking=LEVEL` | `omp models --json --no-extensions` 返回的选择器和思考档位 |
| [Codex](https://developers.openai.com/codex/config-reference/) | `codex --model ID -c 'model_reasoning_effort="high"'` | `$CODEX_HOME/models_cache.json`，默认目录为 `~/.codex`。有模型级档位时按该列表过滤 |
| [Claude Code](https://code.claude.com/docs/en/settings) | `claude --model ID --effort LEVEL` | 用户设置中的 availableModels，或已配置模型与 sonnet、opus、haiku 别名 |
| Grok | `grok --model ID --effort LEVEL` | `grok models`。本机版本的 `--effort` 是 `--reasoning-effort` 的别名 |
| [OpenCode](https://opencode.ai/docs/models) | `opencode mini --model provider/ID` 或 `opencode --model provider/ID` | `opencode models`。根据本机帮助选择交互式入口，默认配置仍直接启动 opencode |
| Cursor Agent | `cursor-agent --model ID` | `--list-models` 需要登录。支持参数化模型的版本可在 ID 中指定档位 |
| Copilot | `copilot --model ID --reasoning-effort LEVEL` | 用户配置、auto 或自定义 ID |
| Qwen Code | `qwen --model ID` | 用户设置中的模型与模型提供商，以及帮助列出的默认值 |
| [Gemini CLI](https://geminicli.com/docs/cli/model/) | `gemini --model ID` | 用户设置、auto 或自定义 ID |
| [Kilo](https://kilo.ai/docs/code-with-ai/platforms/cli-reference) | `kilo --model provider/ID` | `kilo models` |
| [Kimi](https://moonshotai.github.io/kimi-cli/en/reference/kimi-command.html) | `kimi --model ID --thinking` 或 `--no-thinking` | 使用 Kimi 配置的模型名，思考为 on 或 off |
| [Kiro](https://kiro.dev/docs/cli/reference/cli-commands/) | `kiro-cli chat --model ID` | 自定义 ID |
| [Cline](https://github.com/cline/cline/blob/main/docs/cli/cli-reference.mdx) | `cline --model ID --thinking LEVEL` | 当前提供商的模型 ID，需要对应版本的 CLI |
| [Amp](https://ampcode.com/docs/model-selector) | `amp --model provider/ID --effort LEVEL` | 使用支持模型选择的版本和该模型支持的档位 |
| [Aider](https://aider.chat/docs/troubleshooting/models-and-keys.html) | `aider --model ID` | `AIDER_MODEL` 与用户的 `.aider.conf.yml` |
| [Goose](https://goose-docs.ai/docs/getting-started/providers/) | `GOOSE_MODEL=ID goose session` | `GOOSE_MODEL` 与用户的 Goose 配置，沿用已配置提供商 |
| [Factory Droid](https://docs.factory.com/enterprise/hierarchical-settings-and-org-control) | `droid --settings PATH` | 读取用户默认值和自定义模型 ID。仅在选了覆盖项时生成临时 JSON，内容限于本次会话的 model 和 reasoningEffort，退出时清理 |

## 选择和排查

- 目录加载有 15 秒超时。离线、没登录或工具没有列表命令时，可点 **Enter custom model ID** 后输入，或直接保留默认值。
- 只有部分工具会在目录中给出模型级强度。其余工具显示启动参数支持的档位，具体组合仍由 CLI 和模型服务校验。
- 出现启动问题时，先运行相应二进制的 `--help` 确认安装完整以及版本支持对应参数。可取消 **Keep pane hidden** 查看启动输出。
- 群聊成员需要持续接收消息。一次性执行用的 `opencode run`、`droid exec` 等命令不用于启动群成员。
