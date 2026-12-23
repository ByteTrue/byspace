# `internal/server` 单体职责聚类、并发锁与多源真相审计

- **研究票**：[#358](https://github.com/ByteTrue/byspace/issues/358)
- **下游决策票**：[#364](https://github.com/ByteTrue/byspace/issues/364)
- **审计基线**：`79f4bda8bf5e68e42ef0f3e2775203b0b9625636`（PR #348 合入后的 `main`）
- **产出分支**：`research/server-monolith-audit`（仅研究产出，不开 PR，不合入 `main`）
- **审计方式**：纯只读一手源码检查 + Go AST（`go/parser` + `go/ast`）静态统计

> 术语遵循 [docs/glossary.md](../glossary.md) 与 `codebase-design` 词汇（**module / interface / depth / seam / adapter / leverage / locality**）。引用代码内既有标识符（如 `accessService`、`observationService`、`directorysync.Service`）时保留源码原名。

---

## 1. 执行摘要

1. **体量集中且职责混杂**：`internal/server`（含 `idlecleanup` 与 `skills` 两个子包）共 **478 个 `.go` 文件、128,401 行**（生产 174 文件 / 63,176 行，测试 304 文件 / 65,225 行）。仅 `server.go` 单文件就占 **6,952 行（11.0% 生产代码）**，`handleSessionMessage` 单个函数跨 **845 行、135 个 `case`**（`internal/server/server.go:1746-2590`）。
2. **`*Server` 成为全局状态袋**：`type Server struct` 含 **194 个字段**（`internal/server/server.go:303-646`），含 **20 个锁字段**与 **38 个 `map[frameSink]...` 平行表**。`s.store` 被 **66 个生产文件引用 279 次**，`s.mu` 被 **54 个生产文件引用 649 次**（`s.mu.Lock` 367 次）。
3. **锁纪律已出现系统性裂纹**：虽然 [lock_hygiene_test.go](../../internal/server/lock_hygiene_test.go) 用静态黑名单守住部分 `Server.mu` 重入与 `store.mu` 回调重入，但实测仍检出：
   - **违背自身注释不变式**：`provider_switch.go:130` 要求不在 `Server.mu` 下调用原生 session 锁方法，但 `server.go:5356-5360`、`workspace_status.go:143`、`agent_attention.go:138`、`finish_notification.go:117`、`idle_runtime_cleanup.go:271-278` 均在 `Server.mu` 下直接调用 `mp.session.*`。
   - **持锁磁盘与网络 I/O**：`Server.mu` 下存在 **16 处** `s.store.GetAgent/UpsertAgent/UpdateAgent` 调用（如 `server.go:5093,5155`、`agent_attention.go:52,68,87,109,119`、`provider_switch.go:140,156,199`）；`providerCatalogMu` / `providerCatalogPublishMu` 下存在磁盘写入/删除与广播；`diffDeliveryLocks[i]`（256 槽条带锁）下直接执行 `sink.SendBinary`。
   - **黑名单防护盲区**：`isServerMutex`（`lock_hygiene_test.go:143-155`）只识别 `s.mu` 与 `server.mu`，遗漏 `b.srv.mu`（`chief_bridge.go` 中 11 处 `Lock()`）。
4. **实锤资源泄漏路径**：
   - `s.directorySyncSinks`（`server.go:412,6142`）全包 **0 处 `delete`**，断连 socket 永久驻留。
   - `s.labelSubscribers`（`server.go:562`、`ws_project.go:1385`）的清理函数 `removeLabelSubscriber`（`ws_project.go:1390`）在生产代码中 **0 处调用**；且 `workspace.label.update` 实际仍全量广播（`ws_project.go:1308`），与 [docs/architecture.md](../architecture.md) 描述漂移。
   - `cleanupVirtualHostSink`（`hosts_link.go:474-500`）未走 `serveSessionOnSinkGreeted` 的清理路径，漏清 `terminalDelivered`、`tunnelExposureSubscriptions`、`mcpStatusSubscriptions`、`mcpAccessSubscriptions` 等表，且未调用 `releaseTerminalSubscriptions` / `cleanupMCPServerSubscriptions`。
   - `relayRuntime.Stop()`（`relay_runtime.go:179`）在生产代码中 **0 处调用**，`server.go:827` 又以 `context.Background()` 调用 `ApplyRelayConfig`，`Server.Close()` 无法停止 relay supervise goroutine。
   - `serialQueue`（`serial_queue.go:13-60`）无 `Stop()`，每个 `New()` 泄漏 1 条 worker goroutine。
5. **高价值深模块方向清晰**：`internal/server` 的 174 个生产文件并非均匀混乱——`accessService`、`connectedHosts`、`networkTunnelService`、`tunnelExposureManager`、`observationService` 已有雏形，真正的重构杠杆在收拢 38 张 `map[frameSink]` 为单一连接会话注册表、收拢 Agent runtime/lifecycle/turn/handoff 状态机、合并 `cachedPiModels` 到 provider catalog，并统一后台 goroutine 的 `owner` 与关停协议。

---

## 2. 可复现量化度量

> 以下统计由只读 Go AST 脚本在基线 `79f4bda8bf5e68e42ef0f3e2775203b0b9625636` 上对 `internal/server` 运行得出；关键计数附带等效 `git grep` 复现命令。

### 2.1 体量与生产/测试分布

| 范围 | 文件数 | 行数 | 占比（按行数） |
| --- | ---: | ---: | ---: |
| `internal/server/*.go` 生产 | 169 | 62,584 | 48.7% |
| `internal/server/*_test.go` 测试 | 301 | 64,270 | 50.1% |
| 子包生产（`idlecleanup/` + `skills/`） | 5 | 592 | 0.5% |
| 子包测试 | 3 | 955 | 0.7% |
| **合计** | **478** | **128,401** | **100.0%** |

根包 169 个生产文件的行数直方图：`<100` 行 **40 个**、`100-299` 行 **72 个**、`300-599` 行 **32 个**、`600-999` 行 **15 个**、`>=1000` 行 **10 个**。

复现命令（PowerShell）：

```powershell
$all = Get-ChildItem internal/server -Recurse -Filter '*.go'
$prod = $all | Where-Object { $_.Name -notlike '*_test.go' }
$test = $all | Where-Object { $_.Name -like '*_test.go' }
[pscustomobject]@{
  AllFiles  = $all.Count
  ProdFiles = $prod.Count
  ProdLines = ($prod | Get-Content | Measure-Object -Line).Lines
  TestFiles = $test.Count
  TestLines = ($test | Get-Content | Measure-Object -Line).Lines
}
```

### 2.2 Top 20 生产文件（按行数）与 `*Server` 耦合度

| # | 文件 | 行数 | `*Server` 方法数 | 触碰 `Server` 字段数 |
| ---: | --- | ---: | ---: | ---: |
| 1 | `server.go` | 6,952 | 79 | 87 |
| 2 | `chief_bridge.go` | 2,465 | 4 | 3 |
| 3 | `ws_git_system.go` | 2,228 | 14 | 17 |
| 4 | `ws_project.go` | 2,073 | 41 | 14 |
| 5 | `ws_agent.go` | 1,882 | 31 | 18 |
| 6 | `ws_workspace.go` | 1,526 | 27 | 9 |
| 7 | `access.go` | 1,435 | 0 | 0 |
| 8 | `session_scope.go` | 1,171 | 5 | 3 |
| 9 | `runtime_services.go` | 1,054 | 23 | 23 |
| 10 | `daemon_clients.go` | 1,027 | 20 | 33 |
| 11 | `mcp_server_agents.go` | 985 | 0 | 0 |
| 12 | `provider_catalog.go` | 976 | 34 | 22 |
| 13 | `connected_hosts_link.go` | 972 | 0 | 0 |
| 14 | `mcp_server_workspace.go` | 958 | 8 | 3 |
| 15 | `ws_access.go` | 926 | 25 | 14 |
| 16 | `ws_plugin_setup.go` | 876 | 17 | 9 |
| 17 | `network_tunnel_session.go` | 819 | 0 | 0 |
| 18 | `skills.go` | 809 | 1 | 1 |
| 19 | `connected_hosts.go` | 809 | 0 | 1 |
| 20 | `ws_auth.go` | 738 | 14 | 23 |

说明：第 7、11、13、17、19 项已经不直接挂载 `*Server` 方法或直接触碰字段，属于同包内相对独立但尚未拆包的子模块。Top 5 测试文件为 `idle_runtime_cleanup_test.go`（1,355 行）、`stream_conformance_test.go`（1,320 行）、`skills_delegation_test.go`（1,021 行）、`mcp_remaining_tools_test.go`（948 行）、`daemon_password_test.go`（913 行）。

### 2.3 全包 174 个生产文件领域聚类

| 领域聚类 | 生产文件数 | 行数 | 占比 | `*Server` 方法数 |
| --- | ---: | ---: | ---: | ---: |
| Workspace / Project / Git / Files / Terminal | 21 | 10,805 | 17.1% | 189 |
| Core / Runtime / Update（含 `server.go`、`idlecleanup`） | 11 | 10,187 | 16.1% | 144 |
| MCP Server 与 Agent MCP | 22 | 9,017 | 14.3% | 45 |
| Access / Auth / Clients | 8 | 6,045 | 9.6% | 76 |
| Chief / Skills | 16 | 5,615 | 8.9% | 16 |
| 其余零散辅助（config reload、auto archive、cursor、host target、owner IPC、timeline projection 等） | 37 | 5,039 | 8.0% | 53 |
| Providers / Catalog / Switch | 21 | 4,349 | 6.9% | 86 |
| Agent Lifecycle / Timeline | 19 | 4,297 | 6.8% | 82 |
| Host Links / Relay | 10 | 4,147 | 6.6% | 28 |
| Tunnels / Tailscale | 8 | 3,299 | 5.2% | 23 |
| Schedules | 1 | 376 | 0.6% | 9 |
| **合计** | **174** | **63,176** | **100.0%** | **751** |

### 2.4 `type Server struct` 194 个字段分类与扩散热点

`type Server struct` 定义于 `internal/server/server.go:303-646`，共 **194 个字段**（含 20 个锁字段：`mu` + 18 个 `sync.Mutex` + 1 个 `sync.RWMutex` + 1 个 `[256]sync.Mutex`；另含 2 个 `sync.Map`、4 个 `sync.WaitGroup`、1 个 `sync.Once`）。

| 字段类别 | 字段数 | 占比 | 代表字段 |
| --- | ---: | ---: | --- |
| Daemon 核心/配置/更新/控制/后台生命周期 | 51 | 26.3% | `homeDir`、`bgCtx`/`bgWg`/`bgSpawnMu`、`pollStop`、`store`、`lastConfigSnapshot`、`corsCache`、`controlQueue`、`update`、`skillsQueue`、`relay`、`agentPersistence`、`autoName*` |
| 连接/会话/鉴权/订阅（含平行 `frameSink` map） | 36 | 18.6% | `connections`、`sinkClients`、`clientSessions*`、`sinkPermissions`、`sinkScopes`、`sinkAccountIDs`、`timelineViews`、`directorySyncSinks`、`labelSubscribers` |
| Provider 目录/缓存/探测/用量 | 34 | 17.5% | `providerCatalog*`（18 字段）、`cachedPiModels/Cwd/Launch/Commands`、`providerAvailability`、`accountUsage*`、`externalUsage*` |
| Project / Workspace / Git / Diff / Files | 34 | 17.5% | `directory`、`fileSubs`/`diffSubs`/`diffDeliveryLocks`、`checkout*`、`workspaceStatus*`、`diffEngine`/`diffSent`、`observation`/`gitInvalidations`/`prStatus`、`setupRuns*`、`pendingUploads` |
| Agent 生命周期/运行时/结算 | 11 | 5.7% | `agents`、`agentLoads`、`idleCleanup`、`lifecycleMutations`、`idleGates`、`lifecycleGates`、`submittedPrompt*`、`notifiedChildren*`、`idempotentAgents` |
| Connected Hosts / 多路复用链路 | 9 | 4.6% | `connectedHosts`、`hostLinkChannels`、`hostRoutes`、`hostLinkFlow*`、`hostLinkOutput*`、`sinkRouted`、`sinkServesHostLink` |
| MCP Server / Agent 凭证与 Token | 7 | 3.6% | `mcpServer`、`mcpConfigMu`、`agentCredentials`、`agentMCPTokens`、`agentMCPLaunching` |
| Terminal / Workspace Scripts | 6 | 3.1% | `terminals`、`terminalSlotsByID`、`terminalUnsubscribers`、`terminalDelivered`、`scriptPorts`、`workspaceScripts` |
| Network Tunnels / 暴露管理 | 3 | 1.5% | `networkTunnel`、`tunnelSessions`、`tunnelManager` |
| Schedules / Chief | 2 | 1.0% | `schedules`、`chief` |
| 全局粗粒度互斥锁（`Server.mu`） | 1 | 0.5% | `mu` |
| **合计** | **194** | **100.0%** | — |

注：`Server` 上另有 **3 个 `map[frameSink]` 字段**按域归入 Connected Hosts/Tunnels/Terminal（如 `terminalUnsubscribers`、`terminalDelivered`、`tunnelSessions`、`hostLinkFlowBytes`、`hostLinkOutputBytes`、`sinkRouted`、`sinkServesHostLink`），总计 `map[frameSink]...` 字段共 **38 个**（完整清理矩阵见第 5.3 节）。另外 `skipProviderCatalogWarmup`（`server.go:639`）在 AST 字段引用扫描中显示 0 处读取，待排查是否为历史残留字段。

**跨文件扩散 Top 15 字段**（仅统计 `*Server` 接收者或参数访问，不含测试）：

| # | 字段 | 触碰文件数 | 引用次数 |
| ---: | --- | ---: | ---: |
| 1 | `store` | 66 | 279 |
| 2 | `mu` | 54 | 649 |
| 3 | `agents` | 26 | 103 |
| 4 | `homeDir` | 23 | 35 |
| 5 | `bgWg` | 13 | 24 |
| 6 | `chief` | 12 | 101 |
| 7 | `connections` | 10 | 35 |
| 8 | `piCommand` | 10 | 19 |
| 9 | `serverID` | 10 | 17 |
| 10 | `terminals` | 9 | 29 |
| 11 | `pollStop` | 9 | 16 |
| 12 | `listenAddr` | 8 | 12 |
| 13 | `version` | 8 | 10 |
| 14 | `terminalSlotsByID` | 7 | 13 |
| 15 | `providerCatalogMu` | 6 | 77 |

`Server` 字段触碰数最多的非 `server.go` 文件：`daemon_clients.go`（33 字段）、`runtime_services.go`（23）、`ws_auth.go`（23）、`provider_catalog.go`（22）、`ws_agent.go`（18）、`ws_git_system.go`（17）、`update_watcher.go`（15）、`ws_project.go`（14）、`ws_access.go`（14）、`runtime_metrics.go`（14）、`idle_runtime_cleanup.go`（13）。

### 2.5 包级依赖扇出与扇入

- **扇出（生产文件导入 42 个 `internal/*` 包）**：
  - 高频：`internal/store`（68 文件；`git grep -n 's\.store\.'` 共 282 行，另有 `b.srv.store.` 31 行）、`internal/agent/providers`（34 文件）、`internal/agent/sdk`（28）、`internal/workspace`（23）、`internal/agent/labels`（17）、`internal/home`（15）、`internal/agent/pi`（13）、`internal/pathutil`（11）、`internal/terminal`（10）、`internal/authz`（9）、`internal/chief`（9）、`internal/proc`（9）。
  - 外部依赖（仅 5 个）：`github.com/coder/websocket`（11 文件）、`github.com/modelcontextprotocol/go-sdk/mcp`（2）、`golang.org/x/sys/windows`（2）、`github.com/Microsoft/go-winio`（2）、`github.com/skip2/go-qrcode`（1）。
- **扇入（极窄，利于包内演进）**：
  - `internal/server` 仅被 `internal/cli`（含测试 23 个文件）与 `internal/tray`（4 个文件）直接导入。
  - `internal/server/skills` 仅被 `internal/chief/delegation.go` 导入。

### 2.6 并发原语量化（生产 vs 测试）

| 原语 | 生产代码（含子包） | 测试代码（含子包） |
| --- | ---: | ---: |
| `Lock()` | 805 | 343 |
| `RLock()` | **1**（仅 `server.go:5982` `corsMu`） | 0 |
| `sync.Mutex` 字段 | 88 | 35 |
| `sync.RWMutex` 字段 | 1 | 0 |
| `sync.WaitGroup` 字段 | 7（`server.go` 4、`pr_status.go` 1、`provider_availability.go` 2） | 7 |
| `sync.Once` 字段 | 15 | 24 |
| `sync.Map` 字段 | 2（`projectIcons`、`worktreeLifecycleLocks`） | 0 |
| `go` 语句 | 92（根包 91 + `idlecleanup` 1；含匿名字面量 57） | 162 |
| `time.NewTicker` | 12（均含 `defer ticker.Stop()`） | 2 |
| `time.AfterFunc` | 8 | 0 |
| `time.NewTimer` | 7 | 1 |
| `context.WithCancel` | 12 | 18 |
| `context.WithTimeout/Deadline` | 80 | 131 |

复现命令（近似快速核对，AST 统计为上表精确值）：

```powershell
git grep -n 's\.mu\.Lock()' -- internal/server ':!*_test.go' | Measure-Object -Line
git grep -n 's\.store\.' -- internal/server ':!*_test.go' | Measure-Object -Line
git grep -n '\bRLock()' -- internal/server ':!*_test.go'
git grep -n 'time\.NewTicker\|time\.AfterFunc\|time\.NewTimer' -- internal/server ':!*_test.go'
```

---

## 3. 分级证据清单

### P0（正确性 / 资源泄漏 / 明确违背不变式）

| ID | 证据位置 | 复现命令 | 现象 | 影响维度 | 分类 | 建议目标缝 | 迁移风险 / 规模 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| **F-01** | `server.go:412,782,6142` | `git grep -n 'directorySyncSinks' -- internal/server ':!*_test.go'` | `s.directorySyncSinks` 只写不删，断连 socket 及其引用对象永久驻留至进程退出 | 正确性 / 性能 | 真实债务 | 统一连接会话注册表（单一 `sinkRegistry` 条目） | 低 / S |
| **F-02** | `server.go:562`; `ws_project.go:1308,1374-1400` | `git grep -n 'labelSubscribers\|removeLabelSubscriber' -- internal/server ':!*_test.go'` | `removeLabelSubscriber` 生产代码 0 调用，断连 socket 永久滞留 `s.labelSubscribers`；同时 `workspace.label.update` 仍走全量 `broadcastSessionMsg`，与 [docs/architecture.md](../architecture.md) 宣称“未订阅会话无 label 流量”矛盾 | 正确性 / 性能 / 维护 | 真实债务 | 统一连接订阅注册表 + 与文档对齐 | 低 / S |
| **F-03** | `hosts_link.go:441,474-500`; `daemon_clients.go:762-786`; `server.go:1455-1509` | `git grep -n 'cleanupVirtualHostSink\|serveSessionOnSink' -- internal/server ':!*_test.go'` | 虚拟 `hostLinkSink` 不经 `serveSessionOnSinkGreeted`，`cleanupVirtualHostSink` 维护第三份不完整清理逻辑，漏删 `terminalDelivered`/`tunnelExposureSubscriptions`/`mcpStatusSubscriptions`/`mcpAccessSubscriptions`/`directorySyncSinks`/`labelSubscribers`，且未调用 `releaseTerminalSubscriptions`、`cleanupMCPServerSubscriptions` | 正确性 / 性能 / 安全 | 真实债务 | 连接会话生命周期模块（单一 `detachSink` 入口） | 中 / M |
| **F-04** | `server.go:827,864-999`; `relay_runtime.go:108-110,179-188`; `ws_git_system.go:1679,1732,1752`; `daemon_clients.go:976` | `git grep -n 'relay\.Stop\|ApplyRelayConfig' -- internal/server ':!*_test.go'` | `New()` 用 `context.Background()` 启动 relay，且 `Server.Close()` 从未调用 `s.relay.Stop()`；内嵌/测试场景调用 `Close()` 后 `supervise` goroutine 永久存活并持续重连 | 正确性 / 性能 | 真实债务 | Relay 运行时所有权缝（绑定 `bgCtx` + `Close` join） | 低 / S |
| **F-05** | `server.go:5356-5360`; `workspace_status.go:143`; `agent_attention.go:138`; `finish_notification.go:117`; `idle_runtime_cleanup.go:271-278`（对照 `provider_switch.go:130`） | `git grep -n 'PendingPermissions\|ActiveTurn\|session\.Status' -- internal/server ':!*_test.go'` | `provider_switch.go:130` 明确注释不得在 `Server.mu` 下获取原生 session 锁，但上述 5 处均在 `Server.mu` 内直接调用 `mp.session.Status()` / `PendingPermissions()` / `ActiveTurn()` / `ListSubagents()`，存在跨锁阻塞与死锁风险 | 正确性 / 性能 | 真实债务 | Agent runtime snapshot 读缝（先复制 `mp`/`session` 引用再解锁读状态） | 中 / M |
| **F-06** | `agent_harness_switch.go:34-43` | `git grep -n 'UpsertAgent' -- internal/server/agent_harness_switch.go` | `_ = s.store.UpsertAgent(*rec)` 忽略持久化错误，仍继续删除 `s.agents[rec.ID]`、关闭旧 session、撤销 MCP token 并广播新 `provider`；磁盘写失败会导致内存/客户端/磁盘三方分叉 | 正确性 | 真实债务 | Agent 切换/持久化事务缝（与 `provider_switch.go:140` 保持 fail-closed） | 低 / S |
| **F-07** | `builtin_tunnel_providers.go:227-232` | `git grep -n 'time\.Sleep' -- internal/server/builtin_tunnel_providers.go` | `tunnelCLIProcessHandle.Close()` 启动无 cancel/无 Wait 的 goroutine，2 秒后未加锁读取 `h.cmd` 并盲目调用 `Kill()`，存在 data race 与进程已退出后误操作/goroutine 泄漏风险 | 正确性 / 安全 | 真实债务 | 子进程终止适配器（复用 `proc.ShutdownProcessTree`） | 低 / S |

### P1（锁争用 / 持锁 I/O / 并发无界 / 多源漂移）

| ID | 证据位置 | 复现命令 | 现象 | 影响维度 | 分类 | 建议目标缝 | 迁移风险 / 规模 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| **F-08** | `server.go:4572,4618,5093,5155,5938`; `agent_attention.go:52,68,87,109,119`; `provider_switch.go:140,156,199`; `provider_switch_dispatch.go:43`; `provider_switch_resolution.go:115`; `chief_bridge.go:652`; `idle_runtime_cleanup.go:195`; `ws_git_system.go:1748` | `git grep -n -E 's\.store\.(GetAgent|UpsertAgent|UpdateAgent)' -- internal/server/server.go internal/server/agent_attention.go internal/server/provider_switch*.go` | **16+ 处**在持有全局 `Server.mu` 期间执行 `s.store` 磁盘读写与 `store.mu` 加锁；磁盘抖动直接冻结全部 WS 连接、终端、agent 字典和生命周期门。虽 [lock_hygiene_test.go](../../internal/server/lock_hygiene_test.go) 检查了 `store.mu -> store.mu`，但未守住 `Server.mu <-> store.mu` 双向环 | 性能 / 正确性 | 真实债务 | Agent repository + CAS/版本号提交缝（先释放 `Server.mu` 再落盘） | 高 / L |
| **F-09** | `provider_catalog.go:744,772`; `provider_catalog_directories.go:148`; `runtime_services.go:1035` | `git grep -n -E 'persistProviderCatalogCacheLocked|clearProviderCatalogCache' -- internal/server ':!*_test.go'` | 持有 `providerCatalogMu`（及 `providerCatalogPublishMu`）执行原子写盘/删除文件；`broadcastProviderSnapshot` 持有 `providerCatalogPublishMu` 调用 `broadcastSessionMsg` | 性能 / 维护 | 真实债务 | 独立 `providerCatalog` 模块（内存发布与磁盘落盘/广播解耦） | 中 / M |
| **F-10** | `runtime_services.go:221,261,285,348` | `git grep -n 'diffDeliveryLock' -- internal/server ':!*_test.go'` | 256 槽哈希条带锁（`sha256(subID)[0]`）在持有期间调用 `sink.SendBinary`（`wsSink` 超时 10s）。慢客户端或槽位哈希碰撞会连坐阻塞无关 `subID` 的注册、注销与更新 | 性能 | 真实债务 | 按订阅对象而非 256 哈希槽串行化发送 | 中 / S |
| **F-11** | `ws_agent.go:1264-1322`; `server.go:216`; `tailscale.go:147-197` | `git grep -n -E 'permissionMu\.Lock|subagentsMu\.Lock|tailscaleSetMu\.Lock' -- internal/server ':!*_test.go'` | 多把局部锁持有期间直接执行 `store` I/O、`sendSessionMsg` 或 `broadcastSessionMsg`（从而叠加 `Server.mu` 与网络超时） | 性能 / 正确性 | 真实债务 | 把锁收敛到内存状态转换，副作用在解锁后触发 | 中 / M |
| **F-12** | `serial_queue.go:13-60`; `server.go:787,809`; `server.go:1695`; `server.go:4928`; `server.go:6505`; `pr_status.go:55-60,286,306,322,356`; `schedule_runner.go:60`; `chief_bridge.go:1499,1519,1861,2369,2401`; `ws_project.go:2027`; `ws_plugin_setup.go:557` | `git grep -n 'bgWg\.Add\|registerBackgroundGoroutine' -- internal/server ':!*_test.go'` | 92 条 `go` 语句中仅有少数纳入 `s.bgWg` 或专属 `WaitGroup`。`serialQueue` 无 `Stop` 必泄漏；`handleTextFrame` 按帧 spawn 无界 goroutine；`pr_status.go` 四处后台任务用 `context.Background()` 且 `closePRStatus()` 未等待；`captureFinalUsage`（`server.go:4928`）既不入 `bgWg` 也不入 `agentPersistence` | 正确性 / 性能 | 真实债务 | 统一后台任务 supervisor 缝（`scope` ctx + `WaitGroup` + close barrier） | 中 / M |
| **F-13** | `access.go:592,635,818,935,967,1004,1067,1084,1199,1285,1406`; `ws_access.go:160-188` | `git grep -n 'onAccountsChange' -- internal/server ':!*_test.go'` | 11 处变更后各自 `go a.onAccountsChange()` 无序触发，`notifyAccessAccountsChanged` 再按订阅者 spawn `go func()` 推送无序列号快照；快速连续修改（如授权后立刻吊销）可能乱序到达前端 | 正确性 / 安全 | 真实债务 | `accessService` 内置单调版本 + 串行通知器 | 低 / S |
| **F-14** | `server.go:600-605,2014`; `ws_agent.go:49-77`; `runtime_services.go:714-720` | `git grep -n 'cachedPiModels\|providerSnapshotTag' -- internal/server ':!*_test.go'` | 独立的 `cachedPiModels/Cwd/Launch/Commands` 与 `providerCatalogs` 并存；`providerSnapshotTag()`（`runtime_services.go:714`）竟只哈希 `len(s.cachedPiModels)` 计算 ETag，不反映 `providerCatalogs` 真实变化 | 正确性 / 维护 | 真实债务 | 删除 `cachedPi*`，统一由 `providerCatalog` 提供快照与 ETag | 低 / S |
| **F-15** | `lock_hygiene_test.go:19-74,143-155`; `server.go:125,4329,6103`; `provider_switch_resolution.go:142` | `git grep -n 'settlingTurns' -- internal/server ':!*_test.go'` | `lock_hygiene_test.go` 是手写黑名单且不识别 `b.srv.mu`（`chief_bridge.go` 有 11 处 `Lock()`），无法替代深模块锁封装；`settlingTurns` 注释仅保护 Chief 终态消费，却被复用为 `OnEvent` 回调存活计数、`publishAgentUsage` 和 `resolveHandoff` 占位计数，造成语义漂移并阻塞 `provider_switch.go:34` / `chief_bridge.go:2024` | 维护 / 正确性 | 真实债务 | 将 `settlingTurns` 拆清为 `inFlightCallbacks` 与 `chiefSettling`；从结构上减少自加锁 helper | 中 / M |

### P2（结构巨型化 / 认知成本 / 文档偏移）

| ID | 证据位置 | 复现命令 | 现象 | 影响维度 | 分类 | 建议目标缝 | 迁移风险 / 规模 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| **F-16** | `server.go:1746-2590` | `git grep -n 'case ".*":' -- internal/server/server.go \| Measure-Object -Line` | `handleSessionMessage` 达 845 行、135 个 `case`，与 `serveSessionOnSinkGreeted`、`New`（210 行）、`Close`（136 行）及 16 个启动期后台循环全堆在 `server.go` | 维护 | 真实债务 | 路由表按域注册（`router` + 域 adapter）+ 启动/关闭编排显式化 | 中 / L |
| **F-17** | `server.go:3618` | `git grep -n '_ = s\.store\.UpsertAgent' -- internal/server ':!*_test.go'` | `handleSendAgentMessage`（及多处如 `agent_attention.go:68,87,119`、`server.go:4946`）静默丢弃 `UpsertAgent` 错误，导致内存状态与持久化无告警分叉 | 正确性 / 维护 | 真实债务 | 在 Agent state store 缝集中处理持久化错误与回滚/日志 | 中 / M |
| **F-18** | `server.go:639`; `docs/architecture.md`; `docs/timeline-sync.md` | `git grep -n 'skipProviderCatalogWarmup\|server\.go:3752' -- .` | `docs/architecture.md` 与 `docs/timeline-sync.md` 仍引用 `broadcastSessionMsg` 在 `server.go:3752`（基线实为 `server.go:5184`，`3752` 为 `handleFetchAgentTimeline`）；`skipProviderCatalogWarmup` 字段在 `*Server` 方法体中 0 处读取 | 维护 | 真实债务 | 清理无用字段并在 `#364` 定界后同步 docs | 低 / S |

### 有意设计 / ADR 约束（不应“修掉”）

| 机制 | 证据位置 | 为何是有意设计 |
| --- | --- | --- |
| `idleRuntimeCleanup` 与 Chief 的 `AlwaysCollectable` | `idle_runtime_cleanup.go:100-108`、[ADR-0006](../adr/0006-idle-runtime-cleanup-for-chief-sessions.md) | 收集空闲运行时是 Chief 重载 `AGENTS.md` context region 的唯一机制，不应改为 `/reload` 或原地重启 |
| `sessionMessageNeedsOrder` 内联执行少数消息 | `server.go:1723-1744`、[docs/architecture.md](../architecture.md) | `file.upload.request`、各类 subscribe、archive/undo 等注册 socket 级状态或预留操作，必须先于后续帧完成 |
| `agentPersistence` 独立 `WaitGroup` + `agentPersistenceClosing` | `server.go:456-459,984-988` | 先等 provider `CloseAndWait()` 排空事件回调再封门等待持久化完成，避免关闭期间丢弃合法完成态 |
| `skillsQueue` FIFO 串行队列 | `serial_queue.go:5-12`、`server.go:1686-1693` | 避免技能文件计划/删除竞态（仅需补 `Stop()` 与 `Wait()`，不要改成普通 Mutex） |
| `lock_hygiene_test.go` 的 `TestNoReentrantStoreCallbackLocks` | `lock_hygiene_test.go:160-166` | 对 `store.mu` 回调重入做静态门禁，迁移前应保留 |
| `provider_switch_dispatch.go` 先落盘 `ContextAttemptID` 再发送 | `provider_switch_dispatch.go:41-55`、[docs/agent-lifecycle.md](../agent-lifecycle.md) | 防止崩溃后重复注入私有切换上下文，fail-closed 是明确协议契约 |
| `workspace.label.update` 全量广播 / `session.events.set_subscription` 不做服务端过滤 | `server.go:5184`、`ws_project.go:1374` | 代码注释和 `docs/architecture.md`（对 `events.set_subscription`）已记录当前契约；仅 `labelSubscribers` 自身泄漏与文档矛盾需修正 |

---

## 4. 高杠杆深模块候选项（Deletion Test 与缝评估）

按 `codebase-design` 原则：**深度 = 调用方/测试每学一单位 interface 可行使的行为杠杆**，而非按文件行数机械拆分。以下用 deletion test 筛出真正值得抽取（或深化）的深模块，并标明**假缝/应删除的薄层**。

| 候选深模块 | 现状位置（散落度） | Deletion Test 判断 | 建议 External Seam / 小 Interface | 是否存在 ≥2 Adapter | 优先级 |
| --- | --- | --- | --- | --- | --- |
| **1. `connectionRegistry`（连接会话与订阅注册表）** | 38 张 `map[frameSink]` 散落在 `server.go`、`daemon_clients.go`、`ws_auth.go`、`hosts_link.go`、`authz.go`、`ws_access.go`、`ws_hosts.go`、`ws_mcp_server.go`、`ws_project.go` | **通过**：若删掉它，至少 12 个文件会重复手写 `attach`/`evict`/`cleanup` 与漏删 bug（已实锤 F-01/F-02/F-03） | `Register(sink, meta)`、`AttachClient`、`SetSubscription(sink, kind, sub)`、`Snapshot(filter)`、`Detach(sink)`（幂等、单一销毁入口）、`Evict(pred, reason)` | **是**：直连 `wsSink`、E2EE relay adapter、虚拟 `hostLinkSink`、`mcpCaptureSink` | **P0（最高杠杆）** |
| **2. `agentRuntime`（Agent 生命周期、Turn 转换与持久化状态机）** | `server.go`（`agents`、`agentLoads`、`beginTurnTransition`、`syncPiPersistenceChecked`）、`idle_runtime_cleanup.go`、`provider_switch*.go`、`agent_controls.go`、`agent_attention.go`、`agent_archive_*.go`、`finish_notification.go` | **通过**：当前 `mp.recordMu`、`Server.mu`、`mp.transition`、`mp.admittedPrompts`、`mp.settlingTurns`、`mp.chiefDispatchMu`、`lifecycleMutations`、`idleGates`/`lifecycleGates` 八套机制耦合，删掉抽象后每个 RPC 都要重学全套锁序 | `EnsureLoaded(id)`、`AdmitPrompt(id, intent)`、`BeginTurnTransition`、`SwitchProvider`、`Archive/Unarchive`、`CollectIfIdle(id)`、`Snapshot(id)`（统一封住记录拷贝、session 锁外读取与持久化事务） | **是**：真实 provider session（Claude/Codex/Pi/OpenCode/ACP）与测试 fake/mock session | **P0** |
| **3. `providerCatalog`（目录探测、缓存与发布）** | `provider_catalog*.go`（18 个 `Server` 字段）、`provider_availability.go`、`cachedPi*`（4 字段）、`runtime_services.go:714,981-1040` | **通过**：当前 18 个字段挂在 `Server` 上，还需独立 `providerCatalogMu` + `providerCatalogPublishMu` 与重复 `cachedPi*` 缓存 | `Get(cwd)`（永不阻塞）、`Refresh(scope, providers)`、`Invalidate()`、`ETag(cwd)`、`Close()`；内部缝隔离磁盘缓存与 CLI probe | **是**：生产 CLI builder 与测试 `providerCatalogBuilder`（已存在于 `server.go:635`） | **P1** |
| **4. `accessControl` + `clientAuth`（已部分成型，需去回调并发乱序）** | `access.go`（0 个 `*Server` 字段）、`device_auth.go`、`daemon_password.go`、`ws_auth.go`、`ws_access.go`、`authz.go`、`session_scope.go` | **通过**：`access.go` 自身已基本深模块化，但与 `ws_auth.go`/`daemon_clients.go` 共享 15+ 张 `sink*` map，且通知机制乱序 | 保留并深化 `access` 接口：返回单调版本号与待驱逐会话条件，由 `connectionRegistry` 执行驱逐与串行广播 | **是**：直连密码/设备 key/邀请码/agent credential/owner IPC | **P1** |
| **5. `workspaceGit` / `checkoutTracker`（合并观测与 diff 缓存）** | `checkout_observation.go`、`git_invalidation.go`、`git_ref_probe.go`、`observation.go`、`diffstat.go`、`pr_status.go`、`runtime_services.go:210-365` | **通过**：若无统一追踪器，每个 workspace listing 和 diff pane 都要重复拼装 4 张 `checkout*` map 与 `prStatus` | `SubscribeDiff(id, sink, key)`、`Invalidate(cwd, reason)`、`CheckoutFacts(cwd)`、`Close()`（含等待后台任务排空） | **是**：真实 `filewatch` 与降级轮询 / 测试 `BYSPACE_DISABLE_FILE_OBSERVATION=1` | **P1** |
| **6. `hostLink` + `tunnel`（收口与 `Server` 共享的 map）** | `connected_hosts*.go`、`hosts_link*.go`、`ws_hosts.go`、`network_tunnel_*.go`、`tunnel_exposures.go`、`builtin_tunnel_providers.go` | **通过**：`connectedHosts`、`networkTunnelService`、`tunnelExposureManager` 已各自成块，仅需拿走 `Server` 上挂的 `hostLinkChannels`/`hostRoutes`/`tunnelSessions` 及 `cleanupVirtualHostSink` 分叉 | 以 `connectionRegistry` 为单一回调缝；`builtin_tunnel_providers` 复用 `proc.ShutdownProcessTree` | **是**：`cloudflared`、`tailscale-funnel`、测试 fake provider | **P2** |
| **7. `chiefBridge` / `schedules` / `mcpServer`（外部集成缝）** | `chief_*.go`（2,465+ 行）、`schedule_runner.go`、`mcp_server*.go`（9,017 行）、`agent_mcp_tokens.go` | **通过**：这三者本是 `Server` 的**消费方（door/adapter）**，却直接读 `b.srv.mu`、`b.srv.agents`、`b.srv.store` 并共享 `settlingTurns` | 为三者提供显式的窄 host interface（agent 查询/投递、workspace/terminal 操作、事件订阅），移除 `b.srv.mu` 直连 | **是**：WebSocket 入口、CLI、MCP Server、Telegram/Chief 都是同一核心能力的多门适配器 | **P2（依赖 #362 输出联合拍板）** |
| **8. `terminalRegistry` + `workspaceSetup`** | `ws_workspace.go`、`ws_plugin_setup.go`、`script_ports.go`、`terminal_attention.go` | **中等**：当前 `terminals` 与 `terminalSlotsByID` 散在 9 个文件；`setupRuns` 与 `setupSnapshots` 跨 `ws_project.go` 与 `ws_plugin_setup.go` | `Open/Get/Close/Subscribe/ListForWorkspace` 与 `Reserve/Run/StopSetup` | **否**（主要是单一 PTY 实现 + 测试替身），重点在于封装不变量而非过度抽象接口 | **P2** |

**不建议抽离的薄层 / 机械拆分陷阱**：
- **不要**按 `ws_*.go` 路由文件机械把 `Server` 拆成 `projectHandler` / `workspaceHandler` / `gitHandler` 却仍让它们共享 `*Server` 和 `s.mu`——这只是换文件排版，depth 与 locality 零提升。
- **不要**把 `selfLockingMethods` 黑名单再抽象成锁检测框架——根本解法是去掉跨层直拿 `Server.mu` 的需求。
- **`mcp_server_remaining_schemas.go`（657 行）**等纯静态 schema 定义虽行数多，但零状态零锁，没有并发/耦合杠杆，无需为拆分而拆分。

---

## 5. 锁序、并发与 goroutine 所有权

### 5.1 实测嵌套锁边与违背不变式路径（Mermaid）

以下边来自 Go AST 作用域跟踪扫描并经源码逐一核实（`audit_nested_locks.go`）：

```mermaid
flowchart LR
    subgraph L1["已实测嵌套锁边 (AST + 人工核实)"]
        D["Server.diffDeliveryLocks[i]"] -->|"runtime_services.go:222,262,287,352"| MU["Server.mu"]
        TS["Server.tailscaleSetMu"] -->|"tailscale.go:148"| MU
        CD["managedPi.chiefDispatchMu"] -->|"agent_harness_switch.go:36 / chief_dispatch.go:59"| MU
        MU -->|"ws_plugin_setup.go:170"| SR["Server.setupRunsMu"]
        MU -->|"hosts_link.go:243"| HC["hostLinkChannel.mu"]
        PC["providerCatalogPublishMu"] -->|"provider_catalog.go:756 / cache.go:406 / runtime_services.go:1015"| PCM["providerCatalogMu"]
        PS["prStatus.syncMu"] -->|"pr_status.go:96"| PM["prStatus.mu"]
        TM["tunnelExposureManager.transitionMu"] -->|"tunnel_exposures.go:439,472,496,549"| TMU["tunnelExposureManager.mu"]
        PW["daemonPasswordStore.mutationMu"] -->|"daemon_password.go:407-464"| PWS["daemonPasswordStore.stateMu"]
        SA["managedPi.subagentsMu"] -->|"server.go:216 via broadcastSessionMsg"| MU
        PMU["managedPi.permissionMu"] -->|"ws_agent.go:1297,1309,1322 via send/broadcast"| MU
        PC -->|"runtime_services.go:1035 via broadcastSessionMsg"| MU
    end

    subgraph L2["跨层 / 持锁 I/O 热点"]
        MU -->|"16+ 处"| ST["s.store.* (disk + store.mu)"]
        MU -->|"5 处违背 provider_switch.go:130"| NS["mp.session.* (native lock)"]
        MU -->|"agent_record.go:5 规定 leaf"| RM["managedPi.recordMu"]
        D -->|"runtime_services.go:348 (10s timeout)"| NET["sink.SendBinary"]
        PCM -->|"provider_catalog.go:744,772"| DISK["atomic write / os.Remove"]
        PMU -->|"ws_agent.go:1294"| ST
    end
```

说明：
- AST 初步扫描未发现直接词法环（`A -> B` 与 `B -> A` 同处函数体内直接嵌套），但**存在隐式跨调用环风险**：`Server.mu` 下调用 `mp.session.*`（5 处违背 `provider_switch.go:130`），若任一 provider adapter 在其自身锁内回调 `OnEvent` 或 `publishSubagent`（后者再拿 `subagentsMu -> Server.mu`），就会形成真实死锁环。
- `lock_hygiene_test.go` 当前只守住了 `s.mu`/`server.mu` 对 54 个手写黑名单方法的词法重入，以及 `store.mu` 回调重入 `store.mu`，**没有守住**：(1) `b.srv.mu`（`chief_bridge.go`）；(2) `Server.mu -> store.mu` 与未来潜在的 `store.mu -> Server.mu`；(3) `Server.mu -> mp.session.*`。
- `managedPi` 上并存 **6 把互斥锁 + 1 个 atomic 指针 + 3 个计数/引用字段**（`recordMu`、`chiefDispatchMu`、`permissionMu`、`usageMu`、`sessionBaselineMu`、`subagentsMu`、`transition`、`admittedPrompts`、`settlingTurns`、`closing`），外加 `Server` 上的 `lifecycleMutations` / `idleGates` / `lifecycleGates` 三张表——任何涉及 turn/reload/switch/archive 的流程都必须跨多套机制协调。

### 5.2 后台 goroutine 与 Timer 所有权现状

```mermaid
flowchart TD
    SRV["New(opts) (server.go:648)"] -->|"受 bgWg / pollStop 管理"| M1["filePoller / placementPoller / runtimeMetrics / idleRuntimeCleanup / backgroundGitFetch / checkoutObservation / gitInvalidations / chiefIdleSweep / updateWatcher"]
    SRV -->|"专属 Close / WaitGroup"| M2["observation / diffEngine / chief / schedules / mcpServer / connectedHosts / tunnelManager / networkTunnel / providerCatalogBuildWg / agentPersistence / autoNameWg"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U1["skillsQueue.run (serial_queue.go:35, 无 Stop)"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U2["relayRuntime.supervise (server.go:827 用 context.Background, Close 未调 Stop)"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U3["handleTextFrame 每帧 goroutine (server.go:1695, 无上限/无 join)"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U4["captureFinalUsage (server.go:4928, 未入 bgWg/agentPersistence)"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U5["pr_status 4 处后台任务 (pr_status.go:286,306,322,356, context.Background)"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U6["access 11 处 onAccountsChange + notifyAccessAccountsChanged (无序/无 join)"]
    SRV -->|"无 Close/Stop 或未接入 bgWg (泄漏/悬空风险)"| U7["schedule_runner:60 / chief_bridge:1499,1519,1861,2369,2401 / ws_project:2027 / ws_plugin_setup:557 / deliverControlRequests:6505"]
    SRV -->|"2s 盲杀无 cancel/Wait"| U8["tunnelCLIProcessHandle.Close (builtin_tunnel_providers.go:227)"]
```

关于 timer：12 处 `time.NewTicker` 全部具备 `defer ticker.Stop()`，退出路径取决于外层 ctx/channel 是否被关闭（注意 `server.go:1250` relay ping ticker 取决于 `ConnectRelay` 的 `ctx`，见 F-04；`server.go:6020` `startUsagePolling` 靠 `mp.stopUsagePolling()`；`server.go:6643` `waitForRunStart` 靠请求 `ctx`）。

### 5.3 38 张 `map[frameSink]` 平行表清理矩阵

脚本对比三个清理函数：`serveSessionOnSinkGreeted` defer（`server.go:1455-1509`）、`dropSinkStateLocked`（`daemon_clients.go:762-786`）、`cleanupVirtualHostSink`（`hosts_link.go:474-500`）。

| 分类 | 字段（共 38 张） | `server.go` 直删 | `dcEvict` | `hlCleanup` | 核实结论 |
| --- | --- | :---: | :---: | :---: | --- |
| 三处均删或由被调函数删 | `sinkProducers`、`sinkSourceIDs`、`sinkPermissionCeilings` | yes | yes | yes | 一致（但 `hosts_link.go:482-484` 重复删了一遍） |
| `server.go` + `dcEvict` 删，`hlCleanup` 调 `dropSinkStateLocked` 覆盖 | `connections`、`timelineViews`、`connectionPresence`、`sinkPermissions`、`sinkAgentIDs`、`sinkAuthMethods`、`clientSubscriptions`、`sinkTransports`、`sinkRemoteIPs`、`sinkLocalEndpoints`、`sinkUserAgents`、`ownerSinks`、`accessSubscriptions`、`sinkScopes`、`sinkAccountIDs`、`sinkCredentialIDs`、`sinkProvenDevices`、`sinkRouted`、`sinkServesHostLink` | yes | yes | 经 `dropSinkStateLocked` | 基本覆盖（依赖手工同步三处列表） |
| `sinkClients` | `sinkClients` | 经 `detachClientSinkLocked` | yes | 经 `detachClientSinkLocked` | 已覆盖 |
| `hostsSubscriptions`、`tunnelSessions` | `hostsSubscriptions`、`tunnelSessions` | yes | **NO** | yes | `evictClientSessionsMatching` 到 read loop 退出之间存在窗口期 |
| `terminalDelivered`、`pendingChallenges`、`tunnelExposureSubscriptions` | 同左 | yes | **NO** | **NO** | **虚拟 host sink 漏删** |
| `terminalUnsubscribers` | `terminalUnsubscribers` | 经 `releaseTerminalSubscriptions` | **NO** | **NO** | **虚拟 host sink 未解绑终端回调** |
| `mcpStatusSubscriptions`、`mcpAccessSubscriptions` | 同左 | 经 `cleanupMCPServerSubscriptions` | **NO** | **NO** | **虚拟 host sink 漏删** |
| `relayAuthPending_`、`relayPasswordAuthed` | 同左 | 经 `relayAuthForget` | 经 `relayAuthForget`（`daemon_clients.go:825`） | **NO** | 虚拟 sink 不走 relay，风险低但仍分散 |
| `mcpCaptureSinks` | `mcpCaptureSinks` | **NO** | **NO** | **NO** | 仅在 `mcp_server_tools.go:299` 自管清理 |
| `hostLinkFlowBytes`、`hostLinkOutputBytes` | 同左 | **NO** | **NO** | **NO** | `hosts_link_flow.go:177,209` 归零时自删 |
| **`directorySyncSinks`** | `directorySyncSinks` | **NO** | **NO** | **NO** | **实锤永久泄漏（F-01）** |
| **`labelSubscribers`** | `labelSubscribers` | **NO** | **NO** | **NO** | **实锤永久泄漏（F-02）** |

---

## 6. 重复真相源（Multi-Source of Truth）核查

| 领域 | 真相源 A | 真相源 B（及 C） | 同步 / 缓存路径 | 漂移风险与证据 |
| --- | --- | --- | --- | --- |
| Agent 状态与身份 | `store`（`$BYSPACE_HOME/agents/.../*.json`） | `s.agents[id]`（`managedPi.record`） + `providers.ManagedSession`（`Status`/`ActiveTurn`/`PendingPermissions`/`Timeline`） | `mutateRecord`/`replaceRecord` + 各处手动 `UpsertAgent`/`UpdateAgent` + `syncPiPersistenceChecked` | **高**：多处忽略 `UpsertAgent` 错误（`agent_harness_switch.go:34`、`server.go:3618`、`agent_attention.go:68,87,119`、`server.go:4946`），或直接覆盖 `record`；读写路径需反复拼装 overlay（`workspace_status.go:129`、`server.go:5350`） |
| Agent 能力快照 | 运行时 `providers.CapabilitiesForConfig` + session reporter | `rec.CapabilitySnapshot`（落盘） | `capability_snapshot.go:67-134` 通过 `AdapterKey` 哈希比对复用 | **中**：通过 `AdapterKey` 缓解了跨 adapter 污染，但 `provider_session_prepare.go` 与 `server.go:5102,5145` 多点回写，未收口 |
| Provider 目录与 Pi 模型 | `s.providerCatalogs`（+ `provider-catalog-cache.json` + `providerCatalogPublished/Discovered/Floor`） | `s.cachedPiModels` / `s.cachedPiModelsCwd` / `s.cachedPiLaunch` / `s.cachedPiCommands` + `s.providerAvailability` | `provider_catalog.go` 与 `ws_agent.go:49-77` 各自探测与缓存 | **高（实锤漂移）**：`providerSnapshotTag()`（`runtime_services.go:714-720`）只读 `len(s.cachedPiModels)`，不感知 `providerCatalogs` 变化（F-14） |
| Workspace 与目录同步 | `store`（`projects.json`、`workspaces.json`、`agents`） | `s.directory`（`directorysync.Service` 序列与 tombstone） | 写 store 后各处手动调 `broadcastProjectUpsert`/`broadcastWorkspaceUpsert` | **中**：依赖调用方记得成对更新与广播，无事务发件箱约束 |
| Workspace 状态桶 | `s.agents` + `store` + `mp.session.PendingPermissions()` | `workspaceStatusBuckets` / `workspaceStatusEnteredAt` / `workspaceActivityAt` / `pendingInitialAgentDeadlines` | `refreshWorkspaceStatusBuckets()`（`workspace_status.go:150`） | **中**：依赖所有状态/权限变化点触发刷新 |
| Checkout Git 状态与 Diff | 磁盘 Git 仓库与工作树 | `diffEngine` + `diffRefreshed` + `diffSent` + `checkoutStatusFingerprints` + `checkoutDiffStats` + `checkoutGitRuntimes` + `checkoutShortHeadSHAs` + `prStatus.entries` | `observation` + `gitInvalidations` + `checkoutObserver` + `prStatus` + 各自手动失效 | **中**：多份缓存分别以 cwd、`gitdiff.Key`、`subID` 为键，跨文件维护一致性 |
| 客户端连接与鉴权 | `s.sinkClients` / `s.clientSessions` / `s.clientSessionsByKey` | 30+ 张平行 `map[frameSink]` + `access.json`（`accessService`） | `ws_auth.go` / `hosts_link.go` / `daemon_clients.go` 各自手工写入与三处清理 | **高（实锤泄漏与窗口期）**：见 5.3 节矩阵 |
| Daemon 配置 | `config.json`（`s.store.LoadDaemonConfig()`） + 环境变量 | `s.lastConfigSnapshot`、`s.corsCache`、`s.allowedHostnames`、`s.relay.config` | `ws_git_system.go:1706-1755` 的 `daemon.config.reload.request` 手工刷新 | **低-中**：当前 `reload` 已刷新 `corsCache` 与 `allowedHostnames`，但直接手改后若未触发 reload 会短暂漂移；且 `ws_git_system.go:1748` 在 `s.mu` 内读取 `store` |
| Setup 与 Workspace Scripts | 进程 `exec.Cmd` / `terminal.Session` | `s.setupRuns` + `s.setupSnapshots` + `s.workspaceScripts` | `ws_project.go` 与 `ws_plugin_setup.go` 双处维护 | **中**：`stopWorkspaceSetup` 跨 `setupRunsMu` 与 `mu` 同步，且 `setupSnapshot.mu` 内写 `snap.Log` |
| Terminal 索引 | `s.terminals`（`map[uint8]*terminal.Session`） | `s.terminalSlotsByID`（`map[string]uint8`）+ 持久化元数据 | 多处手动成对增删（`runtime_services.go:865`、`ws_git_system.go:968-969`、`ws_project.go:1591-1592`） | **低-中**：双索引靠手工同步维护，256 槽上限隐式耦合 |
| Label 订阅与广播 | `store.LabelCatalog` 序列 | `s.labelSubscribers` | `ws_project.go:1308` 全量广播 | **实锤泄漏 + 文档漂移**：`s.labelSubscribers` 从未用于过滤也从未删除（F-02） |

---

## 7. 平台与证据局限说明

1. **静态分析边界**：本报告基于 Windows 11 工作树上的 Go AST（语法级 `go/parser` + `go/ast`，未做跨函数完整类型解析/数据流 CFG 或 `go test -race` 动态执行）与人工源码核实。
   - 仅捕获了**同函数词法嵌套**的锁边及部分直接被调函数（如 `broadcastSessionMsg`）；跨多层 helper 的间接锁序仍可能在未来重构前通过 `-race` 或 `go/types` 调用图进一步补全。
   - 未执行 `npm run audit`、`go test` 全量套件或连接任何运行中的 daemon（遵守只读审计与不触碰 `6777`/`~/.byspace` 约束）。
2. **跨平台差异**：`internal/server` 包含少量平台专属文件（`owner_endpoint_{unix,windows}.go`、`process_signal_{unix,windows}.go`、`goose_catalog_cache_{darwin,linux,windows}.go`）；文件观测后端（inotify / kqueue / `ReadDirectoryChangesW`）属于 `internal/filewatch`，本报告未展开其内核层性能分析。
3. **未深挖的相邻包**：`internal/store` 的 `store.mu` 内部实现、`internal/agent/providers` 各个 adapter 的内部锁模型（能否被 `Server.mu` 下调用而安全无环）以及 `internal/cli` / `internal/tray` 的调用契约属于相邻研究域，需要与 `#362` 等报告交叉对账。
4. **统计口径说明**：`audit_domains` 中的“其余零散辅助（37 文件 / 5,039 行）”包含跨多个小主题的文件（如 `host_target.go` 575 行、`self_update.go` 467 行、`timeline_projection.go` 311 行、`scoped_wait.go` 292 行、`import_provider.go` 280 行），不影响 Top 领域占比与深模块判定。

---

## 8. 交接给下游决策票 `#364` 的开放决策问题

1. **首批深模块抽取顺序与范围**：是否先以 **P0 两项**（`connectionRegistry` 收拢 38 张 `map[frameSink]` + `agentRuntime` 收拢 `Server.mu`/`recordMu`/`settlingTurns`/`lifecycleMutations` 状态机）立项，还是先并行清理 `cachedPiModels`（F-14）与无 owner goroutine（F-04/F-07/F-12）这类低风险止血项？
2. **锁与持久化的硬规则**：是否将以下两条规则升级为静态门禁（替代手写黑名单）：
   - 禁止在 `Server.mu`（含 `b.srv.mu`）内调用 `store.*` 与 `mp.session.*`；
   - 禁止在任何状态锁内执行 `sendSessionMsg` / `broadcastSessionMsg` / `SendBinary` / 原子写盘（统一改为“锁内计算变更快照与事件，锁外落盘与广播”）。
3. **状态所有权与错误策略**：Agent 变更是否统一改为“单写者/状态机 + 持久化失败必 fail-closed”（修复 F-06、`server.go:3618` 等静默吞错），还是允许部分高频状态（如 `Usage`/`UpdatedAt`）采用 best-effort 异步落盘并明确区分协议？
4. **后台任务 lifecycle 统一协议**：`Server.Close()` 是否要求“所有生产 `go` 语句要么受 `bgWg` 管理，要么隶属显式实现 `Close()` 且阻塞等待退出的子模块”（涵盖 `relayRuntime`、`serialQueue`、`pr_status`、`access` 通知器、`captureFinalUsage`），并顺带给 `handleTextFrame`（`server.go:1695`）引入并发上限/backpressure？
5. **与 `#362` 的集成缝联合决策**：`chiefBridge`、`schedules` 与 `mcpServer` 是否从“直连 `*Server` 内部字段（如 `b.srv.mu`、`b.srv.agents`）”改为消费同一套窄 host interface？特别是 `chief` 的 `settlingTurns` 与 `chiefDispatchMu` 应归属 `agentRuntime` 还是 `chiefBridge`？
6. **文档与实现裁决（`workspace.label.update` 与 `skipProviderCatalogWarmup`）**：`workspace.label.update` 是改为真正按 `labelSubscribers` 过滤推送，还是删掉无用的 `labelSubscribers` 并同步修正 [docs/architecture.md](../architecture.md)？
7. **是否立 ADR**：建议在 `#364` 中评估是否新建 ADR 锁定 (a) `internal/server` 目标深模块缝与禁止新增 `Server` 平行 `map[frameSink]` 字段；(b) 锁序与锁外 I/O/broadcast 不变式；(c) 后台 goroutine 所有权与 `Close()` 排空契约。
