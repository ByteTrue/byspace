# 支撑域架构审计：进程生命周期（A）、MCP/自动化集成（G）与脚本/CI 基建（H）

- **研究票**：[#362 摸底支撑域：进程生命周期、MCP/自动化集成与脚本 CI 基建](https://github.com/ByteTrue/byspace/issues/362)
- **固定基线**：`79f4bda8bf5e68e42ef0f3e2775203b0b9625636`（PR #348 合入后的 `main`）
- **产出分支**：`research/supporting-domains-audit`（研究档案，不开 PR、不合入 `main`）
- **审计方式**：纯只读一手源码核验 + 轻量只读脚本/守卫命令（未运行 `npm run audit`，未触碰 `6777` Daemon 或 `~/.byspace`）

## 执行摘要

基线 `79f4bda8b` 上，支撑域的总体模块分层清晰（`internal/mcphub`、`internal/schedule`、`internal/push`、`internal/proc` 均为低耦合叶模块），`lifecycle-ownership.test.mjs` 与 `lifecycle-entrypoints.test.mjs` 全部 24 项合同测试通过，但存在 1 项高危权限并发竞争、若干 ADR/代码契约漂移与双真相源债务：

1. **P0 安全/正确性（域 G → #364 / #366）**：`mcpServerRuntime.invokeRPCWithOptions` 在超时或取消返回时通过 `defer` 删除 `s.sinkPermissions[sink]`，而 `s.handleSessionMessage` 在独立 goroutine 中运行（其中 `create_agent`、`send_agent_prompt`、`respond_to_permission` 显式启用 `detachContext: true`）。由于 `Server.authorizationForSink` 在键缺失时回落为 `authz.NewOwner()`，受限 MCP 调用超时后若 goroutine 仍未越过鉴权点，会被静默提升为 Owner。
2. **P1 双真相源与死代码（域 G → #364）**：`mcpToolDefs()` 声明了 40 个工具，但 `executeMCPTool()` 的 `switch` 覆盖全部 40 个工具名，使默认 `invokeRPC` 回落分支、`__empty_list__` 与 `mcpToolTransform` 成为不可达死代码；40 个工具的 JSON Schema 全部手写为 Go 字符串常量（`mcp_server_tool_schemas.go` 与 `mcp_server_remaining_schemas.go`），且 `create_workspace` / `rename_workspace` / `update_workspace` 直接写入 `s.store`，绕过 WS RPC。
3. **P1 进程身份、锁与 Windows 存活语义分裂（域 A）**：`internal/daemon/daemon.go` 与 `internal/selfupdate/detach_windows.go` 各自维护不同的 Windows `processAlive` 实现（前者 `GetExitCodeProcess == 259` 存在退出码 259 误判，后者使用 `WaitForSingleObject`）；`daemon.IsStale` 未校验 `Hostname` 与可执行文件身份（`processRunsDaemonExecutable`），`spawnBackground` 与 `runDaemonProcess` 缺少排他锁，`WaitForShutdown` 忽略 `addr` 参数。
4. **P1 认证解析重复与 Owner IPC 契约漂移（域 A / G → #366）**：`mcp_server_http.go` 的 `mcpBearerTokenPattern`（大小写不敏感）与 `auth.go` 的 `ExtractHTTPBearerToken`（大小写敏感）重复解析 Bearer 头；`agent_mcp_endpoint.go` 维护独立的 `agentMCPCaller` 身份模型，未接入统一 Principal 抽象；`owner_endpoint_windows.go` 实际使用 `sha256(absHome)[:16]`（未小写化路径）生成确定性命名管道，与 `owner_ipc.go` 注释声称的“fresh random named pipe”不符。
5. **P1 Windows 脚本故障与 CI/测试隔离债（域 H）**：`scripts/verify-parity.mjs` 在 Windows 上直接 `spawnSync("npm.cmd", ...)` 而未设 `shell: true`（违反 `docs/testing.md` 且在 Node 22+ 触发 `EINVAL`）；`scripts/audit.mjs` 注释声称分片 `internal/server` 但实际单任务执行，且无单包超时与失败中断；`internal/testutil/providerfixture/config.go` 只禁用内置 Provider 探测，不清理 `BYSPACE_AGENT_CREDENTIAL`、`BYSPACE_AGENT_ID`、`BYSPACE_HOME`、`BYSPACE_HOST`、`BYSPACE_PASSWORD`、`PI_*`，159/171 个实例化 server 的测试文件未显式清理这 6 类变量。
6. **P2 依赖倒置与文档编号碰撞（域 A / G / H）**：`internal/tray` 反向依赖庞大的 `internal/server`，`internal/chief/delegation.go` 反向依赖 `internal/server/skills`，`internal/server/chief_bridge.go`（2,465 行）深度耦合 `*pi.Session` 与 `managedPi`；`docs/adr/` 存在两个 `0004-*` 文件且无编号唯一性守卫；`scripts/docs-links.test.mjs` 的 `SCANNED` 列表重复包含 `"AGENTS.md"` 且引用了不存在的 `"skills"`。

> 术语说明：本报告遵循 `docs/glossary.md`（Daemon / Tray / Local Web / Host / MCP Hub / MCP Server / Chief / Chief workspace / Context region / Journal / Checkpoint / Archiver / Dream / Provider / Workspace / Agent session）与 `codebase-design` 术语（module / interface / depth / seam / adapter / leverage / locality）。

---

## 域 A / G / H 量化度量表

所有计数在基线 `79f4bda8b` 上通过只读脚本采集（代码行数含空行，按 `\r?\n` 切分；区分生产文件与测试文件）：

```powershell
# 文件数与行数统计：运行自 scratch/analyze.mjs（遍历各目录与 internal/server 前缀）
# Go 包导入图：
go list -f '{{.ImportPath}} => {{.Imports}}' ./internal/daemon ./internal/tray ./internal/cli ./internal/selfupdate ./internal/proc ./internal/mcphub/... ./internal/chief/... ./internal/schedule/... ./internal/push/... ./internal/workspace/... ./internal/server/skills/...
# 合同守卫基线：
node --test scripts/docs-links.test.mjs scripts/lifecycle-ownership.test.mjs scripts/lifecycle-entrypoints.test.mjs
```

| 域  | 模块 / 子树                           | 生产文件 | 生产行数 | 测试文件 | 测试行数 | 关键量化事实                                                               |
| --- | ------------------------------------- | -------: | -------: | -------: | -------: | -------------------------------------------------------------------------- |
| A   | `main.go`                             |        1 |       15 |        0 |        0 | 唯一入口，直接转交 `cli.Main`                                              |
| A   | `internal/daemon`                     |       18 |    2,576 |       10 |    1,408 | 依赖 `internal/selfupdate`、`internal/proc`、`internal/home`               |
| A   | `internal/tray`                       |       12 |    1,711 |        4 |      645 | **反向依赖 `internal/server`**、`internal/daemon`、`internal/proc`         |
| A   | `internal/cli`                        |       29 |    9,460 |       44 |    7,541 | 聚合门面，导入 `daemon`、`selfupdate`、`server`、`tray`、`chief`、`mcphub` |
| A   | `internal/selfupdate`                 |       13 |    2,472 |        6 |      951 | 含独立 Windows `processAlive` 与安装对话框                                 |
| A   | `internal/proc`                       |       21 |    1,459 |        7 |      966 | 含 2 项包内卫生测试（`no_raw_exec_test.go`、`test_hygiene_test.go`）       |
| G   | `internal/mcphub`（含子包）           |       45 |    9,150 |       42 |    8,752 | 叶模块，仅依赖 `internal/home` 与外部 SDK                                  |
| G   | `internal/chief`（含模板）            |       65 |    9,364 |       27 |    5,237 | `delegation.go:11` **反向依赖 `internal/server/skills`**                   |
| G   | `internal/schedule`                   |        2 |    1,416 |        3 |      732 | 叶模块，仅依赖 `internal/home`                                             |
| G   | `internal/push`                       |        2 |      358 |        2 |      228 | 零内部依赖                                                                 |
| G   | `internal/workspace`（含子包）        |       35 |   13,227 |       51 |    6,225 | 依赖 `internal/proc`、`internal/home`、`internal/store`、`internal/match`  |
| G   | `internal/server/skills`              |       14 |    1,278 |        1 |      131 | 零内部依赖，却置于 `internal/server/` 下                                   |
| G   | `internal/server:mcp*` / `agent_mcp*` |       20 |    8,660 |        9 |    4,354 | 40 个顶层 MCP 工具；手写 JSON Schema 占 948 行                             |
| G   | `internal/server:chief*`              |       11 |    4,591 |       29 |    8,228 | `chief_bridge.go` 单文件 2,465 行，含 72 个函数/类型                       |
| G   | `internal/server:schedule*`           |        1 |      377 |        1 |      301 | 通过 `schedule.Hooks` adapter 接线                                         |
| G   | `internal/server:push*`               |        2 |      303 |        1 |      184 | 单向调用 `internal/push`                                                   |
| G   | `internal/server:skills*`             |        2 |      862 |        5 |    1,405 | 含 `extractBundledSkills` 临时目录提取                                     |
| H   | `internal/testutil`                   |       10 |    1,106 |        2 |      202 | `providerfixture.Configure` 不清理 6 类环境变量                            |
| H   | `scripts/`                            |       57 |    9,569 |       36 |    5,276 | `scripts/*.test.mjs` 共 33 个，全部已列入 `ci.yml`                         |
| H   | `.github/`                            |       12 |    1,600 |        0 |        0 | 含 7 个 workflow 与 `ci-paths.yml`                                         |

### 守卫基线运行结果

`node --test scripts/docs-links.test.mjs scripts/lifecycle-ownership.test.mjs scripts/lifecycle-entrypoints.test.mjs` 输出：**24 pass / 0 fail**（耗时 2.6s）。

---

## 分级证据清单

影响维度：`正确性` / `安全` / `性能` / `维护`。分类：`真实债务` vs `有意设计/ADR 约束`。

### P0（阻断级安全/正确性隐患）

#### F-01：`invokeRPCWithOptions` 超时清理 `s.sinkPermissions` 触发 fail-open Owner 提权窗口（域 G）

- **位置**：`internal/server/mcp_server_tools.go:275-305`、`internal/server/mcp_server_tools.go:296-299`、`internal/server/authz.go:16-24`、`internal/server/server.go:1765`
- **复现命令**：
  ```powershell
  git grep -n -E 'delete\(s\.sinkPermissions|detachContext' -- internal/server/mcp_server_tools.go
  git grep -n -A 10 'func \(s \*Server\) authorizationForSink' -- internal/server/authz.go
  ```
- **现象**：`invokeRPCWithOptions` 将 `mcpCaptureSink` 写入 `s.sinkPermissions`、`s.sinkAuthMethods`、`s.sinkAgentIDs` 与 `s.mcpCaptureSinks`，并在独立的 goroutine 中调用 `s.handleSessionMessage(handlerCtx, sink, raw)`（其中 `create_agent`、`send_agent_prompt`、`respond_to_permission` 设置 `detachContext: true`，不响应 `ctx.Done()`）。一旦调用方等待 `<-ctx.Done()` 返回，`defer` 立即删除这 4 个 map 中的 `sink` 条目。若该 goroutine 尚未执行到 `server.go:1765` 的 `s.authorizationForSink(sink)`，因键已不存在，`authorizationForSink` 返回 `authz.NewOwner()`；同时 `s.sinkAgentIDs[sink]` 也已丢失。
- **影响维度**：安全、正确性
- **分类**：真实债务
- **建议目标缝**：将授权上下文（`Principal` + `Permissions` + `AgentID` + `SessionScope`）随请求作为不可变值传入 `handleSessionMessage`，而非依赖可变连接 map 生命周期；同时在 `authorizationForSink` 对缺失条目采取 fail-closed（仅在明确标记为 local owner 时授 Owner）。
- **迁移风险与规模**：中；涉及 `internal/server` 入站派发 interface（交由 `#364` 与 `#366` 共同决策）。

### P1（高优先级真实债务与契约漂移）

#### F-02：MCP 40 工具的 `invokeRPC` 默认回落分支与 `mcpToolTransform` 为死代码，且工作区写路径绕过 WS RPC（域 G）

- **位置**：`internal/server/mcp_server_tools.go:407-421`、`internal/server/mcp_server_tools.go:456-580`、`internal/server/mcp_server_tools.go:628-678`、`internal/server/mcp_server_workspace.go:597,668,704,741,814`、`internal/server/mcp_server_tool_schemas.go:1-340`、`internal/server/mcp_server_remaining_schemas.go:1-608`
- **复现命令**：
  ```powershell
  git grep -n 'mcpToolTransform\|invokeRPC(' -- internal/server/
  git grep -n -E 's\.store\.(Upsert|Update)Workspace' -- internal/server/mcp_server_workspace.go
  ```
- **现象**：`mcpToolDefs()` 中 4 个工具填了真实 WS RPC 名（`fetch_workspaces_request`、`workspace.create.request`、`archive_workspace_request`），36 个填 `__*__` 占位名，但 `executeMCPTool()` 的 `switch` 覆盖了全部 40 个工具名并提前返回，使第 577–584 行（`__empty_list__` 与通用 `invokeRPC`）以及 `mcpToolTransform`（628–678 行）不可达。同时 `create_workspace`、`rename_workspace`、`update_workspace` 直接调用 `s.store.UpsertWorkspace` / `UpdateWorkspace` 绕过 WS RPC 校验与副作用，`archive_workspace` 直接调用 `s.reserveWorkspaceOperation`；全部 40 个工具的输入/输出 JSON Schema 手写在 948 行 Go 字符串常量中，与 `web/src/protocol/messages.ts` 构成双真相源。
- **影响维度**：维护、正确性
- **分类**：真实债务
- **建议目标缝**：把 WS RPC 的核心领域动作提取为纯 Go command/query `module`（不经过 `mcpCaptureSink` 序列化/广播回环），WS handler 与 MCP adapter 共用同一实现与错误语义；清除死代码 `mcpToolTransform` 与占位 `operation` 字段；考虑用单份 schema 生成/校对或至少建立契约测试防止字段漂移。
- **迁移风险与规模**：大；横跨 40 个 MCP 工具与 `internal/server` 核心处理器（交由 `#364`）。

#### F-03：`mcpCaptureSinks` 接收全量广播，产生无关消息堆积与锁竞争（域 G）

- **位置**：`internal/server/server.go:5196-5215`、`internal/server/server.go:6267-6272`、`internal/server/mcp_server_tools.go:73-102`
- **复现命令**：
  ```powershell
  git grep -n 'mcpCaptureSinks' -- internal/server/
  ```
- **现象**：任何 MCP 工具调用在飞行期间，其 `mcpCaptureSink` 都会被纳入 `server.go:5210` 和 `6267` 的广播扇出，被动 JSON 反序列化并追加该期间所有会话消息到 `messages` 切片（无上限）。并发多个工具调用或高流量流式输出时会放大 JSON 编码/解码与内存分配。
- **影响维度**：性能、维护
- **分类**：真实债务
- **建议目标缝**：若保留 `invokeRPC`，将响应投递改为按 `requestId` 路由的专用 channel，或随 F-02 迁移至直接调用内部 `module` interface。
- **迁移风险与规模**：中（可随 F-02 一并消除）。

#### F-04：Windows `processAlive` 双实现且语义不一致，PID 锁检查缺少身份验证与互斥（域 A）

- **位置**：`internal/daemon/process_windows.go:14-27`、`internal/selfupdate/detach_windows.go:19-28`、`internal/daemon/daemon.go:173-175,203-214,223-231,254-286,304-339,345-353`、`internal/cli/daemon_process.go:56-67,144`
- **复现命令**：
  ```powershell
  git grep -n -E 'func processAlive|func IsStale|func WaitForShutdown|func WritePIDLock|killProcess\(pid\)|info\.UID =' -- internal/daemon/ internal/selfupdate/
  ```
- **现象**：
  1. `internal/daemon/process_windows.go:10,26` 用 `GetExitCodeProcess == 259` 判断存活（进程以退出码 259 退出会被永久误判存活），而 `internal/selfupdate/detach_windows.go:20-27` 使用更精确的 `OpenProcess(SYNCHRONIZE) + WaitForSingleObject(..., 0) == WAIT_TIMEOUT`。
  2. `daemon.WritePIDLock` 在 Windows 上写入 `os.Getuid()`（返回 `-1`）；`daemon.IsStale`（203–214 行）注释提到跨主机判断但未校验 `Hostname`，也未调用 `processRunsDaemonExecutable`，导致 `runDaemonProcess:61` 在 5 分钟心跳窗口内遇到 PID 复用会误报 `already running`。
  3. `runDaemonProcess` 的“读锁→启动→写锁”（58–144 行）与 `spawnBackground`（304–335 行）无排他文件锁（`O_EXCL` / `flock`）；`internal/cli/daemon_process.go:144` 丢弃了 `WritePIDLock` 错误；`spawnBackground:335` 写裸 `WritePID` 不含 `ExeName`；`StopRunningWithTimeout:283` 在 `killProcess` 后未等待进程退出即删除 PID 锁；`WaitForShutdown`（345–353 行）忽略了 `addr` 参数。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：把跨平台进程存活探测（`WaitForSingleObject` / `kill(0)`）收敛到 `internal/proc`，由 `daemon` 与 `selfupdate` 共用；在 `daemon` 内为 PID 锁引入原子排他锁与一致的 `IsStale`（含可执行文件身份检查）。
- **迁移风险与规模**：小至中；集中在 `internal/proc`、`internal/daemon`、`internal/selfupdate` 与 `internal/cli/daemon_process.go`。

#### F-05：生命周期守卫扫描范围与模式存在盲区（域 A / H）

- **位置**：`scripts/lifecycle-surface.mjs:37-58,362,401,417`、`scripts/lifecycle-ownership.test.mjs:119-133`、`scripts/lifecycle-entrypoints.test.mjs:90-106`
- **复现命令**：
  ```powershell
  git grep -n -E 'export function productSources|id: "release-feed"|id: "pid-lock"|id: "restart-request"' -- scripts/lifecycle-surface.mjs
  ```
- **现象**：
  1. `productSources()` 仅扫描 `main.go`、`internal/`、`web/src/`，不覆盖 `scripts/`、`workers/`、`build/`。
  2. `pid-lock` 守卫正则只匹配字面文件名 `byspace.pid` 等与 `daemon.WritePID*`，不匹配复用 `home.PIDFilename` 直接写文件。
  3. `release-feed` 正则仅拦截 `releases/download|SHA256SUMS|api.github.com/repos/ByteTrue`，不拦截无 `/download` 的 GitHub release 路径。
  4. `restart-request` 正则仅拦截 `RequestRestart(` 调用，不拦截直接向控制 channel 发送。
  5. `lifecycle-entrypoints.test.mjs` 对 `internal/server/` 全目录豁免生命周期 ask 检查，未能防止 `mcp_server_*` 未来暴露生命周期工具（目前 40 个工具未暴露生命周期 ask）。
- **影响维度**：维护、正确性
- **分类**：真实债务（守卫加固项）
- **建议目标缝**：在 `scripts/lifecycle-surface.mjs` 扩展 `home.PIDFilename` 与 release URL 模式，并在 `mcpToolDefs()` 上增加禁止包含 `LIFECYCLE_ASKS` 的断言。
- **迁移风险与规模**：小；仅测试脚本变更。

#### F-06：Bearer Token 解析双实现（大小写语义分歧）与 Owner IPC 命名/注释漂移（域 A / G → #366）

- **位置**：`internal/server/mcp_server_http.go:16,83,147`、`internal/server/auth.go:42-48`、`internal/server/agent_mcp_endpoint.go:47-89`、`internal/server/owner_ipc.go:61-63`、`internal/server/owner_endpoint_windows.go:17-25`、`internal/server/owner_endpoint_unix.go:41-42`、`internal/tray/daemon_api.go:195-218`
- **复现命令**：
  ```powershell
  git grep -n -E 'ExtractHTTPBearerToken|mcpBearerToken' -- internal/server/
  git grep -n -E 'byspace-owner-|fresh random|hello\.rejected' -- internal/server/owner_ipc.go internal/server/owner_endpoint_windows.go internal/tray/daemon_api.go
  ```
- **现象**：
  1. `mcp_server_http.go:16` 使用大小写不敏感正则 `(?i)^Bearer\s+(\S+)\s*$`，而 `auth.go:42` `ExtractHTTPBearerToken` 严格要求 `fields[0] == "Bearer"`；`agent_mcp_endpoint.go:63` 调用后者，导致 `/mcp` 与 `/_internal/mcp/agents` 解析语义不一致。
  2. `agent_mcp_endpoint.go:13-89` 自建 `agentMCPCaller` 结构体与 `kind` 字符串分支（`agent | owner | forbidden | throttled | unauthorized`），在 `Authorization` 为空且 `IsOwnerRequest(r)` 时授 Owner，在密码模式下也允许 daemon password 作为 Bearer token。
  3. `owner_ipc.go:62` 注释声称 Windows 使用“fresh random named pipe”，实际 `owner_endpoint_windows.go:22-24` 用 `sha256(absHome)[:16]`（32 位 hex，未对 Windows 盘符/路径小写化，不同于 Unix 端取 16 位 hex）生成确定性管道名；保护性 DACL `O:%sD:P(A;;GRGW;;;%s)` 本身符合 owner-only 约束。
  4. `internal/tray/daemon_api.go:209-218` 的 `dial()` 在 WS `hello` 后未处理 `hello.rejected` 帧，若 `OwnerEndpoint` 缺失而回退 TCP 且 Daemon 启用密码保护，会一直阻塞至超时。
- **影响维度**：安全、正确性、维护
- **分类**：真实债务（其中 owner-only DACL 为有意设计/安全约束）
- **建议目标缝**：统一 Bearer 解析至 `ExtractHTTPBearerToken`；收敛 MCP `/mcp`、`/_internal/mcp/agents` 与 WS/Owner IPC 到同一 `Principal` adapter（交由 `#366`）；修复 Windows owner 管道路径规范化与 `owner_ipc.go` 注释；在 `tray/daemon_api.go` 显式处理 `hello.rejected`。
- **迁移风险与规模**：小至中。

#### F-07：`scripts/verify-parity.mjs` 在 Windows 上裸调 `npm.cmd` 缺少 `shell: true`（域 H）

- **位置**：`scripts/verify-parity.mjs:131-135,171-175`（对比 `scripts/build-daemon-web-ui.mjs:27-28`、`scripts/npm-retry.mjs:9-11`、`scripts/dev-desktop.mjs:19`）
- **复现命令**：
  ```powershell
  git grep -n -C 3 'npm\.cmd' -- scripts/verify-parity.mjs scripts/build-daemon-web-ui.mjs scripts/npm-retry.mjs
  ```
- **现象**：`verify-parity.mjs` 的 `resolveExecutable("npm")` 在 `win32` 返回 `"npm.cmd"`，但 `spawnSync(resolveExecutable(step.command), step.args, { cwd: ROOT, env: process.env, stdio: "inherit" })` 未设置 `shell: process.platform === "win32"`。在 Node 22+ Windows 上直接 spawn `.cmd` 会因 CVE-2024-27980 防护直接失败（`EINVAL`），与 `docs/testing.md` 及其他 3 个脚本的处理不一致。此外它自实现 `isMainModule()` 而未复用 `scripts/is-main-module.mjs`。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：在 `scripts/` 中抽出统一的 `runNpm` / `spawnProjectCommand` helper（或显式传入 `shell: process.platform === "win32"` 并复用 `is-main-module.mjs`）。
- **迁移风险与规模**：小。

#### F-08：`scripts/audit.mjs` 无单包超时/中断机制，且注释与实现不一致（域 H）

- **位置**：`scripts/audit.mjs:48-108,118-200,235-256`
- **复现命令**：
  ```powershell
  git grep -n -E 'Sharding|serverTasks|runTasks|timeout|FORCE_COLOR' -- scripts/audit.mjs
  ```
- **现象**：
  1. 第 118 行注释声称“Sharding `internal/server` and running binaries in a worker pool”，但第 178–198 行实际将 `internal/server` 整包作为单个 task 运行，未接入 `scripts/go-server-shard.mjs`。
  2. `runCommandAsync`（67–89 行）与 `runCommand`（48–65 行）均无超时与进程树终止；`runPool`（91–108 行）在首个失败后仅停止领取新任务，仍 `await Promise.all(runners)` 阻塞等待已在运行的任务。
  3. `runGoTestsUnchecked` 只注入 `FORCE_COLOR: "0"`，未清理 `BYSPACE_*` / `PI_*` 环境变量；使用 `"node"` 而非 `process.execPath` 调用子脚本（第 239、246、251 行）。
- **影响维度**：性能、正确性、维护
- **分类**：真实债务
- **建议目标缝**：为 `runCommandAsync` 增加可配置超时与进程树清理，并按 `go-server-shard.mjs` 的既有 `seam` 可选分片 `internal/server`；启动测试子进程前剥离宿主机 `BYSPACE_*`/`PI_*`。
- **迁移风险与规模**：小至中。

#### F-09：Go/CLI 测试辅助未隔离 6 类环境泄漏变量（域 H）

- **位置**：`internal/testutil/providerfixture/config.go:14-49`、`internal/server/cli_credential_test.go:15-31`、`internal/server/test_git_test.go:17-43`、`internal/cli/provider_acp_check_test.go:17-37`、`internal/cli/mcp_hub_test.go:43-44,78-79,130-131`
- **复现命令**：运行 `scratch/analyze.mjs` 或检索 `providerfixture.Configure` 与 `t.Setenv`。
- **现象**：`internal/server/test_git_test.go` 的 `TestMain` 只隔离 `GIT_CONFIG_GLOBAL` / `GIT_CONFIG_NOSYSTEM`；`providerfixture.Configure` 只把内置 Provider 写入临时 `config.json` 的禁用路径；`internal/cli/provider_acp_check_test.go` 的 `TestMain` 只设置 `BYSPACE_NO_INSTALL=1` 与 `NoLoginRegistrationEnv=1`。三者均未清空 `BYSPACE_AGENT_CREDENTIAL`、`BYSPACE_AGENT_ID`、`BYSPACE_HOME`、`BYSPACE_HOST`、`BYSPACE_PASSWORD`、`PI_*`。在由 Agent 会话直接启动本地 `go test` 时，这些宿主环境变量会直接穿透进测试（详见下文“环境泄漏测试清单”）。
- **影响维度**：正确性、安全（可能误触真实 home/credential）
- **分类**：真实债务
- **建议目标缝**：在 `internal/testutil` 提供统一的 `IsolateEnv(t)`（或在各包 `TestMain` / `isolatedServerOptions` 中默认清理这 6 类变量，显式测试某变量的用例再 `t.Setenv` 覆写）。
- **迁移风险与规模**：小；须检查依赖外部环境的少数用例（如 `daemon_status_test.go`、`cli_test.go`）。

### P2（结构耦合、平台漂移与卫生债务）

#### F-10：反向包依赖与 `chief_bridge.go` 大文件耦合（域 A / G → #364）

- **位置**：`internal/tray/daemon_api.go:18`（导入 `internal/server`）、`internal/chief/delegation.go:11`（导入 `internal/server/skills`）、`internal/server/chief_bridge.go:21,427-434,458-492,1097-1632,1777-1803,2001-2153`（2,465 行）、`internal/server/skills_embed.go:19-51`
- **复现命令**：
  ```powershell
  git grep -n 'github\.com/ByteTrue/byspace/internal/' -- internal/tray/ internal/chief/ internal/server/skills/
  git grep -n -E '\*pi\.Session|pi-rpc|"pi"' -- internal/server/chief_bridge.go
  ```
- **现象**：
  1. `internal/tray` 导入整个 `internal/server`，实际只使用 `UpdateState`、`UpdateProgress` 与 `DialOwnerEndpoint`。
  2. `internal/chief/delegation.go` 反向导入 `internal/server/skills`，而后者自身零内部依赖，本质上是可独立上提的叶模块（如 `internal/skills`）。
  3. `internal/server/chief_bridge.go` 单文件 2,465 行（其中 `handleTelegramCommand` 占 536 行，1097–1632 行；`runAutomaticTurn` 占 153 行，2001–2153 行），多处类型断言 `*pi.Session`（844、1694、2069、2124 行）并硬编码 `"pi"` / `"opencode"`（430–433、1115、1284–1292、1796–1797 行）。
  4. `skills_embed.go:20-49` 的 `extractBundledSkills()` 向 `os.MkdirTemp("", "byspace-bundled-skills-*")` 释放文件后无退出清理机制。
- **影响维度**：维护、性能（编译扇出与临时文件残留）
- **分类**：`tray → server` 与 `chief → server/skills` 为真实债务；Archiver/ProtectedPaths 强依赖 Pi 为 **有意设计/ADR 约束**（见 `docs/adr/0005-journal-of-checkpoints-not-messages.md`：“The write guard is a Pi extension”）。
- **建议目标缝**：把 `UpdateState`/`UpdateProgress` 与 owner dialer 下沉到 `internal/daemon` 或小型共享协议/IPC 包，断开 `tray → server`；将 `internal/server/skills` 上提为 `internal/skills`；拆分 `chief_bridge.go` 的 Telegram 命令分发与自动 turn 编排（交由 `#364`）。
- **迁移风险与规模**：中；`skills` 迁移机械但涉及多处 import，`chief_bridge.go` 拆分需保持已有 29 个 `chief_*_test.go` 回归绿灯。

#### F-11：CI 工作流平台与工具链版本漂移（域 H）

- **位置**：`.github/workflows/ci.yml:22,365-398,226-239`、`.github/workflows/provider-compatibility.yml:24,57-61`、`scripts/ci-shards.mjs:4`、`package.json:3`、`go.mod:3`
- **复现命令**：
  ```powershell
  git grep -n -E 'runs-on:|node-version|go-version|project-npm' -- .github/workflows/ci.yml .github/workflows/provider-compatibility.yml
  ```
- **现象**：
  1. `ci.yml` 的 `go-tests-windows`（365–398 行）未调用 `actions/setup-node` 与 `node scripts/project-npm.mjs --setup-ci`，依赖 runner 预装 Node 执行 `scripts/go-server-shard.mjs`，且未跑 `TestTheDaemonServesTheInterfaceItEmbeds` 与 `-race`。
  2. `ci.yml` 硬编码 `GO_VERSION: "1.27.3"` 与 `node-version: "22.23.4"`；`provider-compatibility.yml:61` 却使用 `node-version: "24"` 且使用 `go-version-file: go.mod`。
  3. `ci.yml` 的 `go-tests` / `go-tests-linux-server` / `go-tests-race` 将 `CLAUDE_CODE_OAUTH_TOKEN`、`OPENAI_API_KEY`、`OPENROUTER_API_KEY` 注入到普通 Go 测试步骤。
  4. `ci-shards.mjs:4` 注释标注权重基线采集自 `v0.36.1`（当前 `package.json` 为 `0.37.1`），分片权重会随测试演进逐步失真。
- **影响维度**：维护、性能、安全（密钥暴露面偏宽）
- **分类**：真实债务
- **建议目标缝**：统一 workflow 工具链版本源（`go-version-file: go.mod` 与共享 Node 版本）；为 `go-tests-windows` 补齐 `setup-node`；核实非真实 Provider 测试是否需要注入 API Key。
- **迁移风险与规模**：小。

#### F-12：`docs/adr/` 重复 `0004-*` 编号与 `docs-links.test.mjs` 扫描列表卫生（域 H）

- **位置**：`docs/adr/0004-chief-context-region-in-agents-md.md`、`docs/adr/0004-mcp-hub-over-stdio.md`、`docs/glossary.md:48,85`、`docs/bychief-absorption-audit.md:9`、`docs/adr/0006-idle-runtime-cleanup-for-chief-sessions.md:3`、`scripts/docs-links.test.mjs:21-22,31`
- **复现命令**：
  ```powershell
  git grep -n '0004-' -- .
  Get-ChildItem docs/adr | Select-Object -ExpandProperty Name
  ```
- **现象**：两个独立 ADR 同时占据 `0004-` 编号，`docs/glossary.md` 第 48 行和第 85 行分别用同名 `[ADR-0004]` 指向不同文件；`docs/bychief-absorption-audit.md:9` 称 “[ADR-0004] 至 [ADR-0007]” 但 `0004-mcp-hub-over-stdio.md` 混在其中；仓库无 ADR 编号唯一性守卫。此外 `scripts/docs-links.test.mjs` 第 21–22 行重复写入 `"AGENTS.md"`，第 31 行包含不存在的 `"skills"` 目录。
- **影响维度**：维护
- **分类**：真实债务
- **建议目标缝**：重编号需同步更新 `docs/glossary.md`、`docs/architecture.md:206`、`docs/providers.md:591` 等引用，建议在 `docs/adr/` 或 `scripts/docs-links.test.mjs` 增加 ADR 编号唯一性检查并修正 `SCANNED` 列表。
- **迁移风险与规模**：小（注意历史文档与 PR 引用的兼容性，由维护者决定是否重编号或仅冻结新增）。

#### F-13：`internal/proc` 全局可写测试钩子与白名单豁免未闭环（域 A / H）

- **位置**：`internal/proc/shutdown.go:8-11`、`internal/proc/proc_windows.go:14`、`internal/proc/test_hygiene_test.go:121`、`internal/proc/no_raw_exec_test.go:27`、`internal/cli/output.go:240`、`internal/selfupdate/release.go:869`
- **复现命令**：
  ```powershell
  git grep -n -E '^var (signalProcessTree|processTreeAlive|hasConsole)|internal/cli/output\.go' -- internal/proc/
  ```
- **现象**：`TestNoGlobalHookOverridesInDesktopTests` 仅扫描 `internal/selfupdate` 和 `internal/tray`（`test_hygiene_test.go:121`），未覆盖 `internal/proc` 本身（`shutdown.go:10-11` 保留了包级可变 `var signalProcessTree`、`var processTreeAlive`，`proc_windows.go:14` 保留 `var hasConsole`）。`no_raw_exec_test.go:27` 豁免了 `internal/cli/output.go`（第 240 行在非平台文件内调用 `exec.Command("stty", "size")`）与 `internal/selfupdate/release.go`（第 869 行调用 `ditto`）。
- **影响维度**：维护
- **分类**：真实债务
- **建议目标缝**：将 `stty`、`ditto` 迁至 `*_unix.go` / `*_darwin.go`；将 `shutdown.go` 钩子收敛为显式 adapter struct。
- **迁移风险与规模**：小。

### 确认属于有意设计 / ADR 约束（不列为债务）

- **单可执行文件拥有自身生命周期**（`ADR-0008`）：`main.go` → `cli.Main` → `runDaemonProcess`；Tray 与 Web 仅作 door 触发 7 个 `LIFECYCLE_ASKS`，24 项守卫全绿。
- **Windows 默认安装到 `%USERPROFILE%\.local\bin\byspace.exe`**（`ADR-0003`）：`internal/selfupdate/install_windows.go:40-44` 与 ADR 一致。
- **MCP Hub 作为 stdio 子命令，独立于 MCP Server 与启动注入**（`ADR-0004 mcp-hub-over-stdio`）：`internal/mcphub` 仅依赖 `internal/home` 与外部 SDK，无反向耦合。
- **Chief 上下文区域与 Checkpoint 写守卫强依赖 `pi-rpc`**（`ADR-0004 chief-context-region`、`ADR-0005`）：`newArchiverAgent` 强制回退 `"pi"` 属于显式 fail-closed 约束。
- **Windows Owner named pipe 保护性 DACL**（`internal/server/owner_endpoint_windows.go:62`）：`O:%sD:P(A;;GRGW;;;%s)` 仅授权当前用户 SID。

---

## MCP 40 工具 vs WS RPC 复用采样矩阵

`mcpToolDefs()`（`internal/server/mcp_server_tools.go`）共定义 **40** 个工具，按权限分布：`daemon.read` (5)、`workspace.read` (9)、`workspace.manage` (4)、`workspace.write` (13)、`automation.manage` (9)。`executeMCPTool()` 的 `switch` 覆盖全部 40 个工具名，零个工具走默认通用回落分支；**0** 个工具使用 `mcpGenericInputSchema`。

| 分类                                                    | 工具（采样/全部）                                                                                                                                                                                                                                                                                                                                       | 复用方式                                                                                                                                                                                                            | 第二份真相源位置                                                                                                                                         |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **完全绕过 WS RPC（直接读/写 `store` / `Server`）**     | `list_workspaces`、`inspect_workspace`、`create_workspace`、`rename_workspace`、`update_workspace`、`archive_workspace`、`list_providers`、`list_models`、`list_profiles`、`inspect_provider`、`list_pending_permissions`、`list_agents`、`get_agent_activity`（13 个）                                                                                 | 直接调用 `s.store.*`、`s.buildCatalog`、`s.workspaceRecord`、`s.reserveWorkspaceOperation`、`s.historyForRead`                                                                                                      | `mcp_server_workspace.go`（直接 `UpsertWorkspace` / `UpdateWorkspace`）、`mcp_server_providers.go`、`mcp_server_agents.go`；输入/输出 JSON Schema 全手写 |
| **混合包装（先预校验/直读内部状态，再调 `invokeRPC`）** | `list_workspace_scripts`、`start_workspace_script`、`stop_workspace_script`、`list_terminals`、`create_terminal`、`kill_terminal`、`capture_terminal`、`send_terminal_keys`、`get_agent_status`、`create_agent`、`send_agent_prompt`、`cancel_agent`、`archive_agent`、`kill_agent`、`update_agent`、`set_agent_mode`、`respond_to_permission`（17 个） | 先在 MCP adapter 查 `workspaceRecord` / `workspaceScriptSnapshot` / `mcpTerminalSession` / `mcpResolveAgentID` / `ResolveTerminalKeyToken`，再调 `r.invokeRPC*` 经 `mcpCaptureSink` 回环进 `s.handleSessionMessage` | 参数校验与错误文案独立维护；`create_agent`、`send_agent_prompt`、`respond_to_permission` 使用 `detachContext: true`（触发 F-01 风险）                    |
| **薄包装 `invokeRPC`（仍独立做输入归一化）**            | `list_hosts`、`create_schedule`、`list_schedules`、`inspect_schedule`、`pause_schedule`、`resume_schedule`、`delete_schedule`、`update_schedule`、`schedule_logs`、`run_schedule_once`（10 个）                                                                                                                                                         | `list_hosts` 直接调 `hosts.list.request`；9 个 schedule 工具经 `mcpParseDurationString` / `mcpEveryMsToFiveFieldCron` / `mcpScheduleExpiry` 转换后调 `schedule/*`                                                   | `mcp_server_schedules.go:17-75` 独立维护时长/cron 转换与 schema 常量                                                                                     |

> **死代码核验**：`def()` 中登记的 `fetch_workspaces_request`（2）、`workspace.create.request`（1）、`archive_workspace_request`（1）与 `mcp_server_tools.go:577-584`、`mcpToolTransform`（628–678）仅能通过测试直接调用 `runtime.invokeRPC` 触达（`mcp_tools_test.go:651-702`），生产 MCP 调用路径完全绕过。

---

## 环境泄漏测试清单（Go / CLI）

按 6 个目标环境变量（`BYSPACE_AGENT_CREDENTIAL`、`BYSPACE_AGENT_ID`、`BYSPACE_HOME`、`BYSPACE_HOST`、`BYSPACE_PASSWORD`、`PI_*`）静态扫描 `internal/cli`（44 个 `*_test.go`）、`internal/server`（304 个 `*_test.go`）、`internal/testutil`（2 个 `*_test.go`）的结果：

| 目录                | 扫描 `*_test.go` | 调用 `Setenv/Unsetenv` 的文件数（按变量）                       | 触及入口但 0/6 清空 | 部分清空 |
| ------------------- | ---------------: | --------------------------------------------------------------- | ------------------: | -------: |
| `internal/cli`      |               44 | `CRED`: 10, `ID`: 7, `HOME`: 18, `HOST`: 8, `PW`: 10, `PI_*`: 2 |               **1** |    **5** |
| `internal/server`   |              304 | `CRED`: 1, `ID`: 1, `HOME`: 3, `HOST`: 1, `PW`: 2, `PI_*`: 11   |             **159** |   **12** |
| `internal/testutil` |                2 | 全部 0                                                          |                   0 |        0 |

### 需优先补齐的 CLI 与共用测试辅助清单

1. **`internal/testutil/providerfixture/config.go:14-49`**（所有 171 个 server 测试的共同上游）：未清理 6 类变量中的任何一项。
2. **`internal/server/test_git_test.go:17-43`**（`internal/server` 包级 `TestMain`）：仅清理 `GIT_CONFIG_GLOBAL`、`GIT_CONFIG_NOSYSTEM`。
3. **`internal/cli/provider_acp_check_test.go:17-37`**（`internal/cli` 包级 `TestMain`）：仅设 `BYSPACE_NO_INSTALL` 与 `NoLoginRegistrationEnv`，未清理 6 类变量。
4. **`internal/cli/mcp_hub_test.go:43-44,78-79,130-131`**：0/6 清理；子进程 `command.Env = append(os.Environ(), "BYSPACE_HOME="+homeDir)` 直接透传宿主机 `BYSPACE_AGENT_*` / `BYSPACE_HOST` / `BYSPACE_PASSWORD` / `PI_*`。
5. **CLI 部分清理文件（5 个）**：
   - `internal/cli/daemon_process_test.go` — 缺 `BYSPACE_AGENT_CREDENTIAL`、`BYSPACE_AGENT_ID`
   - `internal/cli/host_target_test.go` — 缺 `BYSPACE_AGENT_ID`、`BYSPACE_HOME`、`BYSPACE_HOST`、`PI_*`
   - `internal/cli/host_target_unix_test.go` — 缺 `BYSPACE_AGENT_ID`、`BYSPACE_HOME`、`BYSPACE_HOST`、`PI_*`
   - `internal/cli/owner_ipc_test.go` — 缺 `BYSPACE_AGENT_ID`、`PI_*`
   - `internal/cli/response_error_test.go` — 缺 `BYSPACE_AGENT_CREDENTIAL`、`BYSPACE_AGENT_ID`、`BYSPACE_HOST`、`BYSPACE_PASSWORD`、`PI_*`
6. **`internal/server` 高代表性 0/6 文件（159 个中的关键样本）**：`access_test.go`、`agent_credentials_test.go`、`agent_mcp_tokens_test.go`、`auth_test.go`、`chief_bridge_test.go`、`cli_credential_test.go`、`connected_hosts_test.go`、`mcp_server_test.go`、`mcp_tools_test.go`、`session_scope_test.go`、`ws_auth_test.go`（完整 159 个列表可通过 `scratch/analyze.mjs` 复现）。

---

## 平台与证据局限说明

- **未执行运行态/动态验证**：按只读约束，未运行 `npm run audit`、`npm run verify:parity`、Go 测试、Playwright E2E 或触碰 `6777` Daemon；对 F-01（超时后 `defer` 删权限导致 fail-open）与 F-07（`npm.cmd` 缺少 `shell: true`）的判定基于一手源码控制流与 Node 22+ 平台规范，未构造动态复现用例。
- **平台覆盖**：当前研究环境为 Windows（PowerShell 5.1 + Node v26.13.0）。macOS Cocoa tray（`tray_darwin.go`）、Linux systemd/kqueue 及 `workers/relay` wasm 构建未在此机器编译验证。
- **行号与统计口径**：静态统计脚本以 `git grep` 和简单正则匹配 `Setenv/Unsetenv` 与 `def(...)`，`internal/server` 中若存在间接调用其他 helper 清理变量的用例，可能出现少量保守归入 `0/6` 的情况；实际共享上游 `providerfixture.Configure` 与 `TestMain` 的确未做清理，结论不受影响。
- **轻量摸底范围**：未逐行审计 `internal/workspace/git.go`（2,236 行）、`internal/workspace/forge.go`（1,577 行）、`internal/mcphub/*` 各 vendor 实现细节，以及 `internal/cli/commands_parity.go`（1,091 行）；仅覆盖依赖方向、契约缝与核心热点。

---

## 交接清单

### 移交 `#364`（决策：`internal/server` 深模块边界与并发状态所有权）

1. **F-01 / F-02 / F-03（MCP 工具执行缝）**：决定 40 个 MCP 工具是否退出 `mcpCaptureSink` + `handleSessionMessage` 回环与 `mcpCaptureSinks` 全量广播，改为 WS RPC 与 MCP adapter 共用同一内部 command/query `module`；同时清除不可达的 `mcpToolTransform` 与占位 `operation` 字段，并解决手写 JSON Schema（948 行）与 `web/src/protocol/messages.ts` 双真相源问题。
2. **F-10（`chief_bridge.go` 与包位置）**：决定是否将 `internal/server/skills` 上提为独立 `internal/skills`（消除 `internal/chief → internal/server/skills`），如何拆分 2,465 行的 `chief_bridge.go`（尤其是 536 行 Telegram 命令分发与自动 turn），以及如何在 ADR-0005 的 Pi 写守卫约束下收敛 `*pi.Session` 断言。
3. **F-10（`tray → server` 依赖）**：决定将 `UpdateState` / `UpdateProgress` 与 `DialOwnerEndpoint` 迁往哪个共享低层包以切断 `internal/tray → internal/server`。

### 移交 `#366`（决策：多入口认证授权 Principal 模型收敛与旧路径清理）

1. **F-01（授权状态生命周期）**：`authorizationForSink` 在 `s.sinkPermissions` 缺键时回落 `authz.NewOwner()` 与 MCP `invokeRPCWithOptions` 超时 `defer` 删除之间存在 fail-open 提权窗口；需决定将 Principal 改为随请求传递的不可变值还是 fail-closed 默认无权限。
2. **F-06（Bearer 解析与多入口 Principal 统一）**：统一 `mcp_server_http.go:16`（大小写不敏感 `mcpBearerTokenPattern`）与 `auth.go:42`（大小写敏感 `ExtractHTTPBearerToken`）；将 `agent_mcp_endpoint.go` 的 `agentMCPCaller` 与 WS/MCP/Owner IPC 纳入统一 Principal 模型。
3. **F-06（Owner IPC 与 Tray 认证回退）**：确认 Windows owner 命名管道是否继续保持确定性 `sha256(absHome)`（若是，修正路径小写化与 `owner_ipc.go:62` 注释），还是改为随机名；补齐 `internal/tray/daemon_api.go` 对 `hello.rejected` 的显式处理与回退策略。

### 留待父地图 `## Not yet specified` 讨论的独立支撑域议题

- **域 A 进程锁与 Windows 存活语义收敛**（F-04）：将 `processAlive` 收敛到 `internal/proc`（统一使用 `WaitForSingleObject`），给 PID 锁增加排他获取、主机名/可执行文件身份校验，清理 `WaitForShutdown` 未使用参数，并在 `StopRunningWithTimeout` 强制 kill 后等待退出。
- **域 A/H 生命周期守卫加固**（F-05）与 `internal/proc` 卫生闭环（F-13）：扩充 `lifecycle-surface.mjs` 扫描范围/正则（`home.PIDFilename`、MCP 禁止暴露生命周期 ask、`RequestRestart` 之外通道），清理 `internal/proc/shutdown.go` 全局钩子与 `output.go`/`release.go` 豁免。
- **域 H `verify-parity.mjs` Windows 兼容与 `audit.mjs` 超时/分片**（F-07 / F-08）：修复 `verify-parity.mjs` 的 `npm.cmd` `shell: true`；决定是否让 `audit.mjs` 真正分片 `internal/server` 并增加单包超时与进程树中断。
- **域 H 测试环境默认隔离**（F-09）：在 `internal/testutil` / `TestMain` 统一清理 6 类 `BYSPACE_*` / `PI_*` 变量。
- **域 H CI 工具链与密钥注入收敛**（F-11）：统一 `go-tests-windows` 的 `setup-node`、消除 `provider-compatibility.yml` 的 Node 版本漂移、缩减非真实 Provider 测试步骤的 API Key 注入、更新 `shard-timings.json` 基线。
- **域 H 文档/ADR 编号治理**（F-12）：决策 `docs/adr/` 两个 `0004-*` 是否重编号或冻结历史并加唯一性守卫；修复 `scripts/docs-links.test.mjs` 的重复 `"AGENTS.md"` 与不存在的 `"skills"`。
- **域 G 临时目录清理**（F-10）：`internal/server/skills_embed.go` 的 `extractBundledSkills` 退出清理策略。
