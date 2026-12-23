# 协议单一真相源（SSOT）、字段对账盲区与持久化域审计报告

- **研究票**：[#359 盘点协议 SSOT、字段对账盲区与持久化边界](https://github.com/ByteTrue/byspace/issues/359)
- **下游决策票**：[#365 决策：协议单一真相源（SSOT）、校验生成与持久化边界](https://github.com/ByteTrue/byspace/issues/365)、[#367 决策：Web 传输与状态深模块深化、布局守卫与类型债清偿策略](https://github.com/ByteTrue/byspace/issues/367)
- **审计基线**：`79f4bda8bf5e68e42ef0f3e2775203b0b9625636`（PR #348 合入后的 `main`）
- **产出分支**：`research/protocol-store-audit`（只读研究分支，不开 PR，不合入 `main`）
- **词汇说明**：遵循 [docs/glossary.md](../glossary.md) 领域术语与 `codebase-design` 词汇（模块 / 接口 / 深度 / 缝 / 适配器 / 杠杆 / 局部性）。引用既有文档或 issue 标题时保留原文。

---

## 1. 执行摘要

基线 `79f4bda8b` 上的协议层与持久化层并非单纯「文件偏大」，而是存在**四类结构性缺口**：

1. **双真相源缺乏编译期连接，且守卫规则反过来锁定了巨石文件**：`web/src/protocol/messages.ts`（7,774 行，998 个顶层 `export`）承担 Zod 定义与 TS 类型真相源，Go 侧 `internal/server/`（174 个非测试 `.go` 文件）以 968 处 `json:"..."` tag 和 1,422 处 `map[string]any` 手写镜像。与此同时，`scripts/web-layout.test.mjs:342-358` 强制禁止在 `messages.ts` 之外新增 `*Schema` 导出，迫使 `protocolSchemaExports` 基线膨胀至 25 文件 / 99 项（含 gitignored 生成产物 `ws-outbound.aot.ts`）；`scripts/generate-validation-aot.mjs:22-72` 在构建时直接正则改写 `node_modules/zod-aot/dist/**`。
2. **启发式对账脚本存在大面积静默盲区与陈旧豁免**：
   - 出站脚本 `scripts/go-emit-parity.mjs` 对 `SessionOutboundMessageSchema` 的 228 个成员做不交划分后，仅 **108 / 228（47.4%）** 真正执行了顶层 + 嵌套字段校验；19 个（8.3%）完全未被 `parseSchemas` 解析，41 个非 `BINARY_ONLY` 成员（含 `checkout_diff_update` 共 42 个）因 `opaque` 跳过字段校验（其中 23 个仅是 `payload: SomeSchema` 引用），56 个成员（67 个嵌套槽位）降级为 `UNVERIFIED` 且不阻断退出码。
   - 入站脚本 `scripts/go-parity-audit.mjs` 完全跳过 `SessionInboundMessageSchema` 中 **26 / 212（12.3%）** 个成员（不参与 `auditInbound` 与 `auditRouting`）。
   - 脚本中 `advisory` 唯一的提醒项 `nameContext`（`internal/server/ws_agent.go:730`）实际是**真实类型不匹配**：TS 声明为 `z.string().optional()`（`web/src/protocol/messages.ts:3220`），Go 声明为 `map[string]any` 且 `_ = json.Unmarshal` 吞掉错误。
   - `DEFERRED_TYPES` 将已实现并线上发送的 `terminal_attention_required`（`internal/server/terminal_attention.go:36`）继续豁免为「未实现」。
3. **规范文档与代码存在多项可验证漂移**：
   - `docs/protocol-validation.md:38` 与 `docs/protocol-compatibility.md:18` 规定 WebSocket 消息 schema 禁止 `.transform()`/`.catch()`/`.preprocess()`，但 `web/src/protocol/` 非测试代码中存在 **10 处 `.transform()`、22 处 `.catch()`、2 处 `.preprocess()`、16 处 `z.union()`、16 处容器 `.default([]/{})`**，其中多处直接位于线上消息链（如 `PullRequestTimelineItemSchema`、`ServerInfoStatusPayloadSchema`）。
   - `docs/protocol-compatibility.md:27` 称 `server_info.features` 14 项为随宿主变化的运行时门控，但 `internal/server/ws_auth.go:674-689` 与 `internal/server/server.go:1117-1130` 中 **11 / 14 项硬编码为 `true`**。
   - `docs/rpc-namespacing.md:18` 禁止斜杠分隔，但 `schedule/*` 仍有 9 对 `schedule/<op>` / `schedule/<op>/response`；旧扁平 RPC 占入站 `_request`/`.request` 合计（188 个）的 **37.8%（71/188）**。
   - `docs/go-parity-audit.md:10` 称协议字段「几乎全是 `.optional()`」，实测非 `opaque` 出站顶层仅 **14.9%（74/497）** 可选，`messages.ts` 全部 `z.*` 字段行中仅 **24.8%（739/2,979）** 可选。
4. **持久化层存在真实可靠性与文档漂移缺陷（与「文件式 JSON、无迁移」的有意设计区分）**：
   - `internal/home/backup/backup.go:30-35`（生产定时任务 `internal/server/local_host_jobs.go:46` 已启动）的 `CoreFiles` 指向错误或不存在的根路径文件：`projects.json`（实际在 `projects/projects.json`）、`schedules.json`（实际为 `schedules/{id}.json`）、`heartbeats.json`（全仓不存在），仅 `config.json` 真正有效备份。
   - `docs/data-model.md:77-78,463-481` 与 `docs/architecture.md:148` 记载标签目录为 `projects/workspace-labels.json` 且具备 `workspace-labels.transaction.json` 事务提交与 `workspace_label_storage_uncertain` 冻结语义；Go 实际写入 `projects/labels.json`（`internal/store/store.go:1299,2105`），无事务日志，且 `saveLabelCatalogLocked` 吞掉序列化与原子写错误（`store.go:2130-2133`）。
   - `internal/store/store.go`（2,444 行）集中了 6 个持久化域，`SaveDaemonConfig`（吞错版本）仍有 6 个非测试调用点（含处理线上 `set_daemon_config_request` 的 `internal/server/ws_git_system.go:1674`），`EnsureWorkspaceForCwd` / `CreateWorkspaceForDirectory` 等跨文件操作缺乏单一锁事务保护，且 `stripBOM` 仅被 1 处调用（注释称「每个 JSON 读取」）。

---

## 2. 可复现量化度量表

所有命令均在仓库根目录（`79f4bda8bf5e68e42ef0f3e2775203b0b9625636`）只读执行。

| 指标 | 数值 | 复现命令 |
| --- | ---: | --- |
| `web/src/protocol/` 跟踪文件数 | 134（59 非测试 TS + 73 测试 TS + 2 Markdown README） | `git ls-files web/src/protocol` |
| `web/src/protocol/` 总行数（`split(/\r?\n/)`） | 25,365 | Node 遍历 `git ls-files web/src/protocol` |
| `web/src/protocol/messages.ts` 行数 / `^export ` / `Schema = ` | 7,774 行 / 998 / 680 | `git grep -n "^export " web/src/protocol/messages.ts`、`git grep -n "Schema = " web/src/protocol/messages.ts` |
| `web/src/protocol/` 目录内 `index.ts` barrel 文件 | 1（`web/src/protocol/binary-frames/index.ts`）；另有 `messages.ts:16` `export * from "./tunnels";` | `git ls-files web/src/protocol`、`git grep -n "export \*" web/src/protocol` |
| `web/src/protocol/` 相对导入缺 `.js` 扩展名 | 5 处（3 文件） | 本审计脚本检查 `^(import\|export) ... from "./..."`（`daemon-endpoints.ts:1`、`invite-links.ts:1-2`、`messages.ts:2,16`） |
| `web/src/protocol/` 循环依赖 SCC（含 `import type`） | 1 组 5 文件（`agent-types.ts`、`messages.ts`、`provider-manifest.ts`、`schedule/rpc-schemas.ts`、`schedule/types.ts`） | Tarjan SCC 遍历非测试 TS 导入图 |
| `web/src/protocol/` 循环依赖 SCC（仅运行时值导入） | 0 | 同上（过滤 `type` 导入） |
| `protocolSchemaExports` 基线债务 | 25 文件 / 99 项（协议子模块 14 文件 / 87 项；codegen/validation/generated 3 文件 / 3 项；`protocol/` 外 8 文件 / 9 项） | Node 读取 `scripts/web-hygiene-baseline.json` |
| Schema 纯净度违规（非测试 TS） | `.transform()` 10 / `.catch()` 22 / `.preprocess()` 2 / `z.union()` 16 / 容器 `.default([]\|{})` 16 / `.refine\|superRefine` 3 | Node 逐行正则扫描 `web/src/protocol/` 非测试 TS |
| `SessionInboundMessageSchema` 成员数 | 212 | `node scripts/go-parity-audit.mjs` |
| `SessionOutboundMessageSchema` 成员数 | 228 | `node scripts/go-emit-parity.mjs` |
| 入站对账实际覆盖（`go-parity-audit.mjs`） | 186 / 212（87.7%）；**26（12.3%）完全未解析** | `parseInboundUnionMembers` 与 `parseProtocolSchemas` 差集 |
| 入站提醒项（`parsed-but-ignored`） | 1（`nameContext`，上限硬编码为 28） | `node scripts/go-parity-audit.mjs`、`scripts/go-parity-audit.test.mjs:47` |
| 出站对账不交划分（`go-emit-parity.mjs`） | 228 = 未解析 19 + 特殊豁免 4 + `opaque` 41 + 嵌套 `UNVERIFIED` 56 + 完整检查 108（**47.4%**） | Node 调用 `scripts/go-emit-parity.mjs` 导出函数统计 |
| 出站 `opaque` 构成（含 `checkout_diff_update`） | 42（`schemaRef` 23、`passthrough` 6、`discriminatedUnion` 6、`z.union` 4、`other` 3） | Node 解析 `SessionOutboundMessageSchema` 中 `opaque` 成员定义 |
| 出站 `UNVERIFIED` 条目 / 独立消息类型 | 67 条嵌套槽位 / 56 个独立类型（顶层动态 0） | `node scripts/go-emit-parity.mjs --json` |
| `go-emit-parity.mjs` 扫描发送点 | 372 个 `perSite`；`literals` 207 / `dynamic` 12 | Node 调用 `goEmitSites()` |
| 非 `opaque` 出站顶层字段可选率 | 74 可选 / 423 必填（**14.9%** 可选） | Node 统计 `parseSchemas` 输出 |
| `messages.ts` 全部 `z.*` 字段行可选率（粗计） | 739 可选 / 2,240 必填（**24.8%** 可选） | Node 正则统计 `^\s{2,6}\w+:\s*z\.` |
| 入站 RPC 命名分布（212 项） | 点分 `.request` 117（55.2%）/ 扁平 `_request` 71（33.5%）/ `schedule/*` 斜杠 9（4.2%）/ 扁平无后缀 5（2.4%）/ 未解析 10（4.7%） | Node 分类 `SessionInboundMessageSchema` |
| 出站 RPC 命名分布（228 项） | 点分 `.response` 122（53.5%）/ 点分事件 15（6.6%）/ 扁平 `_response` 60（26.3%）/ 扁平事件 18（7.9%）/ `schedule/*/response` 9（3.9%）/ 扁平 `_request` 1（`agent_permission_request`，`messages.ts:5541` daemon→client 请求）/ 未解析 3（1.3%） | Node 分类 `SessionOutboundMessageSchema` |
| `internal/server/` 非测试 Go 镜像规模 | 174 文件 / 968 处 `json:"` / 1,422 处 `map[string]any` / 354 处 `sendSessionMsg(` / 41 处 `broadcastSessionMsg(` / 9 处 `broadcastDirectoryUpdate(` | Node 遍历 `git ls-files internal/server/*.go` |
| `internal/store/` 规模 | 33 文件（12 生产 4,212 行 + 21 测试 3,149 行）；`store.go` 2,444 行 | Node 遍历 `git ls-files internal/store/*.go` |
| `internal/home/` 规模 | 10 文件（含 `backup/` 2 文件、`processenv*` 4 文件） | `git ls-files internal/home` |
| 全仓非测试 Go `home.WriteAtomic` vs `os.WriteFile` | 36 处 `WriteAtomic(`（含定义）/ 25 处 `os.WriteFile(` | Node 扫描 `git ls-files internal/` 非测试 `.go` |
| `SaveDaemonConfig`（吞错）vs `SaveDaemonConfigChecked` 非测试调用 | 6 处 vs 7 处 | `git grep -n "SaveDaemonConfig(" -- internal/` 过滤 `*_test.go` |
| `server_info.features` 运行时动态 vs 硬编码 | 3 动态（`webPush`、`daemonPasswordManagement`、`daemonAccounts`） / 11 硬编码 `true` | `internal/server/ws_auth.go:674-689`、`internal/server/server.go:1117-1130` |

> 说明：入站分布中「未解析 10」与 `go-parity-audit.mjs` 的「26 未解析」口径不同：前者跨 `web/src/protocol` 全目录解析 `export const ...Schema = z.object({...})` 仅漏掉工厂函数/交叉定义 10 个，后者仅扫描 `messages.ts` 单个文件且要求严格 2 空格顶层对象字面量，故漏掉 26 个。出站中的 `agent_permission_request`（`messages.ts:5541`）是 daemon 主动发往客户端的权限请求，而入站 `clear_agent_attention`（`messages.ts:3534`）与出站 `clear_agent_attention_response`（`messages.ts:5240`）命名不对称（入站缺 `_request` 后缀）。

---

## 3. 分级证据清单

影响维度取值：`正确性` / `安全` / `性能` / `维护`。分类取值：`真实债务` / `有意设计/ADR 约束`。规模：`S`（<1 天）/ `M`（1–3 天）/ `L`（3–10 天）/ `XL`（跨模块重构）。

### P0（已证实的线上数据损坏/静默失效或备份失效）

#### E-01：`backup.CoreFiles` 定时备份不存在的文件路径
- **位置**：`internal/home/backup/backup.go:30-35,105`、`internal/server/local_host_jobs.go:46`、`internal/store/store.go:366,370`、`internal/schedule/schedule.go:277`
- **复现命令**：`git grep -n "heartbeats\.json\|schedules\.json" internal/ docs/`；`git grep -n "backup\." internal/`
- **现象**：生产 Daemon 启动时运行 `go backup.StartPeriodic(bgCtx, homeDir)`，但其 `CoreFiles` 写死为 `config.json`、`projects.json`、`schedules.json`、`heartbeats.json`。真实路径是 `projects/projects.json`、`projects/workspaces.json`、`projects/labels.json` 与 `schedules/{id}.json`，`heartbeats.json` 全仓不存在；且 `backup.go:105` 忽略 `.last-sha256` 的写入错误。实际只备份了 `config.json`，项目/工作区/Schedule 数据均未受保护。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：在 `internal/store` 或 `internal/home` 定义单一路径清单/备份适配器接口，让备份器与存储模块共享同一路径常量来源（拒绝在 `backup` 包硬编码文件名）。
- **迁移风险与规模**：低风险（需保留旧压缩包兼容读取），`S`。

#### E-02：`nameContext` 跨端类型不匹配且 `json.Unmarshal` 错误被吞
- **位置**：`web/src/protocol/messages.ts:3220`、`internal/server/ws_agent.go:730,733`
- **复现命令**：`node scripts/go-parity-audit.mjs`；`git grep -n "nameContext\|NameContext" internal/ web/src/`
- **现象**：`create_byspace_worktree_request` 的 TS schema 为 `nameContext: z.string().optional()`，Go struct 声明为 `NameContext map[string]any \`json:"nameContext"\`` 且第 733 行执行 `_ = json.Unmarshal(raw, &req)`。若客户端发送字符串，Go `encoding/json` 解析报错并被丢弃，`req.NameContext` 保持 `nil`；当前 `go-parity-audit.mjs` 仅将其列为 advisory（`parsed-but-ignored`），不会阻断 CI。
- **影响维度**：正确性
- **分类**：真实债务
- **建议目标缝**：以单一协议 schema 产出校验/类型（或至少在 `go-parity-audit` 中升级字段类型校验），并移除吞错 `_ = json.Unmarshal`。
- **迁移风险与规模**：低风险，`S`。

#### E-03：标签目录跨文件写入无事务、吞掉写错误，且与文档契约严重背离
- **位置**：`internal/store/store.go:1298-1300,1395-1406,1540-1552,1622-1632,2104-2133`；对比 `docs/data-model.md:77-78,463-481`、`docs/architecture.md:148`
- **复现命令**：`git grep -n "workspace-labels\|labels\.json\|workspace_label_storage_uncertain" internal/ docs/`
- **现象**：文档声称标签目录位于 `projects/workspace-labels.json` 并通过 `projects/workspace-labels.transaction.json` 做可恢复两阶段提交，故障时冻结写入并返回 `workspace_label_storage_uncertain`。实际 Go 代码写入 `projects/labels.json`（且重复定义了 `labelsPath()` 与 `labelCatalogPath()` 两个相同方法），没有任何 transaction journal：`SetWorkspaceLabelAssignment` 先写 `labels.json` 再写 `workspaces.json`；`UpdateLabel`/`DeleteLabel` 先写 `workspaces.json` 再写 `labels.json`；`saveLabelCatalogLocked` 同时吞掉 `json.MarshalIndent` 与 `home.WriteAtomic` 错误；`loadLabelCatalogLocked` 遇到损坏 JSON 会静默重置为 `{Generation: "gen_1", HeadSeq: 0, Labels: []}`，下一次写入即覆写历史标签并回退 `headSeq`。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：在 `internal/store` 下将标签目录与工作区赋值的复合提交收拢到单一深模块接口（显式返回错误 + 决定是否落地 journaled commit 或同步更新文档契约）。
- **迁移风险与规模**：中风险（涉及客户端副本 `seq`/`generation` 一致性），`M`。

#### E-04：`set_daemon_config_request` 等 6 处生产路径使用吞错版 `SaveDaemonConfig`
- **位置**：`internal/store/store.go:1839,1945`、`internal/server/ws_git_system.go:1476,1556,1674`、`internal/server/chief_bridge.go:716,1634`、`internal/cli/onboard.go:180`
- **复现命令**：`git grep -n "SaveDaemonConfig(" -- internal/ | Where-Object { $_ -notmatch "_test\.go:" }`
- **现象**：`SaveDaemonConfig` 直接丢弃 `SaveDaemonConfigChecked` 返回的错误；`ws_git_system.go:1674` 在持久化失败时仍向客户端返回 `set_daemon_config_response` 并广播 `daemon_config_changed`。同时 `SaveDaemonConfigChecked` 在 `store.go:1945` 忽略了 `json.MarshalIndent` 错误（`b, _ := ...`），并在失败时仍返回已修改的内存态 `cur`。
- **影响维度**：正确性
- **分类**：真实债务
- **建议目标缝**：删除吞错包装 `SaveDaemonConfig`，将全部调用点迁至显式返回错误的 `SaveDaemonConfigChecked`（并改名为 `SaveDaemonConfig`）。
- **迁移风险与规模**：低风险，`S–M`。

---

### P1（对账防线系统性失效与结构性双真相源）

#### E-05：`go-emit-parity.mjs` 仅完整校验 47.4% 的出站消息类型
- **位置**：`scripts/go-emit-parity.mjs:57-98,150-180,230-380,620-700,832`
- **复现命令**：`node scripts/go-emit-parity.mjs --json`
- **现象**：228 个 `SessionOutboundMessageSchema` 成员中，19 个完全未解析（来自子模块 `tunnels.ts`、`mcp-hub/rpc-schemas.ts`、`schedule/rpc-schemas.ts` 与 `agentSkillsStatusResponse` 工厂函数）、41 个非 `BINARY_ONLY` 成员因 `opaque` 跳过字段校验（其中 23 个只是 `payload: SomeSchema` 引用）、56 个（67 条槽位）降级 `UNVERIFIED`。脚本退出码（第 832 行）仅判断 `missing.length + neverSent.length > 0`，`optionalGaps`、`nulledOptional`、`unverified` 均不阻断（`nulledOptional` 仅由 `go-emit-parity.test.mjs:62` 间接地拦截）。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：从单一协议源（Schema IR / JSON Schema）生成 Go struct 与编解码/校验器，替换正则源码扫描器；过渡期至少让 `parseSchemas` 跨文件解析并解包 `payload: SomeSchema`。
- **迁移风险与规模**：中至高风险，`L–XL`（由 `#365` 拍板路线）。

#### E-06：`go-parity-audit.mjs` 静默跳过 12.3% 的入站消息且忽略基线已严重过期
- **位置**：`scripts/go-parity-audit.mjs:22-23,44-93,108-190,224-255`；`scripts/go-parity-audit.test.mjs:47`
- **复现命令**：`node scripts/go-parity-audit.mjs`；与 `parseInboundUnionMembers` 差集对比
- **现象**：仅读取 `web/src/protocol/messages.ts` 与 `internal/server`、`internal/agent/pi`，且正则只匹配 `^export const (\w+) = z\.object\(\{$` 与 2 空格字段行 `^\s{2}(\w+):\s`，导致 26 / 212 入站成员完全不进 `auditInbound` 与 `auditRouting`（含 `AgentProfileListRequestMessageSchema`、`Tunnel*`、`McpHub*`、`Schedule*`、`AgentSkills*`、`ProviderInstallation*`、`CheckoutForgeGetCheckDetailsRequestSchema`）。`auditParsedButIgnored` 用全局 `\.Ident\b` 判断是否使用（跨 struct 同名字段必产生假阴性）；`ignored.length <= 28` 的基线在仅剩 1 项时仍允许悄然新增 27 项。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：同 E-05；过渡期收紧 `go-parity-audit.test.mjs` 基线至 0/1，并补齐跨文件与 `.strict()`/`.extend()` 解析。
- **迁移风险与规模**：低至中风险，`M`。

#### E-07：`DEFERRED_TYPES` 豁免已过期：`terminal_attention_required` 已在线上发送
- **位置**：`scripts/go-emit-parity.mjs:90-93`、`internal/server/terminal_attention.go:36-40`、`web/src/protocol/messages.ts:6681-6694`、`web/src/contexts/session-context.tsx:435`
- **复现命令**：`git grep -n "terminal_attention_required" internal/ web/src/ scripts/`
- **现象**：`DEFERRED_TYPES` 仍将 `terminal_attention_required` 标注为「终端注意提醒未实现」，但 Go 已实际发送全部 9 个字段且前端已订阅消费。陈旧豁免让该消息永久绕过 `go-emit-parity.mjs` 的字段对账。另 `CLIENT_ONLY` 中的 `terminal_output` 在 `messages.ts` 中已无定义。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：移除过期豁免条目，并在测试中要求 `DEFERRED_TYPES` 内条目若在 Go 中出现发送点即报错。
- **迁移风险与规模**：低风险，`S`。

#### E-08：`web-layout.test.mjs` 强制锁死 `messages.ts` 巨石，且 `protocolSchemaExports` 混入生成产物
- **位置**：`scripts/web-layout.test.mjs:342-358`、`scripts/web-hygiene-baseline.json:84-184`、`docs/protocol-compatibility.md:15`
- **复现命令**：`git grep -n "protocolSchemaExports" scripts/`
- **现象**：测试 `protocol Zod schema exports live in web/src/protocol/messages.ts` 明确阻止把新协议 schema 拆分进 `web/src/protocol/<domain>/` 子模块；而基线白名单已含 25 文件 / 99 项，其中 14 文件 / 87 项本身就在 `web/src/protocol/` 子模块里，3 文件 / 3 项是 codegen/validation 胶水（甚至包含 gitignored 的生成文件 `web/src/protocol/generated/validation/ws-outbound.aot.ts`），仅 8 文件 / 9 项属于 `web/src/protocol/` 之外的客户端本地持久化/UI schema（如 `FormPreferencesSchema`、`PanelPersistedStateSchema`、`StoredHostRegistrySchema`）。
- **影响维度**：维护
- **分类**：真实债务
- **建议目标缝**：区分「wire 协议 schema（允许且鼓励按域放入 `web/src/protocol/<domain>/`）」、「codegen 产物」与「客户端本地持久化 schema（不该被协议规则拦截）」。
- **迁移风险与规模**：低风险，`S`（规范调整本身），后续拆解 `messages.ts` 为 `L`。

#### E-09：`generate-validation-aot.mjs` 运行期直接补丁改写 `node_modules/zod-aot`
- **位置**：`scripts/generate-validation-aot.mjs:22-72`、`web/src/protocol/validation/ws-outbound.ts:15`、`web/package.json:130`
- **复现命令**：`git grep -n "ensureZodAot" scripts/`
- **现象**：每次 `dev`/`build`/`typecheck`/`pretest*` 触发的 `generate-validation-aot.mjs` 会通过字符串 `.replace()` 原地改写 `node_modules/zod-aot/dist/cli/emitter.js` 与 `dist/core/codegen/schemas/discriminated-union.js`，无 checksum/锁文件校验且绕开 `patch-package`/fork 机制。输出产物 `ws-outbound.aot.ts` 不带 TS 类型，迫使 `web/src/protocol/validation/ws-outbound.ts:15` 使用 `as WSOutboundGeneratedValidator` 类型断言并注入 `// @ts-nocheck`。且 `docs/protocol-validation.md:13` 声明生成校验器会保留未知键（与 Zod `.parse()` 剥离行为不同）。
- **影响维度**：正确性、安全、维护
- **分类**：真实债务（`zod-aot` 选型本身属于有意性能优化，参见 `docs/protocol-validation.md:5`，但原地改写 `node_modules` 属债务）
- **建议目标缝**：在 `#365` 中评估保留 `zod-aot`（改为受控 patch / vendored fork 或生成 `.d.ts`）对比其他无侵入校验/编解码方案；同时收紧 `ws-outbound.ts` 为 `#367` 关注的唯一校验缝。
- **迁移风险与规模**：中风险，`M`。

#### E-10：`store.go` 跨文件读写缺少单锁/事务协调（TOCTOU 与部分提交）
- **位置**：`internal/store/store.go:255-260,467-616,804-882,893-939,2382-2405`
- **复现命令**：阅读 `internal/store/store.go` 上述行
- **现象**：`EnsureWorkspaceForCwd`、`CreateWorkspaceForDirectory`、`FindOrCreateProjectForDirectory`、`UnarchiveAgent` 在调用 `ListProjects`/`ListWorkspaces`/`FindActiveWorkspaceConflict`/`UpsertProject`/`UpsertWorkspace`/`GetAgent`/`UpsertAgent` 之间释放了 `s.mu`，存在并发 TOCTOU 窗口（可能同时创建重复工作区从而破坏 [ADR-0001](../adr/0001-one-workspace-per-branch.md)）。`EnsureHomeWorkspaceAt:256-260` 在迁移 `homeCwd` 时先把 `ProjectID` 置空写入 `workspaces.json`，再创建新项目，若中途崩溃会留下孤儿工作区；且第 252 行 `Labels == nil || len == 0` 在 `hasLabel == true` 后为死代码。另仅有 `config.json` 使用跨进程文件锁 `lockDaemonConfig`（`config_lock_unix.go` / `config_lock_windows.go`），其余 JSON 文件仅靠进程内 `sync.RWMutex`。
- **影响维度**：正确性
- **分类**：真实债务
- **建议目标缝**：将 `EnsureWorkspace*`/`CreateWorkspace*`/`UnarchiveAgent` 的读-查冲突-写收拢进单次持有 `s.mu` 的 `*Locked` 事务内（同时避免 `lock_hygiene_test.go` 所禁止的回调重入），并评估是否需要统一的跨进程锁原语（或仅保留单 daemon PID 锁假设并明示）。
- **迁移风险与规模**：中风险，`M`。

#### E-11：文档与代码在 Schema 纯净度、`server_info.features` 与兼容 shim 上的多重漂移
- **位置**：
  - Schema 纯净度：`web/src/protocol/messages.ts:1581,1645,4109,4117,4173,4286,4301,4316,4382,4785,4805,5700,6034,6095,6537` 等；对比 `docs/protocol-validation.md:38`、`docs/protocol-compatibility.md:18-20`
  - `server_info.features`：`internal/server/ws_auth.go:674-689`、`internal/server/server.go:1117-1130`；对比 `docs/protocol-compatibility.md:27`
  - 兼容 shim：`web/src/daemon/compat/normalize-provider-models.ts`、`docs/protocol-validation.md:17`；对比 `docs/protocol-compatibility.md:3`
  - `messages.ts` 内 `from older daemons` 注释：`web/src/protocol/messages.ts:6067,6073,6079`
  - 可选率说法：`docs/go-parity-audit.md:10`、`scripts/go-emit-parity.mjs:8`
- **复现命令**：`node` 扫描 `web/src/protocol/` 的 `.transform`/`.catch`/`.preprocess`/`z.union`/`.default([]|{})`；`git grep -n "normalize-provider-models" web/src/`
- **现象**：规范禁止的转换逻辑仍留在 `messages.ts` 的入站/出站 schema 中（如 `PullRequestTimelineErrorSchema`、`PullRequestTimelineItemSchema`、`ServerInfoStatusPayloadSchema`、`AgentAttachmentsSchema`）；14 项 `server_info.features` 有 11 项硬编码 `true`；客户端仍保留 `compat/normalize-provider-models.ts`；`docs/go-parity-audit.md` 仍沿用「几乎全是 `.optional()`」的旧结论。
- **影响维度**：正确性、性能、维护
- **分类**：真实债务
- **建议目标缝**：在 `#365` 中一次性拍板：哪些规则是硬契约（加自动 CI 守卫）vs 哪些规则应删除/重写（如 `server_info.features` 仅保留真实动态的 3 项，移除恒真旗标或更新文档）。
- **迁移风险与规模**：低至中风险，`M`。

---

### P2（可维护性、命名空间与局部性能债）

#### E-12：`web/src/protocol` 存在 5 文件循环依赖与 barrel 再导出
- **位置**：`web/src/protocol/agent-types.ts:6` → `messages.ts:22,23,44` → `schedule/rpc-schemas.ts` → `schedule/types.ts:2` → `provider-manifest.ts:2` → `agent-types.ts`；另有 `messages.ts:16` `export * from "./tunnels";` 与 `messages.ts:2,16`、`daemon-endpoints.ts:1`、`invite-links.ts:1-2` 缺少 `.js` 扩展名
- **复现命令**：见第 2 节 Tarjan SCC 统计脚本
- **现象**：无运行时值循环（不会在 ESM 加载期触发 TDZ），但存在 5 文件类型+值混合 SCC，阻断子模块独立拆包与 `messages.ts` 解耦。
- **影响维度**：维护
- **分类**：真实债务
- **建议目标缝**：将 `AgentMode`、`AgentAttachment`、`TOOL_CALL_ICON_NAMES` 等底层纯类型/常量下沉到叶节点模块（无反向依赖 `messages.ts`），移除 `messages.ts` 对 `tunnels` 的 `export *` 并统一 `.js` 扩展名。
- **迁移风险与规模**：低风险，`S–M`。

#### E-13：RPC 命名空间三分化（点分 / 扁平 / 斜杠）且部分响应缺失 `requestId` 或配对
- **位置**：`web/src/protocol/messages.ts`、`web/src/protocol/schedule/rpc-schemas.ts`、`web/src/protocol/mcp-hub/rpc-schemas.ts`；对比 `docs/rpc-namespacing.md`
- **复现命令**：本审计脚本分类 `SessionInboundMessageSchema` / `SessionOutboundMessageSchema`
- **现象**：
  - `schedule/*` 9 对使用斜杠（`schedule/create` → `schedule/create/response`），直接违反 `docs/rpc-namespacing.md:18`（「Use dots, not slashes」）。
  - 扁平旧命名仍占入站请求 71/188（37.8%）、出站响应 60/182（33.0%）；且 `clear_agent_attention`（入站无 `_request`）对应 `clear_agent_attention_response`（出站有 `_response`）。
  - 26 个点分 `.response` 在静态顶层与 `payload` 内未直接匹配到 `requestId:`（多因 `payload: SomeSchema` 引用隐藏在被引用对象内部，须人工核对，亦暴露了 `schemaRef` 对账盲区）。
  - 3 个点分 `.request` 无对应 `.response` 与顶层 `requestId`（`hosts.route.frame`、`hosts.route.close`、`hosts.link.ack`，属单向控制/确认帧，但未在文档明示豁免）。
- **影响维度**：维护
- **分类**：真实债务（`docs/rpc-namespacing.md:75` 承认旧扁平名待迁移；`schedule/*` 与文档冲突）
- **建议目标缝**：确定是否分批将 `schedule/*` 与高频扁平 RPC 迁为点分命名，或在 `#365` 明确「仅新 RPC 使用点分、不强行重写存量」以止损。
- **迁移风险与规模**：中至高风险（双端同时改名 + E2E + MCP 映射），`L`。

#### E-14：`internal/store` 持久化细节缺陷（错误吞吐、全量扫描、遗留 Node 兼容与死代码）
- **位置**：
  - 错误吞吐：`store.go:213-336`（`EnsureHomeWorkspaceAt`）、`store.go:1565`（`InspectLabelUsage`）、`store.go:1009-1015`（`listAgentsLocked` 跳过损坏 JSON）、`store.go:1187-1190`（`DeleteAgent`）、`store.go:2299`（`RebuildWorkspaceRegistryFromAgents`）、`store.go:365-377`（`rand.Read`）
  - 性能：`GetAgent`（`store.go:1032`）、`UpdateAgent`（`store.go:1084`）、`ListByWorkspace`（`store.go:2431`）、`ListByProviderSession`（`store.go:2407`）每次调用均全目录扫描并反序列化 `agents/**/*.json`
  - 碰撞风险：`ProjectDirNameFromCwd`（`store.go:1244`）将 `/`、`\`、`:` 统一替换为 `-`（如 `/a-b/c` 与 `/a/b-c` 同目录名，但内部按 `agentId.json` 隔离，故仅目录混杂）
  - 遗留兼容与死代码：`store.go:1641-1925` 保留平铺 `daemon.*` 与嵌套 `agents.*` 双向提升逻辑（注释仍称「供共享 home 的 Node daemon 可见」）；`store.go:25,39,131,1243,1631,1763` 引用不存在的 `packages/server/src` / `archive/`；`PreapprovedTool`（`store.go:40-44`）零引用；`config_validation.go:108-112` 仍校验 `store.go:1933` 已删除的 `network` 字段；`EnsureHomeWorkspaceAt:302` 为 `ProjectRecord.Kind` 写入 `"directory"`（字段注释第 28 行声明 `"git" | "non_git"`）
  - `stripBOM` 漂移：`store.go:1659` 注释称「home 中每个 JSON 读取都经过 stripBOM」，实际仅 `readDaemonConfigDisk`（`store.go:1694`）调用
  - 手写 `byspace.config.v1.json`：`scripts/config-schema.test.mjs:7-10` 注明生成器已随 Node daemon 消失，现靠手写且设置 `additionalProperties: false`
- **影响维度**：正确性、性能、维护
- **分类**：真实债务
- **建议目标缝**：先清理死代码、修正 `store.go` 错误返回值与 `stripBOM` 统一入口（放进 `internal/home` JSON 读写原语）；再评估是否给 `Store` 增加内存索引或 SQLite 后端（需 `#365` 决策）。
- **迁移风险与规模**：低至中风险，`M`。

#### E-15：`docs/data-model.md` 目录布局与实现多处脱节
- **位置**：`docs/data-model.md:73,77-78,81,192,463-481`；对比 `internal/terminal/persist.go:30`、`internal/store/store.go:1299,2105`、`internal/home/home.go:19`、`internal/server/provider_catalog_cache.go:57`、`internal/store/agent_inputs.go:26`、`internal/store/delivery.go:24`、`internal/server/agent_credentials.go:40`
- **复现命令**：`git grep -n "terminals\.json\|terminal-sessions\.json\|managed-processes" docs/ internal/`
- **现象**：目录树写 `terminals/terminals.json`（与同文档第 192 行 `terminal-sessions.json` 自相矛盾）、写 `projects/workspace-labels.json` 与 `.transaction.json`（实际 `projects/labels.json`）、写 `runtime/managed-processes/`（Go 源码零引用）；漏列 `web-push-keys.json`、`provider-catalog.json`、`agent-inputs/`、`deliveries/`、`agent-credentials/`、`config.lock`、`backups/`。
- **影响维度**：维护
- **分类**：真实债务（文档漂移）
- **建议目标缝**：以第 5 节持久化域表为准统一修订 `docs/data-model.md`。
- **迁移风险与规模**：低风险，`S`。

#### E-16：`go-emit-parity.mjs` 内部实现级启发式脆弱点（假阳性/假阴性来源）
- **位置**：`scripts/go-emit-parity.mjs:154,209-225,233,284-292,315-375,409-460,592,668-680`
- **现象**：完整盲区清单见第 4.2 节矩阵。最突出包括：`fnIndex` 按裸函数名覆盖冲突（第 218 行）、`refs` 正则漏 `.optional().nullable()` / `.default()`（第 154 行）、`isArray` 仅探测 `innerFields[0]`（第 677 行）、`nulledOptional` 只查字面 `nil` 不查指针/`omitempty`（第 647-653 行）、`keysOfInlineMap` 与 `collectKeysFromNearby` 漏 `entry["k"] = ...` 赋值（第 409,439 行）、`collectKeysFromNearby` 硬编码 4KB 回溯窗口（第 444 行）、`respType` 扫描自文件开头导致跨函数污染（第 284 行）。
- **影响维度**：正确性、维护
- **分类**：真实债务
- **建议目标缝**：同 E-05。
- **迁移风险与规模**：中风险，`M`。

---

### P3（已确认的有意设计 / ADR 约束，不应误报为债务）

| 项 | 依据 | 说明 |
| --- | --- | --- |
| **无版本兼容性 / 不保留旧协议 shim** | `docs/protocol-compatibility.md:3-10` | App 与 Daemon 同仓同版本发布，破坏性 wire 变更要求双端同提交完成。 |
| **文件式 JSON 持久化、无 schema 迁移框架** | `docs/data-model.md:36` | 有意设计；但跨文件事务缺失、路径写错与错误吞吐仍属真实债务（见 E-01、E-03、E-04、E-10）。 |
| **`providers_snapshot_update.compactSnapshot` 条件省略** | `scripts/go-emit-parity.mjs:62`、`internal/server/runtime_services.go:1024-1035`、`internal/server/provider_catalog.go:918-920` | 经一手核实为有意设计：推送公告只带 `snapshotHash` 与空 `entries` 以避免每个 provider 刷新重复序列化全量模型目录，客户端按需调 `get_providers_snapshot_request` 获取 `compactSnapshot`（`web/src/data/providers-snapshot.ts:69-94`）。 |
| **`zod-aot` 在入站热路径替代运行时 Zod** | `docs/protocol-validation.md:5` | 有意性能设计（353 KB 快照从 ~10.9 ms / 5.9 MB 降至 ~2.5 ms / 1.2 MB），但原地 patch `node_modules` 属债务（E-09）。 |
| **保留 `Store` 锁卫生静态测试** | `internal/server/lock_hygiene_test.go:159-208` | 防止回调内重入 `store.mu` 死锁，是有意保护网。 |
| **保留 `daemon.auth.password` 磁盘字段名** | `internal/store/store.go:1626`、`internal/store/daemonauth.go:22` | 避免升级后既有 home 密码失效；`LoadDaemonConfig` 仅输出派生 `passwordSet`。 |
| **主路径统一 `home.WriteAtomic`（`0o600`）** | `internal/home/home.go:67-102` | `CreateTemp` → `Chmod` → `Write` → `Sync` → `Close` → `Rename`（失败清理临时文件），是可靠的单文件原子写原语。 |
| **项目级 `byspace.json` 权限为 `0o644`** | `internal/server/ws_project.go:987` | 位于用户仓库根目录的公开配置文件，区别于 `$BYSPACE_HOME` 敏感文件（`0o600`）。 |

---

## 4. 协议链路与对账盲区矩阵

### 4.1 `web/src/protocol` 模块分布与循环依赖

- **文件分布**（134 个跟踪文件，25,365 行）：
  - `(root)`：106 文件 / 22,356 行（含 `messages.ts` 7,774 行、`network-tunnel.ts` 560 行、`agent-types.ts` 529 行、`daemon-endpoints.ts` 410 行、`terminal-key-input.ts` 370 行、`byspace-tool-call-detail.ts` 355 行、`provider-manifest.ts` 240 行、`terminal-input-mode.ts` 245 行、`terminal-snapshot.ts` 227 行、`agent-attention-notification.ts` 224 行及大量 `*.test.ts`）
  - `binary-frames/`：11 文件 / 1,058 行（含唯一 `index.ts` barrel）
  - `schedule/`：8 文件 / 595 行（`types.ts`、`rpc-schemas.ts` 等）
  - `search/`：2 文件 / 728 行（`text-match.ts` 407 行）
  - `validation/`：3 文件 / 382 行（`ws-outbound.ts`、`ws-outbound-schema-metadata.ts`、`ws-outbound.test.ts`）
  - `mcp-hub/`：1 文件 / 223 行（`rpc-schemas.ts`）
  - `codegen/`：2 文件 / 13 行（`ws-outbound.compile.ts`、`README.md`）
  - `generated/`：1 文件 / 10 行（仅 `README.md`；`ws-outbound.aot.ts` 已 gitignore）
- **实测循环依赖 SCC（含类型导入，共 1 组 5 文件；运行时值循环为 0）**：

```mermaid
flowchart LR
  M["messages.ts"] -- "值导入" --> SR["schedule/rpc-schemas.ts"]
  SR -- "值导入" --> ST["schedule/types.ts"]
  ST -- "值导入" --> PM["provider-manifest.ts"]
  M -- "值导入" --> PM
  M -- "值导入 + 类型导入" --> AT["agent-types.ts"]
  PM -- "import type" --> AT
  AT -- "import type" --> M
```

- **出站/入站协议校验与传输链路（供 `#365` 与 `#367` 共用）**：
  - Authoring SSOT：`web/src/protocol/messages.ts`（含 `WSInboundMessageSchema:7721`、`WSOutboundMessageSchema:7729`、`SessionInboundMessageSchema:3888`、`SessionOutboundMessageSchema:6931`）
  - Codegen 入口：`web/src/protocol/codegen/ws-outbound.compile.ts` → `scripts/generate-validation-aot.mjs`（补丁 `node_modules/zod-aot`）→ `web/src/protocol/generated/validation/ws-outbound.aot.ts`（gitignored）
  - Web 运行时唯一校验缝：`web/src/protocol/validation/ws-outbound.ts`（`validateWSOutboundMessage`，含 `as WSOutboundGeneratedValidator` 断言）→ 唯一生产调用点 `web/src/daemon/daemon-connection.ts:6808`
  - Go 侧对端：无任何生成代码；完全依赖 `internal/server/` 174 个非测试 `.go` 文件中的手写 struct（968 `json:"`）与 `map[string]any`（1,422 处），经 `internal/server/server.go:5843` `sendSessionMsg` / `broadcastSessionMsg` / `broadcastDirectoryUpdate` 输出。

### 4.2 `go-emit-parity.mjs` 与 `go-parity-audit.mjs` 启发式盲区全表

| 脚本与位置 | 盲区类别 | 具体机制 | 实测规模/实例 | 典型风险 |
| --- | --- | --- | --- | --- |
| `go-emit-parity.mjs:765` | 单文件输入 | 仅读取 `web/src/protocol/messages.ts` | **19 / 228** 出站成员未解析（`tunnels.ts` 5、`mcp-hub` 2、`schedule` 9、`agentSkillsStatusResponse` 3） | 假阴性（整条消息完全跳过） |
| `go-emit-parity.mjs:169,627` | `opaque` 豁免 | `payload` 非内联 `z.object({` 即标为 `opaque` | **42 / 228**（含 `checkout_diff_update`），其中 **23 个**仅是 `payload: SomeSchema` 引用 | 假阴性（只查发没发，不查字段） |
| `go-emit-parity.mjs:668-681` | 嵌套降级 | 变量赋值或数组嵌套一律降为 `UNVERIFIED`（退出码忽略） | **56 个类型 / 67 条嵌套槽位**（如 `workspace`、`project`、`entries`、`state`、`commits`、`models`） | 假阴性（回归不红） |
| `go-emit-parity.mjs:154` | `refs` 正则局限 | 仅匹配 `(\w+Schema)\.?(?:nullable\(\))?\.?(?:optional\(\))?` | 漏 `.optional().nullable()`、`.default()`、跨文件引用及内联 `z.object({...})` | 假阴性（不下钻） |
| `go-emit-parity.mjs:677` | 数组判定脆弱 | `isArray` 仅探测 `!x.allKeys.has(innerFields[0])` | 若首个字段碰巧同名于无关处，判定反转 | 假阳性 / 假阴性 |
| `go-emit-parity.mjs:218` | 函数索引覆盖 | `fnIndex.set(m[1], ...)` 按裸函数/方法名建表 | 不同类型同名方法相互覆盖 | 假阳性 / 假阴性 |
| `go-emit-parity.mjs:233` | 发送包装遗漏 | 仅识别 `sendSessionMsg`、`broadcastSessionMsg`、`broadcastDirectoryUpdate` | 经辅助函数封装的发送点（如 `writeSessionMsg`、`sendJSON`、路由转发）不可见 | 假阳性 / 假阴性 |
| `go-emit-parity.mjs:284-292` | 跨函数污染 | `respType` 变量赋值回溯从文件开头 `text.slice(0, m.index)` | 同一文件内前序函数的 `respType` 污染后续发送点 | 假阴性 / 假阳性 |
| `go-emit-parity.mjs:409,439,444` | 不一致扫描与 4KB 窗口 | `keysOfInlineMap` / `collectKeysFromNearby` 仅认字面 key（漏 `entry["k"] =`），且回溯截断在 4,000 字节 | 超长 handler 漏字段 | 假阳性 |
| `go-emit-parity.mjs:647-653` | `nil` / `omitempty` 盲区 | `nulledOptional` 仅正则查字面 `nil`；不识别空 `nil` 切片/指针或必填字段被 `omitempty` 省略 | 已知历史故障（`docs/go-parity-audit.md:94-100`）；`audit:emit` 单独退出码还不检查 `nulledOptional` | 假阴性 |
| `go-emit-parity.mjs:80,90-93` | 过期豁免 | `DEFERRED_TYPES` 含已实现的 `terminal_attention_required`；`CLIENT_ONLY` 含已不存在的 `terminal_output` | `terminal_attention_required` 线上已发 9 字段（`terminal_attention.go:36`） | 假阴性 |
| `go-emit-parity.mjs:57-77` | 条件豁免清单 | `CONDITIONALLY_OMITTED` 共 9 条消息（含 `providers_snapshot_update.compactSnapshot`） | 人工核实 `compactSnapshot` 确属按需拉取设计（P3），但无自动断言防「该发时漏发」 | 维护漂移 |
| `go-parity-audit.mjs:22-23,99` | 目录限定 | 仅扫描 `internal/server` 与 `internal/agent/pi` | 其他包内解析/枚举值不可见 | 假阳性 / 假阴性 |
| `go-parity-audit.mjs:48-55` | 入站解析脆弱 | 仅认 `messages.ts` 内 `^export const (\w+) = z\.object\(\{$` 与 2 空格缩进 | **26 / 212（12.3%）** 入站成员完全跳过 `auditInbound` 与 `auditRouting` | 假阴性 |
| `go-parity-audit.mjs:142-190` | 作用域追踪狭窄 | 仅跟进 `s.handle[A-Z]\w*\(`，不跟进非 `handle*` 辅助函数、包级函数或 Go 嵌入 struct | 拆出 helper 函数即报错或误拼字段 | 假阳性 / 假阴性 |
| `go-parity-audit.mjs:234-255` | 未使用字段误判 | `auditParsedButIgnored` 全局匹配 `\.Ident\b` 且基线松至 `<= 28`（`go-parity-audit.test.mjs:47`） | 仅剩 `nameContext`（实为类型不匹配 bug E-02）；不同 struct 同名字段必漏报 | 假阴性 |
| 两脚本共同 | **无类型对账** | 只比较键名是否出现，不比较值类型（`string` vs `object` vs `int`） | `nameContext`（TS `string` vs Go `map[string]any`）未被标为缺口 | 假阴性 |

> 附：`docs/go-parity-audit.md:10` 称「字段几乎全是 `.optional()`」与实测（非 `opaque` 出站顶层 14.9% 可选、全文件 `z.*` 24.8% 可选）不符；其命令表称 `audit:go-parity` 只查入站，实际也包含 `auditOutbound` 与 `auditRouting`（但 `auditOutbound` 仅检查全仓键名并集，几乎无效）。

### 4.3 RPC 命名空间矩阵（对照 `docs/rpc-namespacing.md`）

| 分类 | 入站（212） | 出站（228） | 规则符合性 | 关键例证/说明 |
| --- | ---: | ---: | --- | --- |
| 点分 `.request` / `.response` | 117 | 122 | 符合前缀规范（26 个 `.response` 静态未在顶层/`payload` 直接看到 `requestId`，多因 `payload: SomeSchema` 引用） | 3 个单向点分请求无响应：`hosts.route.frame`、`hosts.route.close`、`hosts.link.ack` |
| 点分事件/通知 | 0 | 15 | 符合点分方向 | `project.update`、`workspace.label.update`、`tunnel.exposure.changed`、`chief.status.update` 等 |
| 扁平 `*_request` / `*_response` | 71 | 60 | 存量待迁移（`docs/rpc-namespacing.md:75`） | 12 个无同名 `_response`（如 `create_agent`、`archive_agent`、`unsubscribe_*`）；1 个不对称 `clear_agent_attention` ↔ `clear_agent_attention_response` |
| 扁平事件/控制帧 | 5 | 18 | 存量握手/心跳/更新 | `ping`、`pong`、`status`、`rpc_error`、`agent_update`、`workspace_update` 等 |
| 斜杠 `schedule/*` | 9 | 9 | **违规**（违反 `docs/rpc-namespacing.md:18` 禁用斜杠） | `schedule/create` ↔ `schedule/create/response` 等 9 对 |
| 脚本未解析（外部/工厂） | 10 | 3 | 同属 E-05/E-06 | `AgentSkills*`、`ProviderInstallation*`、`CheckoutForgeGetCheckDetailsRequestSchema` |

---

## 5. `internal/store` 与 `internal/home` 持久化域表

### 5.1 `internal/store/store.go`（2,444 行）职责聚类

| 行号区间 | 职责聚类 | 主要公开/内部接口 | 关键债务或约束 |
| --- | --- | --- | --- |
| 25–183 | 数据模型定义（Project / Workspace / Agent / Config / RuntimeInfo） | `ProjectRecord`、`WorkspaceRecord`、`AgentRecord`、`PreapprovedTool` | `PreapprovedTool` 死代码；注释仍引 `packages/server/src` |
| 185–377 | `Store` 构造、Chief Home 工作区维护与 ID 生成 | `EnsureHomeWorkspaceAt`、`NewProjectID`、`NewWorkspaceID` | 多处忽略 `readJSONArray`/`writeJSONArray`/`rand.Read` 错误；先清空 `ProjectID` 再建项目；`ProjectRecord.Kind` 写入 `"directory"` |
| 379–940 | Project / Workspace CRUD 与冲突校验（ADR-0001） | `EnsureWorkspaceForCwd`、`CreateWorkspaceForDirectory`、`FindActiveWorkspaceConflict` | 跨文件读-查-写未在同一 `s.mu` 锁区间内完成（TOCTOU） |
| 942–1241 | Agent 文件存储、并发更新与删除 | `ListAgents`、`GetAgent`、`UpsertAgent`、`UpdateAgent`、`DeleteAgent` | `GetAgent`/`UpdateAgent` 每次 O(N) 全目录扫描；损坏 JSON 静默跳过；`DeleteAgent` 吞 `os.Remove` 错误 |
| 1243–1291 | CWD 目录映射与 JSON 数组读写原语 | `ProjectDirNameFromCwd`、`readJSONArray`、`writeJSONArray` | 无 `stripBOM`；未统一复用 `internal/home` |
| 1292–1618 | 标签目录与工作区赋值复合变更 | `SetWorkspaceLabelAssignment`、`UpdateLabel`、`DeleteLabel`、`InspectLabelUsage` | 路径为 `projects/labels.json`（与文档不符）；跨文件写无事务日志；重复 `labelsPath()` |
| 1620–2096 | Daemon 配置读写、BOM 剥离、平铺↔嵌套转换、移除 provider、CORS | `LoadDaemonConfig`、`SaveDaemonConfig`、`SaveDaemonConfigChecked`、`stripBOM` | `SaveDaemonConfig` 吞错且有 6 处生产调用；仍维护 Node daemon 双格式兼容；`stripBOM` 仅此处调用 |
| 2098–2153 | `LabelCatalog` 序列化副本状态（`generation`/`headSeq`） | `LoadLabelCatalog`、`MutateLabelCatalog` | 重复 `labelCatalogPath()`；`saveLabelCatalogLocked` 吞错；损坏 JSON 静默归零 |
| 2155–2444 | Git 观察辅助、路径反查、灾备重建、解归档与查询 | `ResolveWorkspaceIDForPath`、`RebuildWorkspaceRegistryFromAgents`、`UnarchiveAgent`、`ListByWorkspace` | `RebuildWorkspaceRegistryFromAgents` 吞错；`UnarchiveAgent` 跨锁读写；`ListBy*` 全量扫盘 |

其他 `internal/store/` 生产文件（11 文件 / 1,768 行）：`config_validation.go`（688 行，仍含已删 `network` 校验）、`chief_inbox.go`（345 行，`chief-inbox.json` 乐观重试）、`project_icon.go`（170 行，`projects/icons/<sha256>.bin`）、`agent_record_clone.go`（133 行）、`delivery.go`（129 行，保留旧 `deliveries/<hash>.json` 数组回退 + 新单文件回执）、`daemonauth.go`（112 行，bcrypt 密码独立写入）、`agent_inputs.go`（52 行，多余 `MkdirAll`）、`provider_history.go`（45 行）、`config_lock_unix.go`（27 行）、`config_lock_windows.go`（29 行）、`agent_archive.go`（26 行）。

### 5.2 全仓 `$BYSPACE_HOME` 持久化文件全景表

| 文件/目录（相对 `$BYSPACE_HOME`） | 所有者（`file:line`） | 原子写 / 权限 | 锁与版本字段 | `docs/data-model.md` 一致性 |
| --- | --- | --- | --- | --- |
| `config.json` | `internal/store/store.go:1686,1869`、`daemonauth.go:96` | `WriteAtomic` / `0o600` | `s.mu` + `config.lock` 文件锁；`version: 1`；有 `stripBOM` | 一致（但代码仍保留平铺/嵌套双向转换） |
| `server-id` | `internal/home/home.go:17,105-125` | `WriteAtomic` / `0o600` | 无锁；纯文本 | 一致 |
| `daemon-keypair.json` | `internal/home/home.go:18,131-160` | `WriteAtomic` / `0o600` | 无锁；`v: 2` | 一致 |
| `web-push-keys.json` | `internal/home/home.go:19,166-193` | `WriteAtomic` / `0o600` | 无锁；无版本字段 | **目录树漏列** |
| `byspace.pid` | `internal/daemon/daemon.go:181` | `WriteAtomic` / `0o600` | 进程锁 | 一致 |
| `projects/projects.json` | `internal/store/store.go:366` | `WriteAtomic` / `0o600` | 仅 `s.mu`；无版本 | 一致（但 **`backup.CoreFiles` 写错路径**） |
| `projects/workspaces.json` | `internal/store/store.go:370` | `WriteAtomic` / `0o600` | 仅 `s.mu`；无版本 | 一致（但**未入 `backup.CoreFiles`**） |
| `projects/labels.json` | `internal/store/store.go:1299,2105` | `WriteAtomic` / `0o600`（吞错） | 仅 `s.mu`；无版本；含 `generation`/`headSeq` | **严重不一致**（文档写 `workspace-labels.json` + `.transaction.json`） |
| `projects/icons/<sha256>.bin` | `internal/store/project_icon.go:44,80` | `WriteAtomic` / `0o600` | 仅 `s.mu`；UUID revision | 一致 |
| `agents/<sanitized-cwd>/<id>.json` | `internal/store/store.go:1069,1074` | `WriteAtomic` / `0o600` | 仅 `s.mu`；无版本 | 一致（目录名存在替换碰撞） |
| `agent-inputs/<sha256>.json` | `internal/store/agent_inputs.go:26` | `WriteAtomic` / `0o600` | 仅 `s.mu`；无版本 | **目录树漏列** |
| `deliveries/<h>/<msgH>.json`（兼容旧 `<h>.json`） | `internal/store/delivery.go:24-33,70` | `WriteAtomic` / `0o600` | 仅 `s.mu`；双格式兼容 | **目录树漏列** |
| `chief-inbox.json` | `internal/store/chief_inbox.go:54,92` | `WriteAtomic` / `0o600` | `s.mu` + `inboxRevision` 重试；无版本 | 第 502 行有提及，目录树漏列 |
| `schedules/<id>.json` | `internal/schedule/schedule.go:277,288` | `WriteAtomic` / `0o600` | 包内互斥；无版本 | 一致（但 **`backup.CoreFiles` 误写 `schedules.json`**） |
| `terminal-sessions.json` | `internal/terminal/persist.go:30,68` | `WriteAtomic` / `0o600` | 独立写入；无版本 | **目录树矛盾**（第 73 行写 `terminals/terminals.json`） |
| `access.json` | `internal/server/access.go:110,189` | `WriteAtomic` / `0o600` | 包内锁；头像回滚写 `1399` 吞错 | 一致 |
| `hosts.json` | `internal/server/connected_hosts.go:155,217` | `WriteAtomic` / `0o600` | 包内锁 | 一致 |
| `mcp-server-credentials.json` / `mcp-server-oauth-key.json` | `internal/server/mcp_server_credentials.go:77,187,412,424` | `WriteAtomic` / `0o600` | 包内锁 | 一致 |
| `agent-mcp-tokens.json` | `internal/server/agent_mcp_tokens.go:28,121` | `WriteAtomic` / `0o600` | 包内锁 | 一致 |
| `agent-credentials/<sha256>.json` | `internal/server/agent_credentials.go:40,74` | `WriteAtomic` / `0o600` | 独立写入 | **目录树漏列** |
| `provider-catalog.json` | `internal/server/provider_catalog_cache.go:57,394` | `WriteAtomic` / `0o600` | 缓存写锁 | **目录树漏列** |
| `push-tokens.json` | `internal/server/push_devices.go:44,118` | `WriteAtomic` / `0o600` | 独立写入 | 一致 |
| `mcp-hub.json` | `internal/mcphub/config/update.go:39` | `WriteAtomic` / `0o600` | 原子写 | 目录树漏列 |
| `backups/byspace-backup-*.tar.gz` + `.last-sha256` | `internal/home/backup/backup.go:65,102,105` | `WriteAtomic` / `0o600`（stamp 吞错） | 无锁；`CoreFiles` 路径错位 | **目录树漏列，功能实际失效** |
| `<repo>/byspace.json` | `internal/server/ws_project.go:987` | `WriteAtomic` / `0o644`（吞 `MarshalIndent` 错） | 无锁 | 一致（权限按仓库文件设计） |

> 另：`internal/chief/workspace.go:172`、`internal/chief/dream.go:351`、`internal/chief/memory_git.go:689` 等非 JSON 文本写入使用 `os.WriteFile` 而非 `WriteAtomic`（Chief 工作区模板/记忆文件，可由 git 或模板重建）。`internal/store/store.go` 之外存在大量分散在 `internal/server/`、`internal/home/`、`internal/schedule/`、`internal/terminal/` 的持久化实现，缺少统一路径注册与错误/BOM 规范。

---

## 6. 平台与证据局限说明

- **生成产物未在干净工作树落盘**：本审计在独立 worktree 执行，`web/src/protocol/generated/validation/ws-outbound.aot.ts` 处于 gitignored 未生成状态；因 `scripts/generate-validation-aot.mjs` 会原地修改 `node_modules/zod-aot/dist/**`，本次严格只读审计**未执行**生成脚本，故未复核该生成文件的具体行数（父会话观察到主工作区约 12,678 行）。
- **未运行重型/写操作检查**：未运行 `npm run audit`、`npm run audit:browser`、`go test`、`npm run build:daemon` 与 Playwright E2E；本报告聚焦源码静态证据与只读对账脚本实测输出。
- **平台限制**：Windows 环境下未动态验证 `config_lock_unix.go`（`syscall.Flock`）与 `config_lock_windows.go`（`windows.LockFileEx`）的并发竞态；静态分析确认 `projects.json` / `workspaces.json` / `labels.json` 均无跨进程锁。
- **正则表达式局限**：第 2 节 `messages.ts` 的「全部 `z.*` 字段行可选率」为启发式粗计，仅用于证伪文档中「几乎全是 `.optional()`」的表述；精确顶层出站统计（74/423）来自 `go-emit-parity.mjs` 的 `parseSchemas`。
- **外部规范/运行态**：未连接 `6777` 生产 daemon 或 `~/.byspace`，未读取任何运行态真实 JSON 数据。

---

## 7. 交接给下游决策票的开放决策问题

### 7.1 交接给 [#365 协议单一真相源（SSOT）、校验生成与持久化边界](https://github.com/ByteTrue/byspace/issues/365)

1. **SSOT 生成架构选型**：是继续维持「TS Zod 手写 + Go 手写 struct/map + 启发式正则对账脚本」，还是引入单向代码生成（例如从纯结构化 Schema IR 或 JSON Schema 同时产出 Go struct + TS 类型/校验）？过渡期内是否立即把 `go-emit-parity.mjs` 升格为解析全协议子模块并解包 `schemaRef`、将 `nulledOptional` 纳入退出码、把 `go-parity-audit.test.mjs` 的 `ignored <= 28` 收紧到 `<= 0`？
2. **Schema 纯净度与 `zod-aot` 维护方式**：对违背 `docs/protocol-validation.md:38` 的 10 处 `.transform()`、22 处 `.catch()`、2 处 `.preprocess()` 与 16 处容器 `.default()`，是彻底迁出至后置归一化 pass 并加自动守卫，还是修改文档承认例外？`generate-validation-aot.mjs` 原地改写 `node_modules/zod-aot` 应转为受控 patch / fork 还是替换方案？
3. **拆解 `messages.ts` 与守卫翻转**：是否修改 `scripts/web-layout.test.mjs:342-358`，允许按域拆分 `web/src/protocol/<domain>/`（并把 `protocolSchemaExports` 中 8 文件 / 9 项客户端本地持久化 schema 与 3 文件 codegen 产物移出协议白名单）？是否先解开 5 文件类型循环依赖 SCC 与 `messages.ts:16` `export * from "./tunnels"`？
4. **RPC 命名空间收敛策略**：`schedule/*` 9 对斜杠 RPC 是否立即迁为 `schedule.<op>.request/.response`？对剩余 71 个扁平 `_request`（37.8%），是分批迁完还是修订 `docs/rpc-namespacing.md` 冻结现状？
5. **`server_info.features` 与兼容残留清理**：11 个恒真旗标是删除并同步客户端，还是保留作为将来多能力宿主占位（需改文档说明）？`compat/normalize-provider-models.ts` 与 `messages.ts` 中的 `from older daemons` 逻辑、`store.go` 中的平铺↔嵌套 config 兼容、以及 `byspace.config.v1.json` 手写维护是否一并收口或重开生成器？
6. **持久化引擎与复合事务缝**：
   - 是否继续坚守「文件式 JSON、无迁移」（`docs/data-model.md:36`），还是评估为高频/跨实体域（`projects` / `workspaces` / `labels` / `agents`）引入单一 SQLite 事务存储（顺带消除 O(N) `agents/**/*.json` 扫盘）？
   - 若保留 JSON 文件：标签目录是按 `docs/data-model.md` 补齐 `workspace-labels.json` + `.transaction.json` 两阶段提交与 `workspace_label_storage_uncertain` 冻结语义，还是反向更新文档承认 `labels.json` 无事务？
   - `backup.CoreFiles` 误指路径（E-01）与 `SaveDaemonConfig` 吞错（E-04）及 `nameContext` 类型错误（E-02）是否作为独立 P0 热修复先于大决策落地？
   - 全仓 `$BYSPACE_HOME` 路径常量是否收拢到单一模块（消除 `backup.go` 与 `store.go` 各自拼接及 `labelsPath`/`labelCatalogPath` 重复）？

### 7.2 供 [#367 Web 传输与状态深模块深化、布局守卫与类型债清偿策略](https://github.com/ByteTrue/byspace/issues/367) 引用的要点

1. **单一校验缝**：`web/src/protocol/validation/ws-outbound.ts`（`validateWSOutboundMessage`）目前是 Web 端唯一入站消息校验缝（`daemon-connection.ts:6808`），其内部 `as WSOutboundGeneratedValidator` 断言与 `// @ts-nocheck` 产物应与 `daemon/` 传输层类型债清偿协同处理。
2. **布局守卫冲突**：`scripts/web-layout.test.mjs:342-358` 目前把 `web/src/protocol/` 子模块与客户端本地持久化 schema（如 `panels/changes/state.ts`、`stores/draft-store/state.ts`、`stores/panel-store/state.ts`、`types/host-connection.ts`）混入同一个 `protocolSchemaExports` 基线，调整布局守卫时需拆清「wire 协议 schema」与「本地存储 schema」。
3. **未知键透传与解析端 compat 残留**：`zod-aot` 生成校验器保留未知键（`docs/protocol-validation.md:13`），且 `web/src/daemon/compat/normalize-provider-models.ts` 仍在 `daemon-connection.ts:187` 消费；深化 `daemon/` 传输模块时需明确后置归一化层归属（避免与 `protocol/` 纯结构声明混淆）。
4. **标签与目录副本契约依赖**：客户端 `workspace-labels` 副本依赖服务端 `labels.json` 的 `generation` 与单调递增 `headSeq`（`store.go:2098-2153`）；在后端修复 `loadLabelCatalogLocked` 静默重置与 `saveLabelCatalogLocked` 吞错之前，Web 状态层不得假设服务端 `seq` 绝不回退。
