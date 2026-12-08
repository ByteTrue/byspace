# ByChief 全量吸收审计

- 审计与补齐日期：2026-12-03
- 原项目：`/Users/zijie/workspace/reference/harness/bychief`
- 原项目基线：`359d1a0320071127b7e4b880b64bb718fc08617b`（`main`，与 `origin/main` 一致）
- 移植前 BySpace 基线：`14245e145fa90a9db05364931fcb6b13d2d6e165`
- 范围：原仓库全部源码、模板、README、测试和 Git 历史，以及当前 BySpace 的 Chief、provider、CLI、Telegram、Web 设置和持久化。
- 排除项：旧数据、旧配置和旧 PATH 入口迁移。用户不再使用独立 bychief，这些不是归档条件。
- 后续演进：Chief 上下文区域、journal checkpoint、空闲运行时回收和时区配置见 [ADR-0004](adr/0004-chief-context-region-in-agents-md.md) 至 [ADR-0007](adr/0007-chief-timezone-is-configuration.md)；下文已按当前代码更新 Dream、CLI、journal 与后台回收的细节。

## 结论

**原项目的用户可见功能与有价值设计已经由当前 BySpace 工作树吸收或映射，原仓库可以归档。** BySpace 没有指向原仓库的 Go import、构建依赖或运行 symlink；归档不会破坏构建。

这次不仅核对名称，还补齐了移植后缺失的 Telegram 控制面、Chief CLI、provider-native 会话、后台任务终态、自定义 workspace、provider 配置和模型目录持久化。独立 gateway/PID/SIGHUP、一次性 provider 进程宿主和未被调用的 ProviderSwitcher 由现有架构替代，无需保留原仓库来维护它们。

归档保留 Git 历史；需要回查时固定到上述原项目提交即可。

## 功能映射结果

| 原能力                                                                       | 当前承接                                                        | 结果                                                    |
| ---------------------------------------------------------------------------- | --------------------------------------------------------------- | ------------------------------------------------------- |
| Telegram pairing、allowlist、群聊、附件、Markdown、streaming、thinking/tools | `internal/chief/telegram.go`、`internal/server/chief_bridge.go` | 已吸收                                                  |
| main/side、切换、列表、归档保护                                              | Home workspace 的 AgentRecord 与 Chief labels                   | 已吸收并统一生命周期                                    |
| `/list all`、archived、`others`/`7d`/ID/unarchive                            | `internal/server/chief_telegram_sessions.go`                    | 已补齐；归档与恢复走真实 runtime/native 级联            |
| `/model [page N]`、当前模型 reasoning 档位                                   | `internal/server/chief_telegram_controls.go`                    | 已补齐每页 8 个模型、页码约束和每行 3 个 reasoning 按钮 |
| `/status` 快捷按钮与 cron 数量、完整 `/help`                                 | `internal/server/chief_bridge.go`                               | 已补齐                                                  |
| workspace/native/global skills、native commands                              | `ManagedSession.GetCommands` 与 Chief inventory                 | 已补齐 project/user 元数据、分组和去重                  |
| `/skill`、`/run_cmd`、动态 slash                                             | `nativeCommandsForTelegram` 与 canonical/sanitize 映射          | 已补齐；command 优先于 skill，未命中保留原 prompt       |
| `/compact [instructions]`                                                    | Pi `Session.Compact` 显式 RPC；其他 provider 保留 slash prompt  | 已补齐 Pi 原语义；OpenCode 沿用其原生路径               |
| `/reload`                                                                    | `reloadChiefSessions`、通用 `restartAgentSession`               | 已补齐 workspace sync 与已加载 provider 会话重载        |
| `chief skills [--all]`、`commands`                                           | `internal/cli/chief_inventory.go`、`chief.inventory.list`       | 已补齐结构化 RPC 与 CLI                                 |
| `session(s) list/main/switch/archive/unarchive`                              | `chief.session.list`、`chief.session.manage`                    | 已补齐 provider-native 历史、消息数和 Chief 状态        |
| cron、Heartbeat、Dream、memory CLI                                           | `internal/cli/chief.go`、`chief_config.go` 与调度器             | 已吸收；`dream run` 等待并输出 summary                  |
| Web 配置与触发                                                               | `web/src/settings/chief-routing-section.tsx`、Chief RPC         | 已扩展，不替代 Telegram 入口                            |
| 模板、8 个内置 skills、5 个脚本、journal/cursor                              | `internal/chief/templates`、`internal/chief/workspace.go`       | 已吸收；旧命令和旧路径已修复                            |

## 后台任务与持久化约束

### Cron

- 空 `SessionKey` 在执行时读取当前默认会话；仍为空则使用临时会话，非空 key 只精确匹配对应 Chief 会话。
- runner 等待 turn 成功、失败、取消或进程退出后才写 `crons.json`，不再把 Prompt accepted 当完成。
- 同一 recurring job 不会重入；失败的一次性任务保留记录、写入 `last_error` 并停用，成功后才删除。

实现位于 `internal/server/chief_bridge.go` 和 `internal/chief/cron.go`，行为测试位于 `internal/server/chief_scheduler_test.go`、`internal/server/stream_conformance_test.go` 和 `internal/chief/cron_scheduler_test.go`。

### Heartbeat 与 Dream

- Heartbeat 等待真实 turn 终态，保留 `HEARTBEAT_OK` 抑制和 mute 行为；prompt 由 `HeartbeatPreamble` 加 `HEARTBEAT.md` 组成（`internal/chief/heartbeat.go:13`）。
- Dream 通过带 `byspace.chief-dream` label 的临时 Chief AgentRecord 运行（`runDreamPrompt`，`internal/server/chief_bridge.go:1514`），结束后丢弃该记录和运行态。
- pi-rpc 协议下由生成的 Pi 扩展强制 Dream 写入范围：`memory/MEMORY.md`、`SOUL.md`、`USER.md`、`.agents/skills`、`memory/wiki`（`chiefDreamToolPolicy`，`internal/server/server.go:3605`）；其他协议没有前置策略，由 `DreamScheduler.Run` 事后校验并回滚范围外改动。
- failed、canceled 和 provider process exit 都返回错误；只有成功才同步 workspace、提交并推进 Dream cursor。
- CLI 的同步 Dream 请求与 Web 的异步触发分开，避免改变现有 Web 交互。CLI 只有 `byspace chief dream status` 与 `dream run`，没有 `dream log`、`dream restore` 或 `dream prompt`。

### Journal、checkpoint 与上下文区域

- `memory/history.jsonl` 只存 archiver 写下的 checkpoint，不存原始 user/assistant 消息；每条带 cursor、timestamp、content 和可选 session_key。
- checkpoint 由临时无工具 Pi agent 在临时目录里生成（`newArchiverAgent`，`internal/server/chief_bridge.go:1567`）；归档位置按 provider timeline 记录在 `memory/.archive_position.json`，位置与 checkpoint 只在成功后一起前进。
- 只有运行时写 journal、`.cursor`、`.dream_cursor` 和归档位置；Chief 会话可读不可写（`chiefProtectedPaths`，`internal/server/server.go:3592`）。该保护由 Pi 扩展实现，非 Pi 协议没有这道写入保护。
- journal 保留最近 1000 条，单条上限 64000 字符；Dream 读取期间不裁剪，且不裁剪越过 Dream cursor 的条目。
- Chief 会话的常驻指令只来自 workspace `AGENTS.md` 里 `<!-- BYCHIEF:CONTEXT:START -->` 与 `<!-- BYCHIEF:CONTEXT:END -->` 之间的生成区域；BySpace 不给 Chief 会话传 SystemPrompt。与模板逐字节一致（trim 后）的文件不进区域，`SOUL.md` 例外。

### 空闲归档与运行时回收

- `chief.sessionTtlMinutes`（读取别名 `idleCompactAfterMinutes`，`0` 关闭）到期后，daemon 每分钟扫一次已加载的 Chief 会话：先写 checkpoint 并归档，成功后同步上下文区域并回收运行时；checkpoint 写不成的会话保留运行时。
- 空闲运行时回收（`internal/server/idlecleanup/idlecleanup.go`）在整族都合格且每个 provider 探针都允许时关闭空闲一小时的运行时；否决或探针失败会重新保护并重算整段空闲时间，没有探针的 provider 永不被回收。
- `agents.idleRuntimeCleanup` 默认 `true`；Chief 会话始终可回收，这是它换上新上下文区域的机制。
- 被回收的运行时是主动关闭：记录落在 `closed` 且没有 `lastError`，不标记失败或需要处理，读请求直接用 daemon 状态或会话文件回答（`internal/server/read_without_resume.go`）。

### Native session 与模型目录

- Pi history 解析保留 native session ID 和消息数；RPC 将 native 历史与 Chief AgentRecord 关联，并保留尚未 flush 的新会话。
- 归档和恢复复用 server 生命周期，不再只修改 AgentRecord 字段。
- 发现的 provider catalog 持久化到 `$BYSPACE_HOME/provider-catalog.json`，按规范化 cwd 和 providers 配置 hash 隔离。
- 静态 fallback 不写入发现缓存；冷启动仍能后台刷新，不会因重启永久停在静态模型。

## 配置与 provider

- `chief.workspace` 支持自定义路径。运行时变更会保留 Home WorkspaceID，并同步已有 Home AgentRecord 的 `Cwd`，不生成新旧双记录。
- Chief 可使用 extends Pi/OpenCode 的派生 provider；不支持的协议回退到 Pi，与其他 Chief 配置路径一致。
- `chief.providerOptions` 传递到通用 AgentConfig。OpenCode 的 plugin `agent` 与 permission/native mode 分开处理。
- `chief.timezone` 与 `chief.timezoneMode`（`auto` 探测宿主时区，`manual` 加载 IANA 名称，未知时回退宿主时区并告警）只决定 cron 与 Dream 的触发时刻，不进上下文区域；只写 `timezone` 而不写 `timezoneMode` 视为手动。
- `chief.sessionTtlMinutes` 与 `idleCompactAfterMinutes` 必须是非负整数；heartbeat 与 Dream 的间隔必须是正整数；Dream 的 `minEntries` 被忽略。
- 清除 model、thinking 或 providerOptions 会同步清除主会话配置。
- daemon 配置校验、Web 协议、公开 JSON Schema 和设置页使用同一组字段。
- OpenCode v1/v2 都支持 native skills/commands；`/command` 与 `/skill` 的重复 skill 投影会去重。

原 `cc_data_dir`/`cc_project` 是内部强制值，不作为用户配置迁回。原 Pi `rpc=false` 是每 prompt 启动一次性进程的 transport 选择；当前 RPC 宿主已覆盖 native history、权限、compact、commands 和 streaming，按映射口径承接该工作流。

## 模板修复

`EnsureWorkspace` 保留用户已有内容，只修复已知旧引用：

- `HEARTBEAT.md` 改用 BySpace daemon heartbeat；
- `USER.md` 改用 `byspace chief memory sync`；
- ClawHub 改用相对 `.agents` 工作目录；
- skill-creator 改用 `.agents/skills`。

这些修复同时覆盖新 workspace 和已有 workspace，避免新 Chief 再调用独立 bychief 或写入 `~/.bychief`。

## 明确替代或退役的设计

| 原设计                                   | 当前处理                                              |
| ---------------------------------------- | ----------------------------------------------------- |
| 独立 gateway、PID、SIGHUP、reload marker | 统一 daemon/service 与 agent runtime                  |
| 独立 PATH 安装和子进程 PATH 注入         | `byspace` CLI 安装与统一 agent 环境                   |
| OpenCode 一次性 `opencode run`           | server/HTTP/SSE session                               |
| Pi 非 RPC 一次性进程宿主                 | 持久 RPC session                                      |
| 旧 `sessions.json`                       | Home AgentRecord、labels 和 native persistence handle |
| 未调用的 OpenCode ProviderSwitcher       | 不迁移 dead API                                       |
| 旧数据和旧 symlink 自动迁移              | 按用户要求排除                                        |

## 验证

已按测试先行覆盖以下边界：

- Telegram 消息和按钮：模型分页、reasoning、归档恢复、skills/commands、动态 slash、compact、reload、status/help；
- cron 终态到 `crons.json`，包含精确路由、临时会话、失败和防重入；
- Dream 成败到 cursor/summary、写入范围与范围外回滚，以及临时会话清理；
- journal checkpoint、上下文区域变更后的回收，以及空闲归档到运行时回收；
- workspace 模板初始化和已有文件修复；
- Pi/OpenCode 协议级 compact、commands、skills、provider agent 和 reload；
- CLI/RPC 的 inventory、native session、配置校验和公开 schema；
- 自定义 workspace、派生 provider、providerOptions 和模型目录重启恢复。

定向 Go、CLI、store、Web Vitest、公开 schema 测试以及 `npm run typecheck`、`npm run lint`、`npm run build` 均通过。`npm run audit -- --no-browser` 的 Go 全量测试、入站字段对账和出站字段对账全部通过；dev daemon 未运行，因此浏览器 conformance 按仓库规则跳过。

未连接真实 Telegram bot 收发消息，也未对生产 daemon 或生产配置做操作；Telegram 使用 fake transport，provider 使用真实协议帧或 HTTP fake 验证。归档判断不依赖这些外部服务可用。
