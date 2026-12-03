# ByChief 全量吸收审计

- 审计与补齐日期：2026-12-03
- 原项目：`/Users/zijie/workspace/reference/harness/bychief`
- 原项目基线：`359d1a0320071127b7e4b880b64bb718fc08617b`（`main`，与 `origin/main` 一致）
- 移植前 BySpace 基线：`14245e145fa90a9db05364931fcb6b13d2d6e165`
- 范围：原仓库全部源码、模板、README、测试和 Git 历史，以及当前 BySpace 的 Chief、provider、CLI、Telegram、Web 设置和持久化。
- 排除项：旧数据、旧配置和旧 PATH 入口迁移。用户不再使用独立 bychief，这些不是归档条件。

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
| cron、Heartbeat、Dream、memory CLI                                           | `internal/cli/chief.go` 与调度器                                | 已吸收；Dream `run/force` 等待并输出 summary            |
| Web 配置与触发                                                               | `web/src/settings/chief-routing-section.tsx`、Chief RPC         | 已扩展，不替代 Telegram 入口                            |
| 模板、8 个内置 skills、5 个脚本、journal/cursor                              | `internal/chief/templates`、`internal/chief/workspace.go`       | 已吸收；旧命令和旧路径已修复                            |

## 后台任务与持久化约束

### Cron

- 空 `SessionKey` 在执行时读取当前默认会话；仍为空则使用临时会话，非空 key 只精确匹配对应 Chief 会话。
- runner 等待 turn 成功、失败、取消或进程退出后才写 `crons.json`，不再把 Prompt accepted 当完成。
- 同一 recurring job 不会重入；失败的一次性任务保留记录、写入 `last_error` 并停用，成功后才删除。

实现位于 `internal/server/chief_bridge.go` 和 `internal/chief/cron.go`，行为测试位于 `internal/server/chief_scheduler_test.go`、`internal/server/stream_conformance_test.go` 和 `internal/chief/cron_scheduler_test.go`。

### Heartbeat 与 Dream

- Heartbeat 等待真实 turn 终态，保留 `HEARTBEAT_OK` 抑制和 mute 行为。
- Dream 使用带 `--no-session` 的临时 Pi 会话，结束后清理 AgentRecord 和运行态。
- failed、canceled 和 provider process exit 都返回错误；只有成功才同步 workspace、提交并推进 Dream cursor。
- CLI 的同步 Dream 请求与 Web 的异步触发分开，避免改变现有 Web 交互。

### Native session 与模型目录

- Pi history 解析保留 native session ID 和消息数；RPC 将 native 历史与 Chief AgentRecord 关联，并保留尚未 flush 的新会话。
- 归档和恢复复用 server 生命周期，不再只修改 AgentRecord 字段。
- 发现的 provider catalog 持久化到 `$BYSPACE_HOME/provider-catalog.json`，按规范化 cwd 和 providers 配置 hash 隔离。
- 静态 fallback 不写入发现缓存；冷启动仍能后台刷新，不会因重启永久停在静态模型。

## 配置与 provider

- `chief.workspace` 支持自定义路径。运行时变更会保留 Home WorkspaceID，并同步已有 Home AgentRecord 的 `Cwd`，不生成新旧双记录。
- Chief 可使用 extends Pi/OpenCode 的派生 provider；不支持的协议回退到 Pi，与其他 Chief 配置路径一致。
- `chief.providerOptions` 传递到通用 AgentConfig。OpenCode 的 plugin `agent` 与 permission/native mode 分开处理。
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
- Dream 成败到 cursor/summary，以及临时会话清理；
- workspace 模板初始化和已有文件修复；
- Pi/OpenCode 协议级 compact、commands、skills、provider agent 和 reload；
- CLI/RPC 的 inventory、native session、配置校验和公开 schema；
- 自定义 workspace、派生 provider、providerOptions 和模型目录重启恢复。

定向 Go、CLI、store、Web Vitest、公开 schema 测试以及 `npm run typecheck`、`npm run lint`、`npm run build` 均通过。`npm run audit -- --no-browser` 的 Go 全量测试、入站字段对账和出站字段对账全部通过；dev daemon 未运行，因此浏览器 conformance 按仓库规则跳过。

未连接真实 Telegram bot 收发消息，也未对生产 daemon 或生产配置做操作；Telegram 使用 fake transport，provider 使用真实协议帧或 HTTP fake 验证。归档判断不依赖这些外部服务可用。
