# Web 前端分层、巨型状态传输链与类型债审计报告

- **研究票**：[#361 盘点 Web 前端分层、巨型状态传输链与类型债](https://github.com/ByteTrue/byspace/issues/361)
- **下游决策票**：[#367 决策：Web 传输与状态深模块深化、布局守卫与类型债清偿策略](https://github.com/ByteTrue/byspace/issues/367)
- **互参研究**：[#359 盘点协议 SSOT、字段对账盲区与持久化边界](https://github.com/ByteTrue/byspace/issues/359)（`protocolSchemaExports` 全量字段对账不在本报告展开）
- **固定审计基线**：`79f4bda8bf5e68e42ef0f3e2775203b0b9625636`（PR #348 合入后 `main`）
- **产出分支**：`research/web-frontend-audit`（只读研究产出，不开 PR，不合入 `main`）
- **分析口径**：纯静态只读源码核查；行数按 `wc -l` 等价口径（末尾 `\n` 不计空行）注明，跨目录 import 以剔除注释后的静态/动态/re-export 说明符解析为准

---

## 1. 执行摘要

基线 `79f4bda8b` 的 `web/src` 实际包含 **75 个顶层目录**（票面表述为 72 个，差 3 个），共 **2,023 个 JS/TS 文件**（1,355 个生产文件 260,672 行；668 个测试文件 144,429 行），产生 **857 对跨目录边** 与 **3,928 条跨目录 import 语句**。

核心结论如下：

1. **目录级依赖已坍缩成单一巨型环**：全量 import 下存在 1 个涵盖 **64 个目录**的强连通分量（SCC）；剔除 `import type` 后仍有 **61 个目录**处于同一运行时值依赖环内，互引目录对达 **108 组**。
2. **`scripts/web-layout.test.mjs` 仅守住了 `ui/` 与 `platform/` 两个隔离岛**：`ui/` 与 `platform/` 反向依赖为 0，`client/` 残留为 0；但守卫未覆盖循环依赖、`protocol/`/`daemon/`/`lib/`/`types/`/`widgets/` 的依赖方向、相对路径 `../` 越界、`hooks/` 单归属、纯 re-export barrel 文件（14 个），也不检查基线陈旧项（`sharedModules` 69 项中 33 项当前仅被 0–1 个 feature 导入）。
3. **传输与状态链高度集中在少数巨型模块并出现多源真相**：`daemon/daemon-connection.ts`（7,561 行 / 304 个成员方法 / 67 个短转发 RPC）是无分域窄 interface 的上帝具体类；`runtime/host-runtime.ts`（3,867 行 / 98 方法）跨域直连 `composer/`、`schedules/`、`git/`、`hosts/`、`devices/` 等；`runtime/directory-sync/`（`WorkspaceDirectoryReplica` 私有 `Map`）与 `useSessionStore`、`ReplicaCache`、`QueryClient` 并存多份状态副本。
4. **`web/src/daemon/index.ts`（953 行 `BySpaceApi`/`BySpaceConnection`）是生产零调用方的假设 seam**：仓库生产代码中无任何引用，仅由 2 个测试文件导入，属浅转发门面。
5. **类型债集中于单一根因**：`scripts/web-hygiene-baseline.json` 的 `typeAssertions`（73 文件 / 337 处，精确复核无漂移）中，生产代码仅占 **24 处（7.1%）**，测试代码占 **313 处（92.9%）**；其中因 `DaemonConnection` 缺乏窄 interface seam 而产生的假连接强转高达 **219 处（65.0%）**。`@ts-ignore`、`@ts-expect-error`、`as any` 全仓当前均为 **0**。
6. **Directory-backed `(serverId, cwd)` 键约定存在 2 处真实违规文件（3 处 queryKey）**：`web/src/git/use-branch-switcher.ts:116,147` 的 `branchSuggestions` 与 `stashList` 将 git 目录状态误绑 `workspaceId`；`web/src/command-center/workspace-file-search.ts:72` 同时把 `workspaceId` 与连接代次 `epoch` 塞入目录搜索键。

---

## 2. 可复现量化度量表

### 2.1 `web/src` 整体体量与关键目录桶

| 指标 | 数值 | 说明 |
| --- | ---: | --- |
| 顶层目录数（不含 `web/src` 根文件） | 75 | 票面写 72；根文件 2 个（29 行） |
| 生产文件 / 行数 | 1,355 / 260,672 | 含 `.ts`/`.tsx`（Node `split(/\r?\n/).length` 合计） |
| 测试文件 / 行数 | 668 / 144,429 | `*.test.*` / `*.spec.*` / `test/` |
| 跨目录边对数（去重） | 857 | 仅统计生产文件间边 |
| 跨目录 import/export 语句数 | 3,928 | 未解析项 10 条（png、css、`.aot.js`、`../../../package.json`） |
| 目录级 SCC（全量 import） | 1 个，含 **64** 目录 | 仅 11 个目录在环外（如 `ui`、`platform`、`protocol`、`highlight`、`constants`、`styles`、`assets`、`polyfills`、`storage`、`create-agent-preferences`、`test`） |
| 目录级 SCC（仅运行时值边） | 1 个，含 **61** 目录 | 剔除 `import type` 后仍保持巨型环 |
| 互引目录对（`A->B` 且 `B->A`） | 108 | 对全部 75 目录而言密度极高 |
| 文件级 SCC（`size >= 2`） | 14 个 | 最大环含 15 个文件 |
| 纯 re-export barrel `index.ts` | 14 | 违反 `docs/coding-standards.md`“禁止纯 re-export barrel” |

主要共享桶与核心层目录分布：

| 目录 | 生产文件 | 生产行数 | 测试文件 | 入向目录数 (inDirs) | 出向目录数 (outDirs) | 入向边数 | 出向边数 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `protocol` | 59 | 14,576 | 73 | 47 | 0 | 414 | 0 |
| `platform` | 19 | 726 | 3 | 42 | 0 | 193 | 0 |
| `ui` | 45 | 5,794 | 0 | 38 | 1 | 604 | 1 |
| `highlight` | 23 | 2,312 | 5 | 8 | 0 | 11 | 0 |
| `lib` | 16 | 937 | 8 | 28 | 1 | 86 | 1 |
| `types` | 6 | 3,110 | 7 | 21 | 6 | 82 | 11 |
| `daemon` | 20 | 11,036 | 10 | 29 | 2 | 86 | 27 |
| `runtime` | 28 | 8,996 | 17 | 35 | 20 | 151 | 82 |
| `stores` | 20 | 8,644 | 13 | 35 | 19 | 270 | 71 |
| `timeline` | 8 | 3,481 | 8 | 8 | 8 | 25 | 16 |
| `contexts` | 7 | 976 | 3 | 23 | 14 | 59 | 37 |
| `utils` | 24 | 2,566 | 16 | 37 | 18 | 208 | 41 |
| `hooks` | 32 | 4,016 | 13 | 34 | 27 | 187 | 88 |
| `components` | 45 | 4,364 | 8 | 26 | 17 | 114 | 70 |
| `widgets` | 47 | 4,589 | 15 | 36 | 20 | 236 | 74 |
| `screens` | 68 | 19,079 | 39 | 8 | 39 | 20 | 377 |
| `app` | 69 | 5,698 | 15 | 21 | 41 | 54 | 328 |
| `panels` | 37 | 6,958 | 13 | 10 | 38 | 34 | 198 |
| `composer` | 65 | 14,333 | 40 | 11 | 36 | 39 | 297 |
| `git` | 108 | 16,812 | 52 | 17 | 29 | 80 | 204 |
| `sidebar` | 49 | 7,759 | 25 | 13 | 29 | 33 | 205 |
| `settings` | 35 | 9,830 | 17 | 5 | 37 | 22 | 313 |

### 2.2 生产大文件 Top 20

| 排名 | 文件（相对 `web/src/`） | 行数 | 所属层/模块 |
| ---: | --- | ---: | --- |
| 1 | `protocol/messages.ts` | 7,775 | Wire schema 单一真相源 |
| 2 | `daemon/daemon-connection.ts` | 7,562 | Daemon 连接驱动（实测 `wc -l` 7,561 行，304 方法） |
| 3 | `i18n/resources/en.ts` | 4,101 | 英文文案词典 |
| 4 | `i18n/resources/zh-CN.ts` | 4,009 | 简体中文文案词典 |
| 5 | `screens/workspace/workspace-screen.tsx` | 3,887 | Workspace 主屏（76 `useCallback` / 31 `useMemo` / 12 `useEffect`） |
| 6 | `runtime/host-runtime.ts` | 3,868 | `HostRuntimeController` + `HostRuntimeStore`（98 方法） |
| 7 | `screens/new-workspace-screen.tsx` | 3,344 | 新建 Workspace 屏 |
| 8 | `stores/workspace-layout-actions.ts` | 2,406 | 分屏树与 Tab 布局纯操作集 |
| 9 | `composer/index.tsx` | 2,354 | Composer 主模块 |
| 10 | `types/stream.ts` | 2,321 | Stream 类型与消息归并逻辑混合 |
| 11 | `timeline/session-stream-reducers.ts` | 2,111 | Timeline 归并、重叠消解与队列刷新 |
| 12 | `panels/agent-panel.tsx` | 1,989 | Agent session 面板 |
| 13 | `stores/session-store.ts` | 1,946 | 全局 Zustand 会话状态 |
| 14 | `composer/agent-controls/index.tsx` | 1,908 | Agent controls |
| 15 | `git/diff-pane.tsx` | 1,882 | Diff 面板 |
| 16 | `agent-stream/view.tsx` | 1,867 | 对话流视图 |
| 17 | `file-explorer/file-explorer-pane.tsx` | 1,817 | Explorer sidebar 文件树面板 |
| 18 | `terminal/runtime/terminal-emulator-runtime.ts` | 1,679 | 终端仿真运行态 |
| 19 | `stores/workspace-layout-store.ts` | 1,674 | Workspace 布局持久化 store |
| 20 | `projects/project-settings-screen.tsx` | 1,642 | Project 设置屏 |

补充注记：第 21 位为 `runtime/replica-cache/index.ts`（1,522 行，含 ~800 行持久化 Zod schema）；测试文件 Top 5 为 `daemon/daemon-connection.test.ts`（6,229）、`timeline/session-stream-reducers.test.ts`（5,705）、`runtime/host-runtime.test.ts`（4,935）、`stores/workspace-layout-store.test.ts`（4,001）、`types/stream.test.ts`（2,285）。（注：此表与前表 `split(/\r?\n/).length` 计数一致，比 `wc -l` 多 1。）

### 2.3 互引目录对 Top 15 与代表性目录短环

| 互引目录对 `A <-> B` | `A -> B`（值边） | `B -> A`（值边） | 代表性边（各 1 例） |
| --- | ---: | ---: | --- |
| `app <-> stores` | 37 (35) | 1 (1) | `stores/navigation-active-workspace-store/index.ts -> app/host-route-browser.ts` |
| `composer <-> widgets` | 26 (23) | 1 (0) | `widgets/text-input/index.tsx -> composer/native-pasted-image.ts` (type) |
| `git <-> widgets` | 26 (24) | 1 (1) | `widgets/diff-stat.tsx -> git/file-header-presentation.ts` |
| `composer <-> stores` | 20 (17) | 3 (3) | `stores/draft-store/index.ts -> composer/outbox.ts` |
| `panels <-> stores` | 20 (19) | 3 (3) | `stores/navigation-active-workspace-store/navigation.ts -> panels/agent-attention.ts` |
| `app <-> settings` | 9 (9) | 11 (11) | `settings/appearance/appearance-preview.tsx -> app/theme-object.ts` |
| `stores <-> utils` | 10 (7) | 10 (3) | `utils/agent-snapshots.ts -> stores/session-store.ts` (type) |
| `git <-> sidebar` | 1 (1) | 18 (13) | `git/use-actions.tsx -> sidebar/workspace-archive-redirect.ts` |
| `sidebar <-> widgets` | 17 (15) | 2 (2) | `widgets/agent-status-dot.tsx -> sidebar/agent-state.ts` |
| `sidebar <-> stores` | 17 (11) | 1 (1) | `stores/session-store-hooks/index.ts -> sidebar/order-store.ts` |
| `hosts <-> runtime` | 13 (11) | 4 (3) | `runtime/connection-selection.ts -> hosts/connection-failure.ts` (type) |
| `panels <-> screens` | 2 (2) | 15 (11) | `panels/agent-panel.tsx -> screens/agent/agent-ready-screen-bottom-anchor.ts` |
| `panels <-> workspace-tabs` | 13 (8) | 4 (4) | `workspace-tabs/launcher/index.tsx -> panels/panel-manifest.ts` |
| `agent-stream <-> tool-calls` | 14 (12) | 2 (2) | `tool-calls/detail-level/grouping.ts -> agent-stream/turn-membership.ts` |
| `sidebar <-> utils` | 15 (12) | 1 (1) | `utils/workspace-agent-activity.ts -> sidebar/agent-state.ts` |

底层/共享目录代表性运行时值短环（仅值 import）：
- `lib -> widgets -> lib`
- `types -> hosts -> types`
- `runtime -> hosts -> runtime`
- `stores -> utils -> stores`
- `timeline -> stores -> timeline`
- `components -> app -> components`
- `hooks -> runtime -> hooks`
- `widgets -> sidebar -> widgets`
- `git -> widgets -> git`

### 2.4 文件级强连通分量 Top 10

| 排名 | 环大小 | 关键参与文件 |
| ---: | ---: | --- |
| 1 | 15 | `panels/register-panels.ts`、`panels/agent-panel.tsx`、`git/diff-pane.tsx`、`git/diff-document/*`、`review/compact-recipients.tsx`、`screens/workspace/workspace-tab-presentation.tsx`、`subagents/track.tsx`、`workspace-tabs/launcher/index.tsx` |
| 2 | 14 | `runtime/host-runtime.ts`、`runtime/directory-sync/*`、`hooks/use-aggregated-agents.ts`、`hooks/use-archive-agent.ts`、`data/push-router.ts`、`git/diff-order.ts`、`git/diff-tree.ts`、`git/use-diff-query.ts` |
| 3 | 12 | `git/forge.ts`、`git/forges/*`、`git/forge-url.ts`、`git/app-forge-module.ts`、`git/merge-capability.ts`、`git/pull-request-panel/{data,native-data}.ts` |
| 4 | 11 | `runtime/replica-cache/index.ts`、`stores/session-store.ts`、`timeline/session-stream-reducers.ts`、`timeline/viewed-timeline-sync.ts`、`types/agent-directory.ts`、`utils/{agent-snapshots,workspace-agent-activity,workspace-identity}.ts`、`subagents/*` |
| 5 | 10 | `agent-profiles/*` <-> `provider-selection/*` |
| 6 | 8 | `agent-stream/{bottom-anchor-controller,history-row-revision,layout,message-height-estimate,model,strategy-web,strategy,web-virtualization}.ts(x)` |
| 7 | 5 | `protocol/{agent-types,messages,provider-manifest}.ts`、`protocol/schedule/{rpc-schemas,types}.ts` |
| 8 | 4 | `composer/agent-controls/{index,mode-control,mode}.tsx` <-> `composer/provider-switch/controls.tsx` |
| 9 | 3 | `panels/{pane-context,panel-instance-attributes}.ts(x)` <-> `workspace-tabs/open-beside.ts` |
| 10 | 2 | `hosts/appearance.ts` <-> `types/host-connection.ts`（另有 4 组 2 文件环：`projects/icon-cache*`、`contexts/toast-api-context <-> widgets/toast-host`、`components/zoomable-viewport/*`、`composer/input/*`） |

### 2.5 `scripts/web-layout.test.mjs` 规则覆盖与盲区矩阵

| 规则类别 | 守卫现状 | 实测状态 / 盲区 |
| --- | --- | --- |
| `ui/`、`platform/` 不依赖 feature | 已守卫（L52–L70） | **实测 0 违规**；但正则 `SPECIFIER` 仅匹配 `@/...`，未检查 `../` 相对越界 |
| 禁用 `client/` 目录与 `@/client` | 已守卫（L72–L94） | **实测 0 违规** |
| 统一 `@/` 别名、禁 `~/` | 已守卫（L96–L117） | 已覆盖 `vite.config.ts` / `tsconfig.json` |
| `components.json` 指向 `@/ui` | 已守卫（L119–L129） | 已覆盖 |
| `<Spinner />`、`<Button>`、语义色、禁第二 Sonner | 已守卫（L175–L225） | 存量豁免：`RAW_BUTTON_EXEMPT` 26 项，`PALETTE_STATUS_EXEMPT` 14 项 |
| 禁新增 JSDOM / `@testing-library/react` | 已守卫（L227–L295） | 存量豁免：`JSDOM_TEST_EXEMPT` **40 个**文件（占 668 个测试的 6.0%） |
| `eslintDisable` / `typeAssertions` / `destructiveButtons` 基线 | 已守卫（L305–L341, L439–L479） | 仅防增长，**不提示已缩减/陈旧基线**；`typeAssertions` 只查 `as unknown as` 与 `as never` |
| `protocolSchemaExports` 基线 | 已守卫（L343–L353） | 仅防 `export const *Schema =` 新增，未与 R3 讨论的本地 Zod 平行副本对账 |
| `components/` 与 `utils/` 单归属 | 已守卫（L355–L437） | 盲区 1：`SHARED_BUCKET_DIRS` **遗漏 `hooks/`**（32 生产文件中 9 个 `<2` feature 引用）；盲区 2：`sharedModules` 基线 **69 项中有 33 项（47.8%）** `<2` feature |
| 依赖方向：`protocol/`、`daemon/`、`highlight/`、`lib/`、`types/`、`widgets/` | **无守卫** | 实测逆向引用：`daemon->i18n` (1 type)、`lib->widgets` (1)、`types->feature` (5)、`widgets->feature` (34) |
| 目录/文件循环依赖 | **无守卫** | 实测 64 目录巨型 SCC、14 个文件级 SCC |
| 纯 re-export barrel `index.ts` | **无守卫** | 实测 **14 个**纯 re-export barrel |
| 扫描扩展名 | 仅 `.ts`/`.tsx`（L40） | `.js`/`.jsx`/`.mjs`/`.mts`/`.cts` 不被扫描 |

### 2.6 `scripts/web-hygiene-baseline.json` 根因分布表

基线精确复核：`typeAssertions` 共 **73 文件 / 337 处**（`actualDiffs: []`）；`@ts-ignore`、`@ts-expect-error`、`as any` 全仓实测均为 **0**。基线外单步强转（`as <Ident>`，不含 `as const`/`unknown`/`never`/`any`）正则粗计：生产 **673 处**、测试 **920 处**。

#### (a) `typeAssertions` 生产 vs 测试分布

| 范围 | 文件数 | 处数 | 占比 |
| --- | ---: | ---: | ---: |
| 生产代码（非 `*.test.*`/`*.spec.*`） | 17 | 24 | 7.1% |
| 测试代码 | 56 | 313 | 92.9% |
| **合计** | **73** | **337** | **100.0%** |

#### (b) `typeAssertions` 按根因分类（全量 337 处）

| 归属 | 根因分类 | 处数 | 占总量 | 代表位置 |
| --- | --- | ---: | ---: | --- |
| 测试 | `DaemonConnection` 巨型类假对象/null 强转 | **219** | **65.0%** | `runtime/host-runtime.test.ts`（126 `DaemonConnection` + 13 `FakeDaemonConnection` + 1 `{}` = 140 处）、`contexts/use-agent-initialization.test.ts`（13）、`app/workspace-shortcut-targets-subscriber.test.tsx`（5）、`composer/diff-stat-pill.test.tsx`（1）等 |
| 测试 | DOM / 浏览器 / xterm 平台 stand-in 假对象 | 41 | 12.2% | `terminal/runtime/terminal-emulator-runtime.test.ts`（14）、`agent-stream/strategy-web.test.tsx`（1）、`attachments/web/indexeddb-attachment-store.test.ts`（1） |
| 测试 | 其余局部 mock / TFunction / partial fixture | 29 | 8.6% | `settings/chief-memory.test.ts`、`settings/chief-routing-section.test.tsx` |
| 测试 | git / diff 局部测试数据 | 13 | 3.9% | `git/actions-store.test.ts`（7 处 `sessions[string]`；另 2 处 `DaemonConnection` 已计入首行）、`git/diff-document/paint.test.ts`（5 处 `CanvasRenderingContext2D` 模拟对象） |
| 测试 | store / domain partial payload | 9 | 2.7% | `stores/session-store.test.ts`（3）、`stores/navigation-active-workspace-store/navigation.test.ts`（2） |
| 测试 | `directory-sync` / `routed-transport` 协议回调 | 2 | 0.6% | `runtime/directory-sync/index.test.ts:57` |
| 生产 | DOM / `@dnd-kit` ref / `EventTarget` 适配 | 8 | 2.4% | `widgets/sortable-inline-list.tsx:96-98`、`screens/workspace/{explorer-sidebar-tab-rail.tsx:97,split-container-pane-focus.ts:11,workspace-desktop-tabs-row.tsx:718}`、`attachments/use-workspace-file-drag-source.ts:16`、`terminal/drop/terminal-file-drop.ts:20` |
| 生产 | Provider 图标 React 组件类型不齐 | 5 | 1.5% | `widgets/provider-icons.ts:20-25` |
| 生产 | Panel 注册表 discriminated union 泛型擦除 | 4 | 1.2% | `panels/panel-manifest.ts:93,102`、`panels/panel-registry.ts:98`、`screens/workspace/workspace-tab-presentation.tsx:67` |
| 生产 | WS/RPC 泛型分发与 `WebSocket` 属性袋 | 2 | 0.6% | `daemon/daemon-connection.ts:2587`、`daemon/daemon-connection-websocket-transport.ts:166` |
| 生产 | 遗留 RN/Expo Typed Route `Href` 形状 | 2 | 0.6% | `app/use-active-worktree-new-action.ts:27`、`app/use-global-new-workspace-action.ts:17` |
| 生产 | Zod schema 与手写接口字段漂移强行桥接 | 1 | 0.3% | `hosts/appearance.ts:42`（schema 含 `nullable()`，接口为 `icon?: string`） |
| 生产 | `contract` 测试夹具放在非 `.test.ts` 文件 | 1 | 0.3% | `runtime/replica-cache/row-store.contract.ts:117` |
| 生产 | `permissions` 类型收窄不足 | 1 | 0.3% | `devices/connected-hosts-section.tsx:33` |

注：`runtime/directory-sync/index.test.ts` 共 31 处，其中 **30 处**为 `as unknown as DaemonConnection`（已归入首行），仅 `:57` 为回调签名强转；`agent-replica.test.ts`（9）、`agent-directory-sync.test.ts`（8）、`workspace-replica.test.ts`（6）中绝大部分亦归入首行（`test-daemon-connection-mock`: 219 处）。

#### (c) `eslintDisable`（5 文件 / 5 处）

| 文件:行 | 规则 | 分类 |
| --- | --- | --- |
| `web/src/app/app-chrome.tsx:76` | `react-hooks/exhaustive-deps` | 生产 effect 依赖豁免（`[openMobile]`） |
| `web/src/composer/input/input.tsx:434` | `react-hooks/exhaustive-deps` | 生产 effect 依赖豁免（`[autoFocus, autoFocusKey]`） |
| `web/src/settings/appearance/appearance-section.tsx:419` | `react-hooks/exhaustive-deps` | 生产 effect 依赖豁免（`[value]`） |
| `web/src/protocol/agent-attention-notification.ts:90` | `no-control-regex` | 合理静态抑制（控制字符清理正则） |
| `web/src/push-notifications/service-worker.test.ts:44` | `no-new-func` | 合理测试抑制（模拟 SW 全局加载） |

#### (d) `protocolSchemaExports` 概览（与 `#359` 互参，不重复字段明细）

基线共 **25 文件 / 99 个导出**：其中 `web/src/protocol/` 下占 **90 个**（集中在 `byspace-config-schema.ts`、`mcp-hub/rpc-schemas.ts`、`schedule/{rpc-schemas,types}.ts`、`tunnels.ts`、`binary-frames/*` 等），非 `protocol/` 目录仅 **9 个**（`stores/` 3、`panels/` 2、`create-agent-preferences/` 1、`sidebar-nav/` 1、`sidebar/` 1、`types/` 1）。此外 `web/src/runtime/replica-cache/index.ts` 文件内部另有未导出的 ~800 行持久化 Zod schema 与 wire schema 平行维护。

### 2.7 `web/e2e/` 轻量盘点

- `web/e2e/` 共 373 个文件，含 **237 个 spec**（`browser/` 236 个，`native-jobs/` 1 个），`browser/` 中共 **816 条 `test(`**。
- `web/e2e/support/fixtures.ts` 的 `daemonTest` 为每个 worker 启动**真实 Go daemon**（`startE2EWorker`），236 个 spec 中 231 个接入 `support/helpers` 或 `support/fixtures`；其中：
  - **218 个**常规 spec 跑在 `Desktop Chrome` + 真实 Go worker daemon（其中约 **27 个**局部使用 `routeWebSocket` / fake daemon 注入异常帧或断连场景，约 40 个含 `addInitScript` 或 `page.route`）。
  - **18 个** `*.real.spec.ts` 覆盖真实 provider / relay 端到端链路。
- **明显缺口**：`web/playwright.config.ts:46-64` 仅定义 `browser`、`real-provider`、`relay-deployment` 三个 `Desktop Chrome` project，**无独立 compact/mobile 设备 project**（仅约 58 个 spec 在文件内按 `390`/`375`/`mobile`/`compact` 切视口）；`web/src` 仍保留 40 个存量 JSDOM / RTL 测试。

---

## 3. 核心数据流与目录耦合图

### 3.1 传输与状态核心数据流

```mermaid
flowchart LR
  WS["WebSocket / Relay E2EE / Routed 0x40"] --> DC["DaemonConnection\n(7,561 行 / 304 方法)"]
  DC -->|"on('agent_stream' / ...)\n无窄 interface seam"| HRC["HostRuntimeController\n(host-runtime.ts)"]
  HRC --> HRS["HostRuntimeStore\n(host-runtime.ts, 98 方法)"]
  HRS --> DS["DirectorySync\n(directory-sync/index.ts)"]
  DS <-->|"read / commit"| RC["ReplicaCache\n(replica-cache/index.ts)"]
  DS --> WDR["WorkspaceDirectoryReplica\n(私有 workspaces/projects Map)"]
  DS --> ASP["AgentStoreProjection\n(internal/agent-store.ts)"]
  WDR -->|"双写镜像"| SS["useSessionStore\n(session-store.ts, 1,946 行)"]
  ASP -->|"直接写入"| SS
  HRS -->|"直连副作用"| QC["QueryClient\n(git / schedules / push-router)"]
  HRS -->|"队列排空"| CMP["composer/actions + outbox"]
  DC -->|"SessionProvider 订阅"| SC["session-context.tsx\n(含死代码残留)"]
  SC --> VTO["ViewedTimelineOwner\n(viewed-timeline-sync.ts)"]
  VTO <-->|"桥接引用塞入 store"| SS
  VTO --> SSR["session-stream-reducers.ts\n(2,111 行)"]
  SSR <--> TS["types/stream.ts\n(2,321 行，含解析逻辑)"]
  SS --> UI["workspace-screen.tsx (3,887 行)\n& agent-panel.tsx (1,989 行)"]
  QC --> UI
```

### 3.2 关键目录反向依赖与环示意图

```mermaid
flowchart TD
  subgraph ISOLATED["已守卫隔离层 (0 违规)"]
    UI["ui/"]
    PL["platform/"]
  end
  PROTO["protocol/ (出向 0)"]
  DMN["daemon/"]
  I18N["i18n/"]
  LIB["lib/"]
  WDG["widgets/"]
  TYP["types/"]
  HST["hosts/"]
  RT["runtime/"]
  HK["hooks/"]
  CTX["contexts/"]
  STR["stores/"]
  UTL["utils/"]
  TL["timeline/"]
  CMP["composer/"]
  APP["app/"]
  PNL["panels/"]
  SCR["screens/"]

  DMN -.->|"type: SupportedLocale"| I18N
  LIB -->|"value: autocomplete-utils"| WDG
  WDG -->|"34 条反向边"| RT
  WDG -->|"34 条反向边"| STR
  WDG -->|"34 条反向边"| CMP
  TYP -->|"value"| HST
  TYP -->|"value: parsers/blocks"| PNL
  RT -->|"hooks/use-archive-agent"| HK
  RT -->|"contexts/session-workspace-upserts"| CTX
  HK -->|"value"| RT
  STR -->|"value: host-route-browser"| APP
  STR -->|"value: agent-attention"| PNL
  STR -->|"value: outbox"| CMP
  CMP -->|"value"| STR
  UTL -.->|"type: session-store"| STR
  STR -->|"value"| UTL
  TL -->|"value: useSessionStore"| STR
  TL -->|"value: useCreateFlowStore"| CMP
  APP -->|"value"| SCR
  SCR -->|"value"| PNL
  PNL -->|"value"| SCR
```

---

## 4. 分级证据清单

### P0 级（结构性瓶颈 / 放大维护与测试成本）

#### F-01：`DaemonConnection` 上帝具体类缺乏分域窄 interface seam，直接制造 65% 的存量类型债
- **位置**：`web/src/daemon/daemon-connection.ts:1359-7561`（类体 304 个非重载成员方法：235 public / 69 private，33 个私有状态字段；67 个 `<=15` 行公开方法仅转发 `sendCorrelated*`/`sendSessionMessage`/`sendRequest`）
- **复现命令**：
  `rg -n "^export class DaemonConnection\b" web/src/daemon/daemon-connection.ts` 及附录脚本统计 brace-depth-1 成员与 `host-runtime.test.ts` 中 `as unknown as DaemonConnection`（126 处）
- **现象**：单一具体类混合 11 个领域（按方法名前缀粗分命中 274 处、另有 26 个未归类辅助方法如 `handleSessionMessage`/`deliverSessionMessage`/`toEvent`，合计 300 处；其余 4 处为多行签名或 getter/setter 差异）：Transport/Connect/Auth 73、Git/Checkout/Forge/PR/Stash 52、Agents/Timeline/Skills/Permissions 35、Projects/Workspaces/Recovery 32、Providers/Config/Usage/Chief/Schedule 28、Files/Upload/Download/Image 13、Connected Hosts/Routes 12、Terminals 11、MCP Server/Hub 10、Tunnels 5、Trace/Metrics 3。全仓 `web-hygiene-baseline.json` 中 **219 / 337（65.0%）** 处 `typeAssertions` 是为了在测试里将 partial stub 或 `null` 强转为 `DaemonConnection`。此外 L2 反向 `import type { SupportedLocale } from "@/i18n/locales"`，L2587 仍留 `as unknown as CorrelatedResponsePayload<TResponseType>`。
- **影响维度**：维护 / 正确性（测试与生产耦合真实具体类，新增字段需同步修 200+ 处假对象）
- **分类**：`真实债务`
- **建议目标 seam**：保留内部传输驱动（socket/reconnect/liveness/binary mux/correlated RPC），对外按消费域拆出深而窄的 `interface` adapter（例如 `DirectoryTransport`、`TimelineTransport`、`CheckoutTransport`、`HostLinkTransport`、`AgentCommandTransport`、`McpTransport`）；迁移期间 `DaemonConnection` 同时满足这些 interface，测试仅构造对应窄 fake，可直接消灭 ~200 处 `typeAssertions`。
- **迁移风险与规模**：**高风险 / 大规模**（涉及 29 个入向目录、86 条入向边与大量测试夹具；适合分域渐进迁移）。

#### F-02：目录级 64 节点巨型 SCC 环与 `scripts/web-layout.test.mjs` 守卫盲区
- **位置**：`scripts/web-layout.test.mjs:34-480`、`web/src/{lib,types,widgets,runtime,stores,timeline,hooks,components,utils}/**`
- **复现命令**：运行附录节点图分析脚本（基于 `web/src` 全部生产 `.ts`/`.tsx` 静态/动态/re-export import 解析 + Tarjan SCC）
- **现象**：除 `ui/`、`platform/`、`protocol/`、`highlight/` 少数节点外，64 个目录（纯运行时值边 61 个目录）坍缩为单个强连通分量；108 组目录互引，14 个文件级 SCC（最大 15 文件）。具体逆向实锤：
  - `web/src/lib/use-autocomplete.ts:6` → `@/widgets/autocomplete-utils`
  - `web/src/types/stream.ts:3-5` → `@/attachments/types`、`../tool-calls/tool-call-parsers`、`@/panels/split-markdown-blocks`
  - `web/src/types/host-connection.ts` ↔ `web/src/hosts/appearance.ts`（2 文件值环）
  - `web/src/types/agent-directory.ts` → `@/stores/session-store` (type)
  - `web/src/widgets/` 存在 **34 条**反向依赖 feature/runtime/stores/contexts 的边（如 `widgets/host-status-dot.tsx:2` → `runtime/host-runtime`、`widgets/agent-status-dot.tsx:2` → `sidebar/agent-state`、`widgets/diff-stat.tsx:3` → `git/file-header-presentation`、`widgets/resize-handle-sizes.ts:1` → `stores/workspace-layout-constants`、`widgets/shortcut.tsx:2` → `keyboard/availability`、`widgets/status-ring.tsx:6` → `sidebar/status-visuals`、`widgets/highlighted-code-block.tsx:12` → `markdown/render`）
  - `scripts/web-layout.test.mjs` 未守卫：相对路径 `../` 越界、`.js/.mjs` 文件、`hooks/` 归属、循环依赖、分层方向、barrel 文件及基线陈旧项。
- **影响维度**：维护 / 正确性（模块初始化顺序脆弱，局部改动难评估波及面，locality 差）
- **分类**：`真实债务`
- **建议目标 seam**：建立可执行的分层 DAG 基线（例如 `protocol/types/lib` → `daemon` → `runtime/stores` → `features` → `panels/screens/app`），把跨层纯数据/策略下沉或经注入传递，先以 ratchet 基线锁住现有环与反向边不再新增，再逐条切环。
- **迁移风险与规模**：**中风险 / 中大规模**（新增守卫本身低风险；清偿 64 目录环需分批执行）。

#### F-03：`HostRuntimeStore` 跨域神模块与 `DirectorySync` 多源真相镜像
- **位置**：
  - `web/src/runtime/host-runtime.ts:1-100,891-2242,2243-3618`（3,867 行 / 98 方法 / 28 个私有状态容器）
  - `web/src/runtime/directory-sync/index.ts:111-914`（L889 直接 `useSessionStore.subscribe`）
  - `web/src/runtime/directory-sync/workspace-replica.ts:36-247`（私有 `workspaces`/`projects`/`workspaceIdsByProject` 三个 `Map`，每次变更又调用 `useSessionStore.getState().{setWorkspaces,mergeWorkspaces,removeWorkspace,upsertProject,removeProject}` 双写镜像）
  - `web/src/runtime/directory-sync/agent-replica.ts:3-12` 与 `web/src/runtime/directory-sync/internal/agent-store.ts:1-219`（直接反向导入 `@/hooks/use-archive-agent`、`@/contexts/session-workspace-upserts`、`@/data/query-client`、`@/stores/draft-store`、`@/utils/agent-initialization`）
- **复现命令**：
  `rg -n "useSessionStore|useWorkspaceLayoutStore|usePanelStore" web/src/runtime --glob "!*.test.*"`（51 处命中）
- **现象**：同一 host 的 Workspace / Project / Agent directory 事实同时存在于 **4 个位置**：`ReplicaCache`（持久化存储）、`WorkspaceDirectoryReplica` 私有 `Map`、`useSessionStore.sessions[serverId]`、`QueryClient`（派生/推送查询如 git/schedules）；`HostRuntimeStore` 还直接耦合了 `composer/actions`、`composer/outbox`、`composer/provider-switch/store`、`composer/track-outbox-send`、`composer/submission/writer`、`schedules/aggregated-schedules`、`git/query-keys`、`data/push-router`、`projects/icon-cache`、`push-notifications`、`hosts/legacy-registry-notice`、`devices/device-key-store`。
- **影响维度**：正确性 / 性能 / 维护（`reconcileServerId` L2568 需手工协调 8 个 Map/cache/store 的重键；双写镜像容易因部分更新路径绕过 `DirectorySync` 而漂移；反向依赖导致 `runtime/` 陷入 14 文件 SCC）
- **分类**：`真实债务`
- **建议目标 seam**：将 `HostRuntimeStore` 拆为“主机注册表与连接探测调度”深模块，对外暴露事件/状态回调端口；队列排空、query 失效、归档撤销抑制、draft 清理等业务副作用改由上层订阅者注入 adapter 处理，消除 `runtime -> hooks/contexts/composer/schedules/git` 反向依赖；并明确 directory 唯一内存真相（由 `DirectorySync` 持有并通过单一订阅快照投射给 UI，而非双份 `Map` 同步写）。
- **迁移风险与规模**：**高风险 / 大规模**（涉及冷启动、断线重连、`reconcileServerId` 与多 host 并发语义）。

---

### P1 级（键约定违规 / 死门面 / 耦合与泄漏热点）

#### F-04：`use-branch-switcher.ts` 将 directory-backed Git 查询误绑 `workspaceId`
- **位置**：`web/src/git/use-branch-switcher.ts:105-116`（`branchSuggestions`）、`:146-155`（`stashList`）
- **复现命令**：`rg -n "stashList|branchSuggestions" web/src --glob "!*.test.*"`
- **现象**：`operations.getBranchSuggestions(200)` 与 `connection.stashList(cwd, ...)` 均以 `workspaceDirectory`（即 `cwd`）作为查询对象，但 queryKey 分别使用 `["branchSuggestions", normalizedServerId, normalizedWorkspaceId]` 与 `["stashList", normalizedServerId, normalizedWorkspaceId]`。L105–106 注释称“opaque workspace id 仅用于 query cache identity”，直接违背 `docs/architecture.md` 的 directory-backed `(serverId, cwd)` 约定。同时 `invalidateCheckoutGitQueriesForConnection`（`web/src/git/query-keys.ts:49-74`）与 `invalidateCheckoutGitQueriesForServer`（`:79-95`）均**未覆盖**这两个 key，重连或他处切分支不会自动失效。
- **影响维度**：正确性 / 维护（同 `cwd` 不同 workspace 视图缓存分叉、切分支后重连易留陈旧分支/stash 列表）
- **分类**：`真实债务`
- **建议目标 seam**：在 `web/src/git/query-keys.ts` 中统一新增 `checkoutBranchSuggestionsQueryKey(serverId, cwd)` 与 `checkoutStashListQueryKey(serverId, cwd)`，纳入 `invalidateCheckoutGitQueriesForConnection` 与 `invalidateCheckoutGitQueriesForServer`。
- **迁移风险与规模**：**低风险 / 小规模**（单文件主改，补单测验证同 `cwd` 共享与失效覆盖）。

#### F-05：`workspace-file-search.ts` 将 `workspaceId` 与连接代次 `epoch` 塞入目录搜索 queryKey
- **位置**：`web/src/command-center/workspace-file-search.ts:71-78`
- **复现命令**：`rg -n "command-center-files" web/src`
- **现象**：`connection.getDirectorySuggestions({ cwd, query, ... })` 查询的是 directory-backed 文件清单，但 `queryKey: ["command-center-files", serverId, workspaceId, cwd, epoch, query]` 同时混入 `workspaceId` 与连接代次 `epoch`。这既违背 `docs/architecture.md`“directory-backed 仅以 `(serverId, cwd)` 建键”，又违反 `docs/coding-standards.md`“A fetched-data query key never includes the host connection status”（重连时 `epoch` 改变导致丢弃已有结果并重建查询键）。（文件内 L107–115 再手工过滤 `sameWorkspace` 与 `sameSource`。）
- **影响维度**：正确性 / 性能（重连闪烁、跨同 `cwd` workspace 无法共享结果）
- **分类**：`真实债务`
- **建议目标 seam**：键收敛为 `["command-center-files", serverId, cwd, query]`，若需隔离跨 workspace 切换时的旧显示态，在 UI 渲染侧按当前 `cwd` 校验或用 `keepPreviousData` 门控，不把 `epoch`/`workspaceId` 放入 queryKey。
- **迁移风险与规模**：**低风险 / 小规模**（需对照 `command-center` 现有 E2E 确认切 workspace 时不闪现旧文件）。

#### F-06：`web/src/daemon/index.ts`（`BySpaceApi`/`BySpaceConnection`）是生产零调用方的假设 seam
- **位置**：`web/src/daemon/index.ts:1-953`（尤其是 `BySpaceApi` L480、`BySpaceConnection` L490、`createBySpaceConnection` L497、`createBySpaceApi` L511）
- **复现命令**：`rg -n "createBySpaceConnection|createBySpaceApi|BySpaceApi|BySpaceConnection" web/ internal/ workers/ scripts/ --glob "!*.md"`
- **现象**：除自身文件外，全仓生产代码 **0 处调用**，仅被 `web/src/daemon/index.test.ts` 与 `web/src/daemon/connection.test.ts` 引用。`createBySpaceApi` 内部大量方法（如 `projects.list`、`workspaces.list`、`agents.list`、`providers.*`、`config.*`、`chief.*`）只是对 `DaemonConnection` 的 1–3 行直通转发，未通过 `codebase-design` 的删除测试。
- **影响维度**：维护（953 行平行类型别名与转发代码与 `DaemonConnection` 双重维护，误导新贡献者以为存在第二个稳定入口）
- **分类**：`真实债务`（注：`docs/architecture.md` 提及未来插件表面/子进程借用该 facade，但当前代码仓已无插件运行时消费者）
- **建议目标 seam**：在 `#367` 中明确决策：若短期无外部插件消费者则删除并直接复用 F-01 拆分后的窄 `interface`；若需保留对外 SDK 合同则将其独立出内部 `web/src/daemon/` 并以真消费者验证。
- **迁移风险与规模**：**低风险 / 小规模**（仅需迁出或删除 2 个测试里的引用及同步 `docs/architecture.md`）。

#### F-07：`session-context.tsx` 残留大量死代码，且 `ViewedTimelineUiBridge` 注入 Zustand store
- **位置**：
  - `web/src/contexts/session-context.tsx:113`（未使用 `_sessionStateTimeoutRef`）
  - `web/src/contexts/session-context.tsx:181`（已退役注释 `// Voice session registration is retired (issue 025 C8).`）
  - `web/src/contexts/session-context.tsx:312-318`（完全空的 `if (event.type === "turn_started" || ...) {}` 语句块）
  - `web/src/contexts/session-context.tsx:460-465`（`useEffect` 依赖数组保留未使用的 `setIsPlayingAudio`、`setAgentStreamTail`、`setAgentStreamHead`、`clearAgentStreamHead`、`setAgents`）
  - `web/src/contexts/session-context.tsx:473-585`（8 个 `_` 前缀未使用 `useCallback`：`_cancelAgentRun`、`_deleteAgent`、`_archiveAgent`、`_restartServer`、`_setAgentMode`、`_setAgentModel`、`_setAgentThinkingOption`、`_respondToPermission`）
  - `web/src/stores/session-store.ts:398,476,661,840-850`（把可变 imperative 实例 `viewedTimelineSync: ViewedTimelineUiBridge` 存进全局 Zustand store）
- **复现命令**：`rg -n "setViewedTimelineSync|viewedTimelineSync" web/src --glob "!*.test.*"` 及 `rg -n "turn_canceled|const _|Voice session registration" web/src/contexts/session-context.tsx`
- **现象**：`SessionProvider` 已退化为副作用挂载壳（`return children`），但仍残留 110+ 行死回调与无效依赖；同时将 `ViewedTimelineOwner` 挂载到 `useSessionStore`，使 `workspace-screen.tsx:1704` 与 `panels/agent-panel.tsx:856` 通过 Zustand 选择器获取 imperative controller，把渲染树 mount 顺序与同步生命周期耦合在一起（`session-context.tsx:289-299` 的清理会置空全局引用）。
- **影响维度**：正确性 / 维护（读代码易误判哪些 action 仍走 Context；重挂载/多标签切换存在短窗口 `null` bridge）
- **分类**：`真实债务`
- **建议目标 seam**：清理 `session-context.tsx` 死代码与空依赖；将 `ViewedTimelineOwner` 生命周期上收至 `HostRuntimeStore`（按 `serverId` 唯一持有，与 `DirectorySync`、`TimelineReplica` 同寿），消除“把命令式 owner 塞进 Zustand”的迂回设计。
- **迁移风险与规模**：**低至中风险 / 小中规模**（死代码删除极低风险；owner 上收需回归 `viewed-agent-timelines` E2E）。

#### F-08：`types/stream.ts` 混入业务解析逻辑，且 `timeline/` 反向依赖多个全局 store
- **位置**：
  - `web/src/types/stream.ts:1-5`（共 2,320 行；L4 值导入 `../tool-calls/tool-call-parsers`，L5 值导入 `@/panels/split-markdown-blocks`，L3 导入 `@/attachments/types`）
  - `web/src/timeline/session-stream-reducers.ts:3,2043`（2,110 行；直接导入 `useSessionStore`）
  - `web/src/timeline/viewed-timeline-sync.ts:9,13,15,253`（直接导入 `useSessionStore`、`useCreateFlowStore`、`getSendingOptimisticMessageIds`）
  - `web/src/utils/agent-snapshots.ts:9`（反向导入 `stores/session-store` 的 `Agent` 类型）
- **复现命令**：`rg -n "useCreateFlowStore|useSessionStore" web/src/timeline --glob "!*.test.*"`
- **现象**：`types/stream.ts` 名为纯类型目录，实际承担 ID 生成、规范流合并（`replaceWithCanonicalStream`）、工具参数解析与 Markdown 拆块；`timeline/` 直接读写 `useSessionStore` 与 `useCreateFlowStore`，与 `stores/` 构成双向环（11 文件 SCC 的核心节点）。
- **影响维度**：维护 / 可测性（纯归约逻辑与全局状态单例耦合，单测需初始化或 mock 全局 store）
- **分类**：`真实债务`
- **建议目标 seam**：将 `types/stream.ts` 中的运行逻辑迁至 `timeline/`（或领域归属模块），使 `types/` 退回纯类型层；`createSessionAgentStreamReducerQueue` 与 `finalizeProcessedTimeline` 改为纯回调端口注入，由调用方（`runtime/` 或 `session-context`）接入 `useSessionStore` 与 `useCreateFlowStore`。
- **迁移风险与规模**：**中风险 / 中大规模**（涉及 `types/stream.test.ts` 2,285 行与 `session-stream-reducers.test.ts` 5,705 行导入路径同步）。

#### F-09：`workspace-screen.tsx`、`workspace-layout-actions.ts` 与路由 store 存在重度耦合
- **位置**：
  - `web/src/screens/workspace/workspace-screen.tsx:1-3886`（76 `useCallback` / 31 `useMemo` / 12 `useEffect` / 6 `useSessionStore`，L1725–L1743 直接调用 `getHostRuntimeStore().prepareAgentTimeline` 与 `viewedTimelineSync.replaceVisibleAgentIds`）
  - `web/src/stores/navigation-active-workspace-store/index.ts:19,106`（反向导入 `@/app/host-route-browser`，且 L106 模块加载时执行 `void hydrateLastWorkspaceSelection()`）
  - `web/src/stores/navigation-active-workspace-store/navigation.ts:2`（反向导入 `@/panels/agent-attention`）
  - `web/src/stores/workspace-layout-actions.ts:1-2405`（2,405 行分屏与 tab 操作集，混入 `workspace-tabs/*` 与 `panels/panel-manifest`）
- **复现命令**：`rg -n "host-route-browser|agent-attention" web/src/stores`
- **现象**：路由选择 store 直接依赖 `app/` 浏览器地址栏清理函数与 `panels/` 注意力选择算法，并在模块导入阶段发起异步 storage 读取，不利于纯测试与启动顺序控制；`workspace-screen.tsx` 接近 3,900 行，把路由焦点、紧凑预览、timeline 可见性注册、tab 排布、命令快捷键、header 动作揉在一个 memo 组件内。
- **影响维度**：正确性 / 维护（易违反 `docs/routing.md` 中“被覆盖的 workspace 不得导航或覆盖 remembered workspace”的不变式）
- **分类**：`真实债务`
- **建议目标 seam**：把 `stripHostWorkspaceRouteEchoSearchFromBrowserUrlAfterCommit` 经 `navigateToRoute` adapter 注入；将 `pickAttentionAgent` 下沉至 `workspace-tabs/` 或注入 `NavigateToWorkspaceDeps`；模块顶层去掉自动 `hydrateLastWorkspaceSelection()`，改由 `app/` 启动入口显式调用；按职责拆出 `workspace-screen.tsx` 中的 timeline 可见性协调与 compact preview 子模块。
- **迁移风险与规模**：**中风险 / 中大规模**（须回归 `docs/routing.md` 冷启动恢复与 `workspace-layer` 覆盖测试）。

---

### P2 级（堆叠债 / 零散类型债 / 无生产引用遗留）

#### F-10：`components/`、`utils/`、`hooks/` 共享桶堆叠债与重复工具函数
- **位置**：
  - `scripts/web-hygiene-baseline.json` `sharedModules`（69 项中 33 项当前被 `<2` 个 feature 导入：如 `components/file-drop/*` 5 项、`components/rewind/*` 5 项、`components/icons/*` 12 项、`components/zoomable-viewport/*` 3 项、`components/settings/headings/{settings-group,settings-info-tip}.tsx`、`components/worktree-setup-callout-policy.ts`、`components/import-session-sheet-view-model.ts`、`utils/prepare-workspace-tab.ts`、`utils/workspace-directory.ts`、`utils/navigate-to-agent/resolve.ts`）
  - `web/src/hooks/`（32 生产文件不在 `SHARED_BUCKET_DIRS` 内，其中 9 项被 `<2` 个 feature 导入，例如 `hooks/agent-commands-query.ts`、`hooks/agent-history-query-key.ts`、`hooks/open-project.ts`、`hooks/use-open-project.ts`、`hooks/app-activity-tracker.ts`）
  - `normalizeCwd` 三处重复实现：`web/src/attachments/workspace-attachments-store.ts:46`、`web/src/git/working-diff-comparison/state.ts:20`、`web/src/review/store.ts:75`
  - 14 个纯 re-export barrel `index.ts`（如 `review/index.ts`、`agent-profiles/index.ts`、`highlight/index.ts`、`subagents/index.ts`、`widgets/drag-reorder/index.ts`）
- **复现命令**：运行附录汇总脚本及 `rg -n "function normalizeCwd\b" web/src`
- **现象**：共享目录沉淀了大量仅单一 feature 或无人直接引用的模块；`hooks/` 绕过了 `web-layout.test.mjs` 的共享桶检查；`docs/coding-standards.md` 禁止纯 re-export barrel，但缺少 CI 守卫。
- **影响维度**：维护（查找归属困难、容易产生重复 helper 和隐式循环引用）
- **分类**：`真实债务`
- **建议目标 seam**：将 `hooks/` 纳入 `web-layout.test.mjs` 守卫并增加 stale-baseline 提醒；提取 `lib/path.ts` 收敛 `normalizeCwd`；随日常改动逐步将单归属模块迁回对应 feature 目录。
- **迁移风险与规模**：**低风险 / 中等规模**（机械性搬迁，可分批完成）。

#### F-11：生产代码 24 处 `typeAssertions` 与 3 处 `exhaustive-deps` 抑制
- **位置**：完整 24 处清单见 §2.6(b)；典型项包括：
  - `web/src/hosts/appearance.ts:38-42`（Zod schema `icon: z.string().nullable().optional()` 与手写接口 `HostAppearance.icon?: string` 不一致，违背 `z.infer<typeof schema>` 规范）
  - `web/src/app/use-active-worktree-new-action.ts:27`、`web/src/app/use-global-new-workspace-action.ts:17`（遗留 Expo Router `Href` 类型 `as never`）
  - `web/src/widgets/provider-icons.ts:20-25`（5 处图标组件强转）
  - `web/src/panels/panel-manifest.ts:93,102`、`web/src/panels/panel-registry.ts:98`、`web/src/screens/workspace/workspace-tab-presentation.tsx:67`
  - `web/src/runtime/replica-cache/row-store.contract.ts:117`（契约测试辅助代码在非 `.test.ts` 文件中）
  - `web/src/app/app-chrome.tsx:76`、`web/src/composer/input/input.tsx:434`、`web/src/settings/appearance/appearance-section.tsx:419`
- **复现命令**：`rg -n "as unknown as|as never|eslint-disable" web/src` 对照 `scripts/web-hygiene-baseline.json`
- **现象**：生产强转总量很小（24 处），但 `hosts/appearance.ts:42` 已掩盖真实 `null` vs `undefined` 契约差异；2 处 `as never` 属遗留 RN/Expo 路由类型形状。
- **影响维度**：正确性 / 维护
- **分类**：`真实债务`（`protocol/agent-attention-notification.ts:90` 与 `push-notifications/service-worker.test.ts:44` 的 2 处 `eslint-disable` 属合理豁免）
- **建议目标 seam**：优先修复 `hosts/appearance.ts`（用 `z.infer` 或统一 nullable 语义）、`router.navigate` 签名与 `ProviderIconComponent` props，再按模块清偿剩余生产强转。
- **迁移风险与规模**：**低风险 / 小规模**。

#### F-12：遗留 SQLite row-store 生产零引用、`row-store-factory.ts` 1 行透传与 `fileExplorerRefresh` 键语义瑕疵
- **位置**：
  - `web/src/runtime/replica-cache/row-store-sqlite.ts:1-173`（仅被 `directory-sync/index.test.ts`、`timeline/replica.test.ts` 与自身引用，生产零调用）
  - `web/src/runtime/replica-cache/row-store-factory.ts:1`（1 行纯 re-export：`export { createReplicaRowStore } from "./row-store";`）
  - `web/src/file-explorer/file-explorer-pane.tsx:1025-1029`（`queryKey: ["fileExplorerRefresh", serverId, workspaceStateKey]`，`enabled: false` 仅作手动刷新 `isFetching` 触发器，无内容缓存分叉风险）
- **复现命令**：`rg -n "createSqliteReplicaRowStore|row-store-sqlite" web/src`
- **现象**：Web 端不使用 SQLite row-store，该文件仅留测试验证；`row-store-factory.ts` 未通过删除测试；`fileExplorerRefresh` 以 `workspaceStateKey` 绑定刷新按钮加载态。
- **影响维度**：维护
- **分类**：`真实债务`（低优先级）
- **建议目标 seam**：确认是否有未来跨端 SQLite 复用计划；无则移出或归入测试夹具；删除 1 行 `row-store-factory.ts`。
- **迁移风险与规模**：**低风险 / 小规模**。

---

### 有意设计 / ADR 约束（不列为重构缺陷）

| 编号 | 位置 | 现状与依据 |
| --- | --- | --- |
| **I-01** | `web/src/runtime/replica-cache/index.ts:10-16` | 确实未调用 `useSessionStore`（满足 `docs/architecture.md` 运行态隔离约束）；仅对 `normalizeProjectDescriptor` / `normalizeWorkspaceDescriptor` 存在值导入，属模块图轻微耦合，拆分纯函数即可解环，不得破坏隔离。 |
| **I-02** | `web/src/file-explorer/use-file-explorer-actions.ts:51-61`、`web/src/stores/session-store.ts:446` | `AgentFileExplorerState.directories`/`files` 保存在 `workspace:{workspaceId}` 键下。`docs/architecture.md` 已明文确认为有意重复缓存（无分叉风险，非泄漏）。 |
| **I-03** | `web/src/ui/`、`web/src/platform/` | 严格隔离并被 `scripts/web-layout.test.mjs` 守护，实测 0 条 feature 反向引用，0 条相对越界，`client/` 残留 0。 |
| **I-04** | `web/src/review/store.ts:103`、`web/src/git/working-diff-comparison/state.ts:25`、`web/src/attachments/workspace-attachments-store.ts:54` | 符合 workspace-owned `workspaceId` 优先、仅在缺失旧 payload 时回退 `cwd` 的约定（小瑕疵：`working-diff-comparison/state.ts:25` 缺 `// workspaceId is opaque` 注释）。 |

---

## 5. 平台与证据局限说明

1. **纯静态分析，未跑浏览器与 compact/mobile 运行态实测**：本报告基于基线 `79f4bda8b` 源码与 AST/正则脚本分析，未启动 `npm run dev` 或 Playwright E2E，也未触发任何 compact/mobile 视口交互验证。
2. **未执行 `npm run audit` 与生产 daemon 操作**：按硬性只读约束，未运行重型 `npm run audit`，未触碰 `6777` 生产 daemon 或 `~/.byspace`，未隔离启动新 daemon。
3. **脚本解析边界**：跨目录 import 扫描基于注释剔除后的静态/动态/re-export 正则匹配（10 条未解析资源为 `.png`/`.css`/`.aot.js`/`../../../package.json`），未调用完整 TypeScript Compiler API；基线外单步 `as <Ident>` 统计（生产 673 / 测试 920）为正则近似值，仅作量级参考；`web/e2e/browser/` 的 fake WS / 视口计数亦为正则粗筛。
4. **跨端协议对齐范围**：本报告未展开 `protocol/` 与 Go `internal/server/` 间的 wire 字段对账，也未深入评估 `replica-cache/index.ts` 中 800 行持久化 Zod schema 与 `protocol/messages.ts` 的字段漂移（交由 `#359` 与 `#367` 联合裁决）。
5. **环境差异**：本地 Windows PowerShell 环境下执行只读脚本；未在 Linux/macOS CI 环境交叉复核。

---

## 6. 交接给下游决策票 `#367` 的开放决策问题

1. **`DaemonConnection` 窄 interface seam 切分粒度（对应 F-01）**：按消费域拆为多少个最小 interface（如 Directory / Timeline / Checkout / HostLink / AgentCommand / Mcp）？是否同步在 `DaemonConnection` 内部拆分按域 RPC 模块文件，还是先抽 interface 消除 219 处测试强转？
2. **`web/src/daemon/index.ts` 去留（对应 F-06）**：全仓生产 0 调用方的 `BySpaceApi` / `BySpaceConnection`（953 行）是直接删除并由 F-01 窄 interface 替代，还是作为外部插件 SDK 合同保留并补真实调用方？
3. **`web-layout.test.mjs` 守卫扩围顺序与 ratchet 策略（对应 F-02、F-10）**：是否按“① 补齐 `../` 相对路径、`.js/.mjs`、`hooks/` 归属与 stale-baseline 检查 → ② 给 `protocol/`、`daemon/`、`lib/`、`types/`、`widgets/` 加分层方向与 SCC 基线 ratchet → ③ 加纯 re-export barrel 守卫”分阶段落地？
4. **Directory 状态唯一内存真相与 `HostRuntimeStore` 瘦身边界（对应 F-03、F-07）**：`WorkspaceDirectoryReplica` 私有 `Map` 与 `useSessionStore` 双写如何收敛为单一真相？是否将 `ViewedTimelineOwner` 的生命周期从 `session-context.tsx` / `useSessionStore` 上收至 `HostRuntimeStore`，同时用回调端口解开 `runtime -> hooks/contexts/composer/schedules/git` 反向依赖？
5. **`typeAssertions` 基线清偿优先级（对应 F-01、F-11）**：是否以“先清 24 处生产强转（含修复 `hosts/appearance.ts:42` schema 漂移）→ 再借 F-01 窄 interface 一次性消除 219 处 `DaemonConnection` 测试强转 → 最后处理 41 处 DOM/xterm 测试 stand-in”为清偿节奏，并决定是否把基线收紧（只许降且过期条目报错）写入 CI？
6. **Directory-backed queryKey 违规修复时机（对应 F-04、F-05）**：`use-branch-switcher.ts`（`branchSuggestions`/`stashList`）与 `workspace-file-search.ts`（`command-center-files`）修复成本低、收益明确，是否独立开小票先于大重构修复？
7. **Compact / Mobile E2E 覆盖缺口（对应 §2.7）**：是否在 `web/playwright.config.ts` 中新增独立的 compact/mobile device project，还是维持单 spec 内切视口？
8. **遗留 SQLite row-store 与 `replica-cache` 平行 Zod schema（对应 F-12、§2.6(d)）**：`row-store-sqlite.ts` 是否移入测试/删除？`replica-cache/index.ts` 内 ~800 行持久化 schema 是否与 `#359` 的协议 SSOT 治理合并规划？

---

## 附录：可复现只读分析命令

以下命令均在基线 `79f4bda8bf5e68e42ef0f3e2775203b0b9625636` 仓库根目录执行（不修改仓库文件）：

```powershell
# 1. 核对顶层目录数与 E2E 文件数
Get-ChildItem -Path web/src -Directory | Measure-Object
Get-ChildItem -Path web/e2e -Recurse -File | Measure-Object
Get-ChildItem -Path web/e2e/browser -Filter "*.real.spec.*" | Select-Object -ExpandProperty Name

# 2. 核对 web-layout.test.mjs 与 web-hygiene-baseline.json 引用
rg -n "web-hygiene-baseline|web-layout\.test" scripts/ .github/ package.json web/package.json

# 3. 核对 BySpaceApi/BySpaceConnection 生产零调用与 SQLite row-store 引用
rg -n "createBySpaceConnection|createBySpaceApi|BySpaceApi|BySpaceConnection" web/ internal/ workers/ scripts/ --glob "!*.md"
rg -n "createSqliteReplicaRowStore|row-store-sqlite" web/src

# 4. 核对 directory-backed 违规 queryKey 与重复 normalizeCwd
rg -n "stashList|branchSuggestions|command-center-files|fileExplorerRefresh" web/src --glob "!*.test.*" --glob "!*.spec.*"
rg -n "function normalizeCwd\b" web/src

# 5. 核对 runtime/timeline 对全局 store 与上层模块的耦合
rg -n "useSessionStore|useWorkspaceLayoutStore|usePanelStore" web/src/runtime --glob "!*.test.*" | Measure-Object
rg -n "useCreateFlowStore|useSessionStore" web/src/timeline --glob "!*.test.*"
rg -n "SupportedLocale|useCreateFlowStore|use-aggregated-agents" web/src/daemon web/src/timeline web/src/runtime

# 6. 核对 session-context.tsx 死代码与 viewedTimelineSync 注入位置
rg -n "turn_canceled|const _|Voice session registration" web/src/contexts/session-context.tsx
rg -n "setViewedTimelineSync|viewedTimelineSync" web/src --glob "!*.test.*"

# 7. 核对单步强转近似量级（基线外）
rg -P -n "\bas\s+(?!const\b|unknown\b|never\b|any\b)[A-Za-z_]" web/src --glob "!*.test.*" --glob "!*.spec.*" | Measure-Object
rg -P -n "\bas\s+(?!const\b|unknown\b|never\b|any\b)[A-Za-z_]" web/src --glob "*.test.*" --glob "*.spec.*" | Measure-Object
```

说明：目录级 Tarjan SCC、互引矩阵、文件级 SCC、`DaemonConnection` brace-depth-1 成员统计与 `typeAssertions` 全量 337 处上下文归因通过仓库外临时目录（对话 scratch 目录）中的只读 Node.js 脚本完成，未向仓库写入任何脚本文件。核心算法要点：遍历 `web/src` 下所有 `.ts`/`.tsx`/`.mts`/`.cts`/`.js`/`.jsx`/`.mjs`/`.cjs`（剔除注释），将 `@/` 与 `./`/`../` 说明符解析到具体文件后建图（区分 `import/export type` 与运行时值边），分别执行 Tarjan SCC 并对 `scripts/web-hygiene-baseline.json` 逐文件计数校验。
