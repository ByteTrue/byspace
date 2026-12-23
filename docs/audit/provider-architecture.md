# Provider 架构、硬编码名称分支与术语碰撞审计报告

- **研究票**：[#357 盘点 Provider 架构、硬编码名称分支与术语碰撞](https://github.com/ByteTrue/byspace/issues/357)
- **下游决策票**：[#363 决策：Provider 统一能力模型、四层缝设计与术语定名](https://github.com/ByteTrue/byspace/issues/363)
- **审计基线**：`79f4bda8bf5e68e42ef0f3e2775203b0b9625636`（PR #348 合入后的 `main`）
- **产出分支**：`research/provider-architecture-audit`（只读研究，不开 PR，不合入 `main`）
- **范围**：`internal/agent/**`、`internal/server/**`、`internal/providerinstallation/**`、`internal/providercommand/**`、`internal/store/config_validation.go`、`internal/chief/config.go`、`internal/cli/**`、`web/src/**`（含 `provider-selection`、`provider-settings`、`protocol`、`composer`、`agent-controls`、`panels`、`settings`、`types` 等）

---

## 1. 执行摘要

在基线 `79f4bda8b` 上，PR #348 已将 Go 守护进程与上游 Paseo 的 Provider 行为基线对齐，且 `internal/server/provider_switch*.go` 已实现零 Provider 名称硬编码分支，Web 端（`web/src/`）非测试代码也仅剩 8 行（9 处）名称分支。然而，**Go 侧与跨层契约仍存在显著的四层 `seam` 泄漏与双轨真相源**：

1. **硬编码名称分支高度集中且绕过 `registry`/`driver`**：生产 Go 代码 625 个文件中，有 **162 行（189 处匹配）** 对 Provider ID 做直接相等/不等/`switch` 分支（其中 `internal/agent/providers` 占 125 处、`internal/server` 占 43 处、`internal/providerinstallation` 占 19 处、`internal/cli` 占 2 处）；另有 **63 行** 按 `spec.Protocol` 字符串做分散 `switch`。`internal/agent/providers/acp.go`（2,583 行）独揽 32 处名称分支，`acp_catalog.go`（298 行）占 15 处。
2. **确认一处真实死分支缺陷（P1 正确性）**：`internal/server/capability_snapshot.go:120` 按 `spec.Protocol` 分派时误写为 `case "mock":`，而 `internal/agent/providers/mock_provider.go:52` 实际协议为 `"mock-native"`，导致未加载的 `mock` `Agent session` 无法从 `RewindCapabilitiesFor("mock")` 取得 `Conversation: true`。
3. **跨端契约与默认值漂移（P1 正确性 / 维护）**：
   - `web/src/protocol/provider-manifest.ts` 与 `internal/agent/providers/driver.go` 的 `claude` / `codex` `defaultModeId` 及 `opencode` `modes` 不一致。
   - `web/src/protocol/provider-config.ts:41` 仅允许 `extends` 为 `["claude", "codex", "opencode", "pi", "acp"]`，拒绝文档已支持的 `omp`、`muse`、`agy`、`antigravity` 及链式派生 ID（见 `docs/custom-providers.md:19-20`）。
   - `internal/server/agent_profile_launch.go:126` 仅对字面量 `"copilot" || "cursor"` 附加发现的 features，别名扩展失去该行为；`internal/agent/providers/driver.go:602` 仅对字面量 `"claude"` 在错误态保留 fallback catalog。
   - `internal/server/idle_runtime_cleanup.go:175` 调用 `ResolveConfiguredProviderSpec(rec.Provider, nil, nil)`，丢失所有 `extends` 配置覆盖。
4. **空值默认回退 `"pi"` 高度分散**：全仓存在 **14+ 处** 把空 Provider ID 隐式回退为 `"pi"` 的实现点（另有一处 UI 独特回退为 `"codex"`：`web/src/panels/agent-panel.tsx:371`），且 `s.piCommand` 覆盖门控在 8 个调用点采用了 4 种不同判定式。
5. **四层 `seam` 混装与 `module` 过浅/过胖**：`driver.go`（1,102 行）混装了内置目录、Legacy `"" -> "pi"`、快照序列化、启动命令解析、会话工厂（含仅允许 `pi-rpc` 的 `ToolPolicy` 门控）、以及四家协议的 image block 编码器。配置解析存在 `ResolveProviderSpecWithConfig`（单跳，36 处调用）与 `ResolveConfiguredProviderSpec`（多跳校验，6 处调用）两套并存 `interface`，依赖 `EffectiveProviderConfigs` 原地改写克隆 map 的 `extends` 字段桥接。
6. **术语碰撞集中于 4 个核心词**：`Capability`（MCP Hub 开关 vs `AgentCapabilities`/`CapabilitySnapshot` vs ACP `clientCapabilities` vs Forge/UI 局部能力）、`Provider`（Agent 后端 vs `Tunnel provider` vs 上游模型提供方 `modelProvider`）、`Profile`（`HostProfile` vs `Agent profile` vs `ProviderOverride` 别名）、`Session`（WS 连接 vs `Agent session` vs Provider 原生会话日志）。

---

## 2. 可复现量化度量表

所有计数均针对基线 `79f4bda8bf5e68e42ef0f3e2775203b0b9625636`，排除测试与生成文件（`*_test.go`、`/testdata/`、`/testutil/`、`*.test.ts(x)`、`*.spec.ts(x)`、`web/e2e/`、`web/src/test/`、`*.aot.ts`）。

> **可复现性说明**：在 Windows PowerShell 5.1 中，向原生 `git.exe` 传递含双引号的正则容易被脱壳剥离。涉及引号的统计采用 `node` 扫描 `git ls-files`（只读脚本），无引号的检索给出等价 `git grep` 命令。

| 度量项 | 计数 | 范围 | 可复现命令 |
| --- | ---: | --- | --- |
| 生产 Go 文件总数 | 625 | 全仓非测试 `.go` | `node` 过滤 `git ls-files -- "*.go"`（排除 `_test.go`、`/testdata/`、`/testutil/`） |
| 含 Provider ID 字符串字面量的 Go 文件 / 行 | 102 文件 / 360 行 | 23 个 ID 列表¹ | 见下方只读 Node 扫描规则 A |
| Go 硬编码 Provider ID 分支行 / 匹配处 | **162 行 / 189 处** | `providers`:125、`server`:43、`providerinstallation`:19、`cli`:2 | 见下方只读 Node 扫描规则 A |
| 生产 TS/TSX 文件总数 | 1,354 | `web/src/` 非测试、非 `.aot.ts` | `node` 过滤 `git ls-files -- "web/src/*.ts" "web/src/*.tsx"` |
| 含 Provider ID 字符串字面量的 TS 文件 / 行 | 23 文件 / 108 行 | 23 个 ID 列表¹ | 见下方只读 Node 扫描规则 A |
| TS 硬编码 Provider ID 分支行 / 匹配处 | **8 行 / 9 处** | `types`:3、`composer`:2、`agent-stream`:1、`protocol`:1、`provider-selection`:1、`provider-settings`:1 | 见下方只读 Node 扫描规则 A |
| Go `spec.Protocol` 字符串分支行 | **63 行** | 13 个非测试 Go 文件 | 见下方只读 Node 扫描规则 B |
| `providerOrDefault` 调用与定义 | 3 处 | `server.go:4265`、`ws_workspace.go:550,1452` | `git grep -n 'providerOrDefault' -- '*.go' ':(exclude)*_test.go'` |
| `if provider == ""` 判定行 | 6 处 | `provider_policy.go`、`server.go` | `git grep -n 'if provider == ""' -- internal/server/server.go internal/server/ws_workspace.go internal/server/provider_policy.go` |
| `GetProviderSpec` 引用 | 19 处 / 10 文件 | 生产 Go | `git grep -n 'GetProviderSpec' -- '*.go' ':(exclude)*_test.go'` |
| `ResolveProviderSpecWithConfig` 引用 | 36 处 / 17 文件 | 生产 Go | `git grep -n 'ResolveProviderSpecWithConfig' -- '*.go' ':(exclude)*_test.go'` |
| `ResolveConfiguredProviderSpec` 引用 | 6 处 / 5 文件 | 生产 Go | `git grep -n 'ResolveConfiguredProviderSpec' -- '*.go' ':(exclude)*_test.go'` |
| `EffectiveProviderConfigs` 引用 | 9 处 / 7 文件 | 生产 Go | `git grep -n 'EffectiveProviderConfigs' -- '*.go' ':(exclude)*_test.go'` |
| `ProviderSpecForLaunch` 引用 | 25 处 / 21 文件 | 生产 Go | `git grep -n 'ProviderSpecForLaunch' -- '*.go' ':(exclude)*_test.go'` |
| `ProviderCommandForLaunch` 引用 | 22 处 / 13 文件 | 生产 Go | `git grep -n 'ProviderCommandForLaunch' -- '*.go' ':(exclude)*_test.go'` |
| `ResolveProviderLaunch` 引用 | 5 处 / 4 文件 | 生产 Go | `git grep -n 'ResolveProviderLaunch' -- '*.go' ':(exclude)*_test.go'` |
| `EffectiveProviderOptions` 引用 | 12 处 / 8 文件 | 生产 Go | `git grep -n 'EffectiveProviderOptions' -- '*.go' ':(exclude)*_test.go'` |
| `IsKnownProvider` / `ServedProviderIDs` | 7 处/6 文件 · 7 处/5 文件 | 生产 Go | `git grep -n 'IsKnownProvider' -- '*.go' ':(exclude)*_test.go'` |
| `providerConfigFor(` / `providersFromConfig(` | 38 处/18 文件 · 18 处/7 文件 | 生产 Go | `git grep -n 'providerConfigFor(' -- '*.go' ':(exclude)*_test.go'` |
| `managedPi` 遗留命名引用 | **100 处 / 23 文件** | `internal/server/*.go` 非测试 | `git grep -c 'managedPi' -- 'internal/server/*.go' ':(exclude)*_test.go'` |
| `startOrGetPiAgent` 引用 | 10 处 / 5 文件 | `internal/server/*.go` 非测试 | `git grep -n 'startOrGetPiAgent' -- 'internal/server/*.go' ':(exclude)*_test.go'` |
| `provider_switch*.go` 名称分支 | **0 处** | `internal/server/provider_switch*.go` | `git grep -n 'claude\|codex\|opencode\|acp\|omp\|muse\|copilot\|cursor' -- 'internal/server/provider_switch*.go' ':(exclude)*_test.go'` |
| `acp.go` / `acp_catalog.go` / `driver.go` / `server.go` 行数 | 2,583 / 298 / 1,102 / 6,952 | 关键大文件 | `(Get-Content <file>).Count`（POSIX: `wc -l <file>`） |

> ¹ **23 个被扫描 Provider ID**：`pi`, `claude`, `codex`, `opencode`, `acp`, `omp`, `copilot`, `cursor`, `muse`, `agy`, `antigravity`, `fx`, `goose`, `hermes`, `hoplite`, `mistral-vibe`, `kimi`, `kiro`, `trae`, `grok`, `minimax`, `zai`, `mock`。

### 只读扫描规则（规则 A / 规则 B）

在 POSIX shell 或 PowerShell 中以 `node` 运行即可复现：

- **规则 A（分支匹配正则）**：跳过注释行（`//` 或 `*` 开头），Go 匹配 `(?:(?:==|!=)\s*"(?:<IDs>)"|\bcase\s+(?:[^:\n]*)?"(?:<IDs>)")`，TS 匹配 `(?:(?:===|!==|==|!=)\s*["'\`](?:<IDs>)["'\`]|\bcase\s+["'\`](?:<IDs>)["'\`])`。
- **规则 B（协议分支正则）**：`(?:Protocol\s*(?:==|!=)|case\s+)"(?:pi-rpc|claude-stream|codex-rpc|opencode-http|acp|omp-rpc|msp|mock-native|mock)"|switch\s+.*Protocol`。

### 按 Provider ID 分布（规则 A 匹配数）

| Provider ID | Go 分支处数 | Go 字面量处数 | TS 分支处数 | TS 字面量处数 |
| --- | ---: | ---: | ---: | ---: |
| `acp` | 33 | 49 | 1 | 25 |
| `pi` | 20 | 56 | 1 | 10 |
| `copilot` | 17 | 19 | 0 | 5 |
| `claude` | 14 | 45 | 3 | 12 |
| `codex` | 14 | 42 | 0 | 8 |
| `hermes` | 12 | 13 | 0 | 5 |
| `agy` | 10 | 14 | 1 | 4 |
| `antigravity` | 9 | 17 | 0 | 0 |
| `opencode` | 7 | 30 | 3 | 10 |
| `omp` | 7 | 22 | 0 | 3 |
| `muse` | 7 | 18 | 0 | 3 |
| `mistral-vibe` | 7 | 9 | 0 | 6 |
| `cursor` | 6 | 33 | 0 | 10 |
| `goose` | 6 | 9 | 0 | 5 |
| `hoplite` | 5 | 8 | 0 | 3 |
| `kimi` | 5 | 6 | 0 | 4 |
| `minimax` | 3 | 5 | 0 | 1 |
| `mock` | 3 | 6 | 0 | 1 |
| `fx` | 2 | 2 | 0 | 4 |
| `grok` | 1 | 2 | 0 | 6 |
| `zai` | 1 | 2 | 0 | 0 |
| `kiro` / `trae` | 0 / 0 | 1 / 1 | 0 / 0 | 3 / 3 |

---

## 3. 核心问题 1：全仓按 Provider 名称硬编码分支分类清点

按五类用途归档（同一处只归主类别）：

### 3.1 兼容历史数据（Legacy Normalization）

| 位置 | 代码现象 | 分类 | 说明 |
| --- | --- | --- | --- |
| `internal/agent/providers/driver.go:224-225` | `if id == "" { id = "pi" }` | 有意设计（兼容旧记录） | 空 provider 视作 `"pi"`；但未收敛至单一归一化 `seam` |
| `internal/agent/providers/driver.go:1084` | `if strings.TrimSpace(id) == "" { return true }` | 有意设计（兼容旧记录） | `IsKnownProvider` 对空串返回 `true` |
| `internal/agent/providers/acp_options.go:77` | `if providerID != "agy" && providerID != "antigravity" \|\| ...` | 有意设计（#254 迁移） | 剥离旧版 Antigravity 模型 ID 中的 `-high` 等后缀 |
| `web/src/provider-selection/model-catalog.ts:32` | `if (provider !== "agy" \|\| !models) return selection;` | **真实债务（双端重复）** | 与 Go `acp_options.go:77` 重复，且只认 `"agy"` 未认 `"antigravity"` |
| `internal/server/provider_session_prepare.go:40` | `rec.Provider != "agy" && rec.Provider != "antigravity"` | 有意设计（#254 迁移） | 通用 ACP 恢复时清空观测值，仅 Antigravity 保留旧选择 |
| `internal/agent/providers/codex_account_usage.go:37,95` | `id == "codex"` / `limitID != "codex"` | 有意设计（协议字段） | 归一化 Codex 原生配额桶默认 `limitId` |
| `internal/agent/providers/opencode_events.go:227,232` | `if provider == "" \|\| provider == "opencode"` | 有意设计（协议字段） | 解析 OpenCode `provider/model` 复合模型 ID |

### 3.2 协议分发（Protocol Dispatch）

| 位置 | 代码现象 | 分类 | 说明 |
| --- | --- | --- | --- |
| `internal/agent/providers/driver.go:853-915` | `switch spec.Protocol` 分发 7 种协议 + `default` ACP | 真实债务（可改为注册表） | `StartProviderSession` 集中硬编码工厂；`DisableTools`/`ToolPolicy` 门控写在 `driver.go:827-836` |
| `internal/agent/providers/driver.go:238-246` | `id == "omp"` / `id == "muse"` / `isAntigravity(id)` | 真实债务（注册表分裂） | `omp`/`muse`/`agy` 未进入 `BuiltinProviders`，造成 `ServedProviderIDs`/`IsKnownProvider` 不一致 |
| `internal/agent/providers/driver.go:644` | `if cmd == "" && spec.Protocol == "pi-rpc"` 读 `PI_COMMAND`/`PI_ACP_PI_COMMAND` | 真实债务（策略泄漏） | 协议专属 env 回退写在通用命令解析里 |
| `internal/agent/providers/native_archive.go:34-62` | `switch spec.Protocol`（`codex-rpc`、`opencode-http`） | 真实债务（分散分发） | 与 `capabilities.go:85` 的 `SupportsNativeArchive` 重复 |
| `internal/agent/providers/model_identity.go:20-35` | `spec.Protocol` 判定 `/` 拆分与默认 `modelProvider` | 真实债务（分散分发） | 与 `internal/server/agent_controls.go:80-83` 重复编码同一组协议与 `"openai"`/`"magpie"` 前缀 |
| `internal/agent/providers/configured_options.go:63-154,201-208` | `switch spec.Protocol` 校验与映射 options | 真实债务（跨协议集中） | 各协议校验规则未下沉到各自 driver `adapter` |
| `internal/server/provider_catalog.go:218-235,284-303` | 两处 `switch spec.Protocol` 分发探测 | 真实债务（绕过 driver） | `server` 层直接认识 6 种协议名 |
| `internal/server/ws_workspace.go:456-491` | `switch spec.Protocol` 分发会话列表 | 真实债务（绕过 driver） | 与 `session_provider.go:174` 的 `supportsSessionListing` 重复维护协议集合 |
| `internal/server/idle_runtime_cleanup.go:169-179,225` | `switch sess.(type)` + `providerProtocolHasRuntimeStopProbe` | 真实债务（绕过能力 `interface`） | 混用具体类型断言与静态协议列表，且第 175 行传 `nil, nil` 丢失配置 |
| `internal/agent/providers/effective_config.go:34,44,51` 与 `provider_resolution.go:33,70,91` 与 `profile_models.go:229-230,266` | 多处 `extends == "acp"` / `spec.Protocol == "acp"` | 有意设计 + 债务并存 | ACP 语义本身需要区分，但规则散落 3 个文件且单跳/多跳语义分裂 |
| `internal/cli/provider_acp.go:42,64` | `extends != "acp"`、`args[0] != "acp"` | 有意设计 | `byspace provider add acp` CLI 子命令校验 |

### 3.3 能力判断（Capability Determination）

| 位置 | 代码现象 | 分类 | 说明 |
| --- | --- | --- | --- |
| `internal/agent/providers/rewindcaps.go:18-40` | `RewindCapabilitiesFor(provider string)` `switch` 6 个字面量 | **真实债务** | 按 Provider ID 查表而非挂在 driver/protocol；derived alias 无法命中 |
| `internal/server/capability_snapshot.go:111-123` | `switch spec.Protocol` 二次映射回 `RewindCapabilitiesFor("pi"\|"claude"\|"codex"\|"omp"\|"mock")` | **真实债务 + 死分支缺陷** | 第 120 行 `case "mock":` 永远匹配不到 `"mock-native"`（`mock_provider.go:52`） |
| `internal/agent/providers/capabilities.go:63-86` | `capabilitiesForProtocol(protocol)` | 有意设计（静态基线） | 但未覆盖 `DisableTools`、`ToolPolicy`、`Rewind*`、`NeedsRestartOnModeChange` 等能力 |
| `internal/agent/providers/driver.go:53-59,124-131` | `HasDynamicModes`、`CatalogIsGlobal` | 有意设计 | 可并入统一的 driver descriptor |
| `internal/agent/providers/driver.go:602` | `entry["status"] == "error" && entry["provider"] == "claude"` | **真实债务（忽略派生）** | 派生 `extends: "claude"` 在 catalog 错误态丢失 fallback 模型 |
| `internal/agent/providers/driver.go:592` | `HasDynamicModes(spec) \|\| configStringField(cfg, "extends") == "acp"` | 有意设计 | 但与其他 `acp` 判定未统一 |
| `internal/server/agent_profile_launch.go:126` | `if provider == "copilot" \|\| provider == "cursor"` | **真实债务（与 `server.go:2123` 漂移）** | 扩展 `copilot`/`cursor` 的别名丢失动态 features 校验；`server.go:2123` 已改为 `spec.Protocol == "acp"` |
| `internal/server/provider_catalog_cache.go:71` | `id != "claude" && entry["extends"] == "claude"` | **真实债务** | 未按 `spec.Protocol == "claude-stream"` 判定；且第 66 行未排除 `claude` 被 `extends: "acp"` 覆盖的情况 |
| `internal/agent/providers/claudemodels.go:441-442,464,474` | `isClaude := ...` 与 `isCodex := ...` 混在 `claudemodels.go` | **真实债务（`locality` 错位）** | `Codex` 的 `serviceTiers` feature 构造逻辑寄生于 `claudemodels.go` |
| `internal/agent/providers/availability.go:18,32-41,56,60` | 按 `family` 与 `protocol` 剥离 `--mode`/`--acp`/`acp` | 有意设计（CLI 探测协议） | 但与 `internal/providerinstallation/service.go:275-280`、`provider_installation.go:54-59` 重复 |
| `internal/agent/providers/diagnostic.go:25,39,80,83` | `id == "pi"`、`id == "claude"`、`isAntigravity(id)`、`opencode-http` | 真实债务（策略分散） | `providerConfigRows` 硬编码 `~/.pi/agent/auth.json` 与 `~/.claude/settings.json` |
| `internal/agent/providers/usage_sources.go:34-36,49-50,75,95` | `AccountUsageFamily` 与 `agy`/`antigravity` 映射 | 真实债务（ID 特殊化） | 用量来源归属散落在 `usage_sources.go`、`account_usage.go:327,354,429,444`、`provider_usage.go:135,227`、`external_usage.go:19-26` |

### 3.4 产品差异与预设适配器（Product Differences / Quirks）

| 位置 | 代码现象 | 分类 | 说明 |
| --- | --- | --- | --- |
| `internal/agent/providers/acp.go`（32 处） | `copilot`(10)、`hermes`(9)、`mistral-vibe`(5)、`goose`(2)、`cursor`(2)、`agy`/`antigravity`(2)、`fx`(1)、`opencode`(1) | 真实债务（单文件过胖） | 行为本身属 PR #348 协议对齐事实，但全部直接 `if s.provider == ...` 散落在 2,583 行 `acp.go` 中；派生别名无法继承 |
| `internal/agent/providers/acp_catalog.go`（15 处） | `copilot`(4)、`kimi`(3)、`cursor`(2)、`hoplite`(1)、`hermes`(1)、`mistral-vibe`(1)、`goose`(1)、`isAntigravity`(1) | 真实债务（同上） | 可收敛至 ACP preset hook table |
| `internal/agent/providers/acp_{copilot,fx,goose,hermes,hoplite,vibe}.go` + `agy_subagents.go` + `acp_thinking.go` | 各文件入口守卫 `s.provider == ...`（共 10 处） | 有意设计（PR #348） | 协议怪癖实现独立成文件，但入口仍靠字符串判断而非注册 `adapter` |
| `internal/agent/providers/driver.go:255` | `case "fx", "hermes", "hoplite", "mistral-vibe": modes = []ModeDefinition{}` | 真实债务（硬编码清单） | 新增动态 ACP 预设时必须改 `driver.go` |
| `internal/providerinstallation/{check,operation,policy,service}.go`（19 处） | `claude`、`codex`、`pi`、`opencode`、`copilot`、`omp`、`agy`、`hoplite`、`muse` 安装/升级/版本探测策略 | 有意设计（集中策略表） | 集中在独立包内，但 `server/provider_installation.go:36,44,46,54,57` 又重复剥离 `copilot --acp` 和 `opencode acp` |
| `internal/server/server.go:3253`、`chief_bridge.go:1291`、`web/src/composer/draft/workspace-tab.tsx:340`、`web/src/protocol/messages.ts:371`、`web/src/settings/chief-routing-section.tsx:35` | 5 处硬编码 Chief 仅允许 `"pi"` / `"opencode"` | **真实债务（与 `chief_bridge.go:429` 矛盾）** | `chief_bridge.go:429-434` 已按 `spec.Protocol == "pi-rpc" \|\| spec.Protocol == "opencode-http"` 允许派生别名，但上述 3 个运行时入口按字面量拒绝或隐藏 |
| `internal/server/chief_bridge.go:1796-1799` | `if rec.Provider != "pi" { rec.Provider = "pi"; ... }` | 有意设计（Archiver 约束） | 注释称"仅 Pi 能强制禁工具"；但未走 `pi-rpc` 能力判断 |
| `internal/server/workspace_auto_name.go:68,95,126` | 3 处 `if providerID == "pi"` 直构 `naming.PiGenerator` | 真实债务（旁路 `driver`） | 绕开 `StartProviderSession` 重复写 3 份分支 |
| `internal/server/provider_catalog_probes.go:86` | `if id == "goose"`（位于 `!providerCatalogIsGlobal` 提前返回之后） | **真实债务（疑似死代码）** | `goose` 默认为 `acp`（非 global），仅在被覆盖为 `claude-stream`/`codex-rpc`/`msp` 时才可能执行 |
| `internal/server/ws_agent.go:1505` | `if file := pi.LocateSubagentSessionFile(sub, s.piSessionDir); sub.Provider == "pi" && file != ""` | **真实债务（短路顺序错）** | 先执行磁盘查找再判断 `sub.Provider == "pi"`，且未判 `pi-rpc` |
| `internal/server/server.go:4252-4255` | `if spec.Protocol != "pi-rpc" { return nil }`（`chiefDreamToolPolicy`） | 有意设计（fail-closed） | 按协议而非 ID 判断，较 `chief_bridge.go:1796` 干净 |
| `internal/agent/providers/codex_instance.go:23` | `cfg.Provider == "codex" \|\| cfg.ProviderConfig["extends"] != "codex"` | 真实债务 | 多跳派生（`my-b -> my-a -> codex`）仅依赖 `EffectiveProviderConfigs` 扁平化 |
| `web/src/agent-stream/question-form-card.tsx:165` | `permission.request.provider !== "opencode"` | 真实债务（UI 泄漏） | 应由 daemon 下发表单 dismiss 语义标志 |
| `web/src/provider-settings/installation/section.tsx:178` | `provider === "opencode"` 切换重启提示文案 | 真实债务（UI 泄漏） | 应由 `installation` 响应字段声明重启范围（派生别名亦需生效） |
| `web/src/types/stream.ts:1404,1409,1430` | `event.provider === "claude"` 过滤 `exitplanmode`/`todowrite`/`taskcreate`/`taskupdate`/`tasklist` | 真实债务（协议泄漏至客户端 reducer） | 应由 Claude `adapter` 在服务端统一归一化，派生 `claude` 别名目前无法命中此过滤 |

### 3.5 测试专用（Test-only）

| 位置 | 代码现象 | 分类 | 说明 |
| --- | --- | --- | --- |
| `internal/server/workspace_auto_name.go:191` | `if providerID == "mock" && strings.TrimSpace(model) == ""` | 测试专用泄漏进生产路径 | 为 E2E 兜底模型名 `"e2e-fast-stream"` |
| `internal/agent/providers/mock_session.go:1139` | `if shape == "codex"` | 测试专用（有意） | `mock` 内部重放不同事件形态 |
| `internal/agent/providers/driver.go:898`、`capabilities.go:78` | `case "mock-native":` | 测试专用（有意） | 仅开发构建注册 |

---

## 4. 核心问题 2：空值默认回退 `"pi"` 穷举

| # | 位置 | 表达式 / 行为 | 影响维度 | 分类 |
| ---: | --- | --- | --- | --- |
| 1 | `internal/server/ws_workspace.go:1452-1457` | `func providerOrDefault(provider string) string` → `""` 返回 `"pi"` | 正确性 / 维护 | 有意兼容（分散入口） |
| 2 | `internal/server/ws_workspace.go:550` | `handleImportAgent` 调用 `providerOrDefault(req.Provider)` | 正确性 | 债务：导入缺少 provider 时静默当作 `"pi"` |
| 3 | `internal/server/server.go:4265` | `startOrGetPiAgent` 调用 `providerOrDefault(rec.Provider)` | 维护 | 有意兼容 |
| 4 | `internal/server/agent_profile_launch.go:71` | `provider := firstNonEmptyTrimmed(cfg.Provider, "pi")` | 正确性 / 维护 | 债务：与 `providerOrDefault` 重复 |
| 5 | `internal/agent/providers/driver.go:224-225` | `GetProviderSpec`：`if id == "" { id = "pi" }` | 维护 | 核心回退源 |
| 6 | `internal/agent/providers/driver.go:1084` | `IsKnownProvider`：`if strings.TrimSpace(id) == "" { return true }` | 正确性 | 有意兼容（旧记录） |
| 7 | `internal/agent/providers/provider_resolution.go:14-15` | `ResolveConfiguredProviderSpec`：`if id == "" { id = "pi" }` | 维护 | 重复回退 |
| 8 | `internal/agent/providers/diagnostic.go:21-22` | `BuildProviderDiagnostic`：`if id == "" { id = "pi" }` | 维护 | 重复回退 |
| 9 | `internal/server/provider_policy.go:15` | `providerIsPiBacked`：`if provider == "" { return true }` | 维护 | 重复回退 |
| 10 | `internal/server/server.go:2041,2066,2109` | `list_provider_{models,modes,features}_request` 空串置 `"pi"` | 正确性 / 维护 | 重复回退 |
| 11 | `internal/server/server.go:3250-3251` | 创建 agent 空串置 `"pi"` | 正确性 / 维护 | 重复回退 |
| 12 | `internal/server/server.go:5142-5143` | 持久化 `AgentPersistenceHandle` 空串置 `"pi"` | 正确性 / 维护 | 重复回退 |
| 13 | `internal/server/ws_git_system.go:1576` | `provider_diagnostic_request` 空串置 `"pi"` | 维护 | 重复回退 |
| 14 | `internal/chief/config.go:88-92` | `chief.NormalizeProvider` 空串返回 `"pi"` | 维护 | 域内默认值（Chief） |
| 15 | `internal/server/chief_bridge.go:433` | `resolveChiefProvider` 非 `pi-rpc`/`opencode-http` 静默降级为 `"pi"` | **正确性 / 安全** | 债务：违背 `docs/coding-standards.md`“Fail explicitly” |
| 16 | `internal/cli/commands_parity.go:711,725` | CLI `provider models` / `provider diagnostic` 默认 `"pi"` | 维护 | 用户缺省参数 |
| 17 | `web/src/protocol/messages.ts:450` | `ChiefConfigSchema`：`provider: ChiefProviderSchema.default("pi")` | 维护 | Schema 默认值 |
| 18 | `web/src/settings/chief-routing-section.tsx:36` | `DEFAULT_CHIEF_PROVIDER = "pi"` | 维护 | UI 默认值 |
| 19 | **异常值**：`web/src/panels/agent-panel.tsx:371` | `provider: agent?.provider ?? "codex"` | **正确性** | **唯一回退 `"codex"` 而非 `"pi"` 的 UI 点**，图标可能闪烁错位 |

### 附：`s.piCommand` 覆盖门控的 4 种不一致写法

同一语义分散在 8 处，判定条件互不一致：

1. `(id == "pi" || id == "") && Protocol == "pi-rpc"`：`capability_snapshot.go:23`、`provider_session_prepare.go:53`
2. `id == "pi" && Protocol == "pi-rpc"`：`provider_catalog.go:204`、`provider_catalog_cache.go:95`（漏空串）
3. `id == "pi" && extends != "acp"`：`provider_installation.go:36`、`diagnostic.go:25`（未判实际协议）
4. `id == "pi"`：`provider_catalog.go:286`、`ws_agent.go:654`（即使 `pi` 被 `extends: "acp"` 覆盖仍误注入 `s.piCommand`！）

---

## 5. 分级证据清单（关键缺陷与结构性债务汇总）

影响维度取值：`正确性` / `安全` / `性能` / `维护`；分类取值：`真实债务` vs `有意设计/ADR 约束`。

| 级别 | ID | `file:line` | 复现命令 | 现象 | 影响维度 | 分类 | 建议目标 `seam` | 迁移风险 / 规模 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| **P1** | F-01 | `internal/server/capability_snapshot.go:120`；`internal/agent/providers/mock_provider.go:52` | `git grep -n '"mock-native"\|case "mock":' -- internal/ ':(exclude)*_test.go'` | `capability_snapshot.go` `case "mock":` 永不命中 `"mock-native"`，未加载 `mock` 会话丢失 `RewindConversation: true` | 正确性 | 真实债务 | 协议能力描述符（Layer 3 Capability） | 低 / 极小（1 行 + 测试） |
| **P1** | F-02 | `web/src/protocol/provider-config.ts:34,41`；`docs/custom-providers.md:19-20` | `git grep -n 'validExtendsValues' -- web/src/protocol/` | 前端 Zod schema 拒绝 `omp`、`muse`、`agy`、`antigravity` 及链式派生 ID，与 Go 与文档矛盾 | 正确性 / 维护 | 真实债务 | Provider 配置解析与 Schema 单源化（Layer 2） | 中 / 小（同步 schema + 测试） |
| **P1** | F-03 | `web/src/protocol/provider-manifest.ts:146,153,164`；`internal/agent/providers/driver.go:154,177,199` | 对比两文件 `BuiltinProviders` 与 `AGENT_PROVIDER_DEFINITIONS` | `claude`/`codex` 的 `defaultModeId`（`auto`/`auto-review` vs `default`/`auto`）与 `opencode` 静态 `modes` 双端漂移 | 正确性 / 维护 | 真实债务 | Capability / Manifest 单源化（Layer 3） | 中 / 中（需校验前端默认选择测试） |
| **P1** | F-04 | `internal/server/idle_runtime_cleanup.go:175` | `git grep -n 'ResolveConfiguredProviderSpec' -- internal/server/` | 传 `(rec.Provider, nil, nil)` 丢弃 `extends` 配置，派生 provider 无法命中正确的 stop probe | 正确性 / 安全 | 真实债务 | 通过统一 `ProviderResolver` 与 `RuntimeStopProber` `interface`（Layer 2+3） | 中 / 小 |
| **P1** | F-05 | `internal/server/server.go:3253`、`chief_bridge.go:1291`、`workspace-tab.tsx:340` vs `chief_bridge.go:429-434` | `git grep -n 'opencode' -- internal/server/chief_bridge.go internal/server/server.go web/src/composer/draft/workspace-tab.tsx` | `chief_bridge.go:429` 按协议放行 `pi-rpc`/`opencode-http` 派生别名，其余三处按字面量拒绝或隐藏；`:433` 静默回退 `"pi"` | 正确性 / 维护 | 真实债务 | 协议能力字段（如 `supportsChief`）替代 ID 清单（Layer 3） | 中 / 小 |
| **P2** | F-06 | `internal/agent/providers/driver.go:238-246,1076-1097`；`internal/store/config_validation.go:530` | `git grep -n 'BuiltinProviders\|builtinProviderIDs' -- internal/` | 4 处各自维护“已知 Provider”集合（4 个 built-in vs 8 个 spec vs `ServedProviderIDs` vs `IsKnownProvider`） | 正确性 / 维护 | 真实债务 | 单一 `Registry`（Layer 1+2） | 中 / 中 |
| **P2** | F-07 | `internal/agent/providers/profile_models.go:226`；`provider_resolution.go:12`；`effective_config.go:8,44` | `git grep -n 'ResolveProviderSpecWithConfig\|ResolveConfiguredProviderSpec' -- '*.go' ':(exclude)*_test.go'` | 单跳与多跳解析两套 `interface` 并存，靠 `EffectiveProviderConfigs` 原地改写克隆 map 的 `extends` 桥接 | 维护 / 正确性 | 真实债务 | 收敛为唯一 `ResolveProvider(id, cfgMap)` `seam`（Layer 2） | 高 / 大 |
| **P2** | F-08 | `internal/agent/providers/acp.go`（32 处）；`acp_catalog.go`（15 处）；`driver.go:255` | 见规则 A 扫描输出 | ACP 预设怪癖以 `if s.provider == ...` 散落在 2,583 行 monolith 中，别名无法继承且增删预设需改多处 | 维护 | 真实债务 | ACP Preset `Adapter` 表（Layer 1 内部 `seam`） | 高 / 大 |
| **P2** | F-09 | `internal/server/agent_profile_launch.go:126`；`driver.go:602`；`provider_catalog_cache.go:71`；`ws_agent.go:654` | `git grep -n 'provider == "copilot"\|entry\["provider"\] == "claude"\|provider == "pi"' -- internal/` | 派生别名丢失 `copilot`/`cursor` 动态 features、`claude` 错误态 fallback catalog、`piCommand` 判定不一致 | 正确性 / 维护 | 真实债务 | 统一通过解析后的 `DriverSpec` 与 `Capability` 查询（Layer 1+3） | 中 / 小 |
| **P2** | F-10 | `internal/agent/providers/driver.go:1-1102` | `(Get-Content internal/agent/providers/driver.go).Count` | 单个浅包装/大杂烩文件混装 6 种职责（注册表、Legacy `""->"pi"`、快照 JSON、命令解析、会话工厂、4 家 image 编码） | 维护 | 真实债务 | 按四层 `seam` 拆分为深 `module` | 高 / 大 |
| **P2** | F-11 | `internal/server/ws_agent.go:1505` | `git grep -n 'LocateSubagentSessionFile' -- internal/server/` | 先查磁盘再判 `sub.Provider == "pi"`，且未判 `pi-rpc` | 性能 / 维护 | 真实债务 | 子会话时间线走 `ManagedSession` `interface`（Layer 1） | 低 / 极小 |
| **P2** | F-12 | `internal/server/workspace_auto_name.go:68,95,126,191` | `git grep -n 'providerID == ' -- internal/server/workspace_auto_name.go` | 3 处 `if providerID == "pi"` 旁路会话工厂，1 处生产代码硬编码 `mock` 默认模型 | 维护 | 真实债务 | 统一元数据生成 `adapter` | 低 / 小 |
| **P2** | F-13 | `web/src/types/stream.ts:1404,1409,1430`；`question-form-card.tsx:165`；`installation/section.tsx:178` | 规则 A TS 扫描 | 协议特判（Claude 工具过滤、OpenCode dismiss 与重启文案）泄漏到客户端，派生别名失效 | 正确性 / 维护 | 真实债务 | 服务端归一化 + 能力标志下发（Layer 1+3） | 中 / 中 |
| **P2** | F-14 | `internal/server/provider_catalog_probes.go:86` | `git grep -n '"goose"' -- internal/server/provider_catalog_probes.go` | `if id == "goose"` 位于 `!providerCatalogIsGlobal` 返回之后，默认 ACP 路径不可达 | 维护 | 真实债务 | 全局缓存键由 driver hook 提供，移除死分支 | 低 / 极小 |
| **P3** | F-15 | `internal/server/server.go:99,4264`（23 文件 / 100 处 `managedPi`） | `git grep -c 'managedPi' -- 'internal/server/*.go' ':(exclude)*_test.go'` | 通用多 Provider 运行时结构体与启动函数仍名 `managedPi` / `startOrGetPiAgent` | 维护 | 真实债务 | 重命名为 `managedAgent` / `startOrGetAgent`（纯改名） | 低 / 中 |
| **P3** | F-16 | `web/src/panels/agent-panel.tsx:371` | `git grep -n '?? "codex"' -- web/src/` | 唯一缺省回退 `"codex"` 而非 `"pi"` 的 UI 位置 | 正确性 | 真实债务 | 使用显式 `null`/泛型图标 fallback | 低 / 极小 |
| **P3** | F-17 | `internal/agent/providers/claudemodels.go:441-474` | `git grep -n 'isCodex' -- internal/agent/providers/claudemodels.go` | Codex `serviceTiers` feature 构造寄生在 `claudemodels.go` | 维护 | 真实债务 | 迁至 `codexfeatures.go` / driver | 低 / 小 |
| — | D-01 | `internal/server/provider_switch*.go` | 见度量表命令 | 跨 Provider 切换状态机与不确定 handoff 恢复零名称分支 | 正确性 / 安全 | 有意设计/ADR 约束（PR #348） | 保持现状 | 不迁移 |
| — | D-02 | `internal/agent/providers/external_usage.go`、`provider_usage.go` | `git grep -n 'minimax\|openrouter-host' -- internal/` | 独立凭据文件、无 redirect/fallback、fail-closed 外部用量读取 | 安全 | 有意设计/ADR 约束（PR #348） | 保持契约，仅整理注册表 | 不改变行为 |
| — | D-03 | `internal/agent/providers/acp_{copilot,fx,goose,hermes,hoplite,vibe}.go` 协议行为 | 各文件头部注释 | 各自上游 CLI 的协议怪癖语义（如 Hermes full-access、Hoplite 按 workspace 发现） | 正确性 | 有意设计（PR #348） | 仅把分派点收拢为 preset `adapter`，不动语义 | 高 / 仅重构外壳 |
| — | D-04 | `internal/server/provider_session_prepare.go:40`、`acp_options.go:77` | `git grep -n 'agy' -- internal/server/provider_session_prepare.go` | Antigravity `#254` 历史模型/选择迁移规则 | 正确性 | 有意设计（#254 / PR #348） | 集中至 Layer 4 Legacy 归一化 `module` | 低 / 小 |
| — | D-05 | `internal/server/server.go:4252`（`chiefDreamToolPolicy`） | `read_file internal/server/server.go` | Dream 仅在 `pi-rpc` 下挂工具白名单，其余 fail-closed | 安全 | 有意设计 | 后续由 `Capability.SupportsToolPolicy` 表达 | 低 / 小 |

---

## 6. 四层 `seam` 泄漏审计（现状 vs 目标映射）

按 `codebase-design` 词汇审视各 `module` 的 `interface`、`depth`、`seam`、`adapter`、`leverage` 与 `locality`：

| 四层目标 `seam` | 职责 | 现状泄漏与过浅/过胖 `module` | 目标深 `module` 与 `interface` |
| --- | --- | --- | --- |
| **Layer 1：Protocol Driver（执行与协议适配）** | 按 `protocol` 封装启动、取消、重放、历史、归档、探测、工具策略、图片编码、子会话时间线、ACP preset 怪癖 | `driver.go`（1,102 行）混装全部工厂与编码器；`acp.go`（2,583 行）内 32 处直接判 `s.provider`；`server` 层（`provider_catalog.go`、`ws_workspace.go`、`workspace_auto_name.go`、`native_archive.go`）直接 `switch spec.Protocol` 或旁路直构 `naming.PiGenerator` | 按 `protocol` 注册 `DriverAdapter`（含 ACP 内部 preset `adapter` 表），对外暴露小 `interface`：`Launch` / `ProbeCatalog` / `ListHistory` / `ArchiveNative` / `ValidateOptions` / `ResolveModelIdentity` / `EncodeImages` / `Capabilities` |
| **Layer 2：Provider 配置与 `extends` 解析链** | 唯一处理配置校验、多跳 `extends` 继承、环境变量合并、`options`/`params` 合并、启动 argv 解析、`command` 覆盖（含 `piCommand`） | `ResolveProviderSpecWithConfig`（单跳）与 `ResolveConfiguredProviderSpec`（多跳）双轨并存；`EffectiveProviderConfigs` 改写 `effective["extends"]` 打补丁；`idle_runtime_cleanup.go:175` 传 `nil, nil`；`config_validation.go:530` 与 `web/src/protocol/provider-config.ts:41` 各写一份白名单；`s.piCommand` 有 4 种门控 | 唯一不可变 `ResolvedProvider` 解析 `seam`，禁止任何下游直接调用 `GetProviderSpec` 或自读 `entry["extends"]`；配置 schema 与 `ServedProviderIDs` 同源校验 |
| **Layer 3：Capability 能力模型（统一静态+观测快照）** | 以单一强类型对象声明并观测运行时能力：`Rewind*`、`ToolPolicy`/`DisableTools`、`DynamicModes`、`CatalogScope`（global vs workspace）、`ChiefEligible`、`UpdateRestartScope`、`QuestionDismissBehavior`、`NativeArchive`、`AccountUsageFamily` | 能力散落于 `sdk.AgentCapabilities`（15 字段，ACP 与默认各填一套）、`RewindCapabilitiesFor(providerID)`、`capability_snapshot.go:111` 二次 `switch`（含 `mock` bug）、`HasDynamicModes`、`CatalogIsGlobal`、`supportsSessionListing`、`providerProtocolHasRuntimeStopProbe`、`provider_manifest.ts`（双端漂移）、`types/stream.ts` 与 `question-form-card.tsx`（客户端特判） | 统一 `ProviderCapabilities` / `SessionCapabilitySnapshot`（注意与 `docs/glossary.md` 术语裁决协调），作为前后端、Chief、Idle cleanup、Launch validation 的唯一能力事实源（消除 10+ 处重复分支，提升 `leverage` 与 `locality`） |
| **Layer 4：Legacy 归一化（兼容性隔离）** | 收拢所有历史记录与迁移规则：`"" -> "pi"`、旧 `fast_mode -> service_tier`、旧 `model_provider`/`providerID -> modelProvider`、Antigravity `#254` `-high` 后缀、历史 `params -> options` | `"" -> "pi"` 散落 14+ 处；`normalizeNativeOptions` 嵌在 `configured_options.go`；Antigravity 迁移同时存在于 Go `acp_options.go:77`、`provider_session_prepare.go:40` 与 TS `model-catalog.ts:32` | 在入口 `seam`（持久化加载、RPC 入站、配置读取）单次完成归一化，内部类型不再接受空 Provider ID 或旧别名字段（提高置信度与 `locality`） |

**浅包装 / 高泄漏点点名**：
- `internal/server/provider_policy.go`（31 行）仅包装 `providerIsPiBacked` 与 `resolveConfiguredProvider`，几乎是 pass-through，可通过删除测试并入统一 Layer 2 解析器。
- `internal/server/provider_modes.go:220` 与 `server.go:5308` 重复回退读取 `spec.Modes`，未统一收敛至单一 mode 查询 `interface`。
- `internal/agent/providers/driver.go` 对 `omp`/`muse`/`agy` 的分派不在 `BuiltinProviders` 内，打破 `ServedProviderIDs`/`IsKnownProvider` 的不变量。

---

## 7. 术语碰撞清点（对照 `docs/glossary.md`）

| 术语 | `docs/glossary.md` 权威定义 | 代码中的具体碰撞位置 | 冲突性质与风险 |
| --- | --- | --- | --- |
| **`Capability`** | `docs/glossary.md:57`：专指 **MCP Hub** 的可开关功能域（Vision / Image / Web search）。禁用 `"Module"`。 | 1. `internal/mcphub/config/config.go:32,41`、`internal/mcphub/settings.go:13,62,70`、`web/src/protocol/mcp-hub/rpc-schemas.ts:7`、`web/src/mcp-hub/form-model.ts:36`（MCP Hub 开关）<br>2. `internal/agent/sdk/capabilities.go:27,36`、`internal/agent/providers/capabilities.go:7,51`、`internal/server/capability_snapshot.go`、`web/src/runtime/replica-cache/index.ts:160`（`AgentCapabilities` / `CapabilitySnapshot`）<br>3. `internal/agent/providers/acp.go:249,417,466`、`acp_history.go:56`（ACP 协议 `clientCapabilities`）<br>4. `web/src/protocol/messages.ts:7612`（`HelloCapabilitiesSchema` 握手特性）、`web/src/git/app-forge-module.ts:67`（`MergeCapability`）、`web/src/subagents/use-archive-finished.ts:21`（`ArchiveFinishedSubagentsCapability`） | **四义混用**。讨论“Provider 统一能力模型”时裸说 `Capability` 极易与 MCP Hub 的 `Capability`（Vision/Image/Web search）混淆，决策票 `#363` 必须定名（例如区分 `HubCapability` vs `AgentFeatures`/`DriverSupport`/`ProviderContract`）。 |
| **`Provider`** | `docs/glossary.md:59`：专指 Agent 后端（Claude Code、Codex、OpenCode、Pi、ACP）；第 58 行明令 **Vendor** 禁称 `"Provider"`；第 22 行另定义了 **`Tunnel provider`**。 | 1. Agent 后端：`web/src/protocol/messages.ts:198`、`internal/agent/providers/`<br>2. 隧道提供方：`internal/server/builtin_tunnel_providers.go:24-32`、`internal/server/mcp_server_config.go:26`、`web/src/tunnels/provider-picker.tsx`、`web/src/mcp-server/model.ts:8,23,44`（`TunnelProviderInfo` / `tunnelProviderId`）<br>3. 模型上游提供方：`internal/agent/providers/model_identity.go:12`、`configured_options.go:47-55`（`modelProvider` / `model_provider` / `providerID`）、`acp_goose.go:13,59`（Goose 内部 `providerId`） | **三义混用**。尤其是 `modelProvider` / `providerID` 在同一 `LaunchConfig` 中与 BySpace `Provider` 并列，容易误用。 |
| **`Profile`** | `docs/glossary.md:46`：内部指 `HostProfile`（永不暴露给用户），并警告必须限定另外两义：**`Agent profile`**（第 47 行，启动参数包）与 `custom-providers.md` 的 provider 别名；UI 禁裸用 `"profile"`。 | 1. Host 连接配置：`web/src/types/host-connection.ts:35` 及 145 行 `HostProfile` 引用<br>2. Agent 启动预设包：`internal/server/server.go:3104`、`agent_profile_launch.go`、`store/config_validation.go:167`、`web/src/agent-profiles/`（85 行 `AgentProfile` 引用）<br>3. Provider 自定义配置别名：`internal/agent/providers/profile_models.go:12`、`web/src/protocol/provider-config.ts:3,10,87`（`ProviderProfileModelSchema` / `ProviderProfileModel`）、`web/src/provider-selection/model-browser-view.ts:264-332`（变量名 `providerProfiles` 实际却装着 `AgentProfile` 行！）、`docs/custom-providers.md:190`（`Multiple profiles`） | **代码命名反向污染**。`model-browser-view.ts:264` 用 `providerProfiles` 指代 `AgentProfile`，而 `provider-config.ts:10` 用 `ProviderProfileModel` 指代 `ProviderOverride` 的模型条目，同一词在两处含义不同。 |
| **`Session`** | `docs/glossary.md:45`：两义：(a) 到 daemon 的连接（`frameSink`）；(b) `Agent session`（UI/概念单元）；并提醒不要与 Provider 原生会话日志混淆。另第 25 行有 `Session scope`。 | 1. Daemon 连接：`internal/server/server.go:132`（`frameSink`）、`internal/server/session_scope.go`、`web/src/app/global-listeners.tsx:138`（`HostSession`）<br>2. BySpace `Agent session`：`internal/server/session_provider.go`（名含 `session`，实际是 Provider 校验与历史目录查找！）、`web/src/stores/session-store.ts`<br>3. Provider 原生会话：`internal/agent/providers/driver.go:18`（`ManagedSession`）、`acp_history.go`、`native_archive.go`（`ArchiveNativeSession`） | **三义叠加命名错位**。`session_provider.go` 既不管理 WS `Session` 也不管理运行时 `ManagedSession`，实际职责是 `provider_history_config` + `provider_lookup`。 |

---

## 8. PR #348 已锁定 / 有意设计 vs 结构性债务区分

PR #348（`Align Provider layer with pinned Paseo parity baseline`，795 文件变更）刚完成行为对齐。后续 `#363` 与重构票应避免重复改动已锁定的行为契约：

- **不要重复对齐 / 应保持的行为契约**：
  1. `internal/server/provider_switch*.go` 的跨 Provider 切换状态机、上下文移交确认与 fail-closed `errHandoffUncertain`（已零硬编码名称分支）。
  2. `internal/agent/providers/external_usage.go` 与 `internal/server/provider_usage.go` 的独立密钥文件校验、禁止 redirect/fallback 与无账号身份不合并原则。
  3. `docs/providers.md` 记录的各家原生协议怪癖语义（Claude task/sidecar、Codex `serviceTier`/collaboration mode、OpenCode v1/v2 共享与独立 helper、ACP elicitation/URL mode、OMP `cancelAsyncJob` 私有 mailbox、Pi 只读 background terminal）。
  4. Antigravity `#254` 的历史模型 ID 与恢复保留语义（`acp_options.go:77`、`provider_session_prepare.go:40`）。
  5. Chief `Dream` 工具白名单与 `Archiver` 无工具策略的 fail-closed 安全约束。
- **真正需要 `#363` 决策并推动重构的结构性债务**：
  1. F-01（`mock-native` 死分支 bug）、F-02（前端 `validExtendsValues` 漂移）、F-03（`provider-manifest.ts` vs `driver.go` 默认模式漂移）、F-04（`idle_runtime_cleanup.go:175` 丢配置）、F-05（Chief 三处字面量门控与 `:429` 矛盾）。
  2. 四层 `seam` 拆分（尤其 `driver.go`、`acp.go`、单跳/多跳 `extends` 统一、`"" -> "pi"` 单点收敛、`s.piCommand` 门控统一）。
  3. 术语定名与旧命名（`managedPi`、`providerProfiles`、`session_provider.go`）渐进清理。

---

## 9. 平台与证据局限说明

- **纯静态只读审计**：未启动任何 BySpace daemon（严格未触碰 `6777` 与 `~/.byspace`），未执行 `npm run audit`、Go/Vitest/E2E 测试或外部 CLI 探测；因此未对真实 Claude/Codex/OpenCode/Pi/ACP 进程运行时行为做复验。
- **扫描盲区**：规则 A 仅匹配字面量相等/不等/`case` 分支，不包含动态构造的 `map[string]...` 索引查询（如 `policy.go`、`usage_sources.go` 数组）、函数参数透传 Provider ID、或跨行字符串拼接表达式；实际硬编码耦合同比 189 处略高。
- **平台环境**：执行环境为 Windows PowerShell 5.1，使用只读 Node.js 脚本读取 `git ls-files` 结果规避了 PowerShell 双引号传参剥离问题；所有引用行号均直接对应基线 `79f4bda8bf5e68e42ef0f3e2775203b0b9625636`。
- **文档现状提示**：`docs/adr/` 中当前已同时存在两份 `0004-*` 文件（`0004-chief-context-region-in-agents-md.md` 与 `0004-mcp-hub-over-stdio.md`），最新编号为 `0010-parity-completion-boundaries.md`。拟新立的 Provider 架构 ADR 建议先核对是否采用 `0011`（不回改历史 `0004` 文件名）。

---

## 10. 交接给下游决策票 `#363` 的开放决策问题

1. **能力模型定名与范围**：对照 `docs/glossary.md:57`（`Capability` 专指 MCP Hub 开关），Provider/Agent 侧统一能力对象应定名为什么（如 `AgentCapabilities` 保留 vs `DriverCapabilities` / `ProviderContract`）？是否将 `Rewind*`、`ToolPolicy`/`DisableTools`、`CatalogScope`、`ChiefEligible`、`UpdateRestartScope`、`QuestionDismissBehavior` 一并纳入该单一对象？
2. **前后端 Manifest 单源化方式**：`web/src/protocol/provider-manifest.ts` 的 `defaultModeId` 与静态 `modes` 应以 Go `driver.go` 为唯一源生成/下发，还是保留纯视觉元数据（icon/colorTier）表并移除行为默认值？`claude`（`auto` vs `default`）与 `codex`（`auto-review` vs `auto`）哪一侧为产品预期默认值？
3. **空 Provider ID 策略**：`"" -> "pi"` 历史兼容窗口是否继续保留？若保留，是否仅允许在 Layer 4 持久化反序列化入口归一化一次，并让内部 `interface` 与新 RPC 一律拒绝空 Provider ID（fail explicitly）？`chief_bridge.go:433` 对不支持的 Chief provider 是改为报错拒绝还是继续降级为 `"pi"`？
4. **Opt-in 原生 Provider 的一等公民地位**：`omp`、`muse`、`agy`/`antigravity` 是否进入统一的 `Registry`（区分 `enabledByDefault` 而非拆出 `BuiltinProviders` 之外），并同步修复 `web/src/protocol/provider-config.ts:41` 的 `validExtendsValues` 与链式 `extends` 校验？
5. **ACP Preset 扩展架构**：是否将 `acp.go` 中 32 处与 `acp_catalog.go` 中 15 处 `if s.provider == ...` 收拢为按 `preset` 注册的内部 `adapter` table（并支持派生别名继承 base preset 怪癖）？
6. **术语消歧落地**：是否接受将 `Provider` 严格限定给 Agent 后端（同步评估 `TunnelProviderInfo`/`modelProvider` 是否加前缀或仅在 `glossary.md` 固化限定语），将 `model-browser-view.ts` 的 `providerProfiles` 改名为 `agentProfiles`，并将 `provider-config.ts` 的 `ProviderProfileModel` 改为 `ProviderOverrideModel`？
7. **零大爆炸迁移顺序建议**：如何分阶段独立交付（例如：① P1 缺陷修复 F-01/F-02/F-04/F-05/F-11/F-14/F-16 → ② Layer 2 统一 `ResolvedProvider` 与 `piCommand` 收敛 → ③ Layer 3 统一能力对象并清理客户端特判 F-03/F-09/F-13 → ④ Layer 1 `DriverAdapter` 与 ACP preset table 拆分 F-08/F-10/F-12 → ⑤ 纯改名清理 `managedPi`/`session_provider.go`），确保每一步均可通过既有 Go/Vitest 契约测试而无大爆炸改写？
8. **ADR 编号确认**：确认新 ADR 采用 `docs/adr/0011-*.md`（保留历史两份 `0004-*` 不动）。
