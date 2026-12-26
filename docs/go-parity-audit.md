# Go 版本对齐审计

Go 重写把 Node 的每个能力逐条翻译过来，所以「翻译漏了」是主要风险，而不是设计错误。
漏掉的东西有两个特点：**协议不报错，单元测试也不报错**，只在真实使用中表现为界面上少一块数据。

`npm run audit` 把这些检查串成一条命令。

## 为什么协议校验不够

`web/src/protocol` 的字段大量是 `.optional()`。方向相反的两个漏法都不会触发校验：

- **入站漏解析**：客户端发了，Go 的 struct 没这个字段。`json.Unmarshal` 不报错，值静默丢失。
  真实案例：`project.create_directory` 读的是 `parentDirectory`，协议字段是 `parentPath`，
  于是新建的项目目录落到了 daemon 自己的工作目录下。
- **出站漏发送**：协议要求这个字段，Go 的 payload 里没有。`agent.lastUsage` 缺失让上下文
  用量环一直是空的；`agent_permission_request` 从未发送让 `ask_user` 弹窗永不出现。

## 四个检查，各挡一类

| 命令                            | 查什么                        | 失败意味着                                 |
| ------------------------------- | ----------------------------- | ------------------------------------------ |
| `npm run test:go`               | 单测                          | 代码本身有问题                             |
| `npm run audit:go-parity`       | 入站字段 Go 有没有接住并使用  | 点了没反应，或字段被解析后丢弃             |
| `npm run audit:emit`            | 出站字段 Go 有没有发全        | 界面上那块数据永远空着或显示旧值           |
| `node scripts/e2e-runnable.mjs` | 哪些 spec 能对 Go daemon 说话 | 拿错清单会造出成片假失败                   |
| `npm run audit:browser`         | 真实浏览器里能不能用          | 页面报错、菜单缺项、状态不对、操作序列后果 |

`audit:browser` 默认用临时 E2E worker 和内嵌页面，不连接已有 daemon。它用仓库里的 Playwright 开无头 Chromium，不动你自己的浏览器；构建、隔离边界和清理验证见 [Disposable browser conformance](ad-hoc-daemon-testing.md#disposable-browser-conformance)。

## 协议模块解析

`scripts/protocol-source.mjs` 用项目依赖的 TypeScript 编译器 AST 解析协议模块，两个对账脚本共用它。它扫描
`web/src/protocol/` 下所有非测试模块（包括按域拆分的 `web/src/protocol/domains/`），解析 imports、re-exports（含 `export *`）、对象 spread、工厂函数、
非导出声明、`.extend()`/`.omit()`/`.pick()`/`.partial()` 链、`.shape`/`.options[...]` 访问和 `payload: SomeSchema` 引用。协议按域拆到
子模块后，只要声明仍落在 `SessionInboundMessageSchema` / `SessionOutboundMessageSchema` 的成员里，
入站和出站对账都会继续发现它，不需要改脚本或把声明塞回 `messages.ts`。`scripts/go-parity-audit.test.mjs`
同时执行 Schema 纯度守卫：禁止在 wire 模块里新增 `catch`/`preprocess`/`transform`/`prefault`/`pipe` 或容器
`.default()`，并带反例测试；归一化放在校验后的显式 `web/src/protocol/normalize.ts` pass 中。客户端本地持久化 schema
不属于 wire protocol，仍由 `scripts/web-layout.test.mjs` 拦在 `web/src/protocol/` 之外。

解析器和两个对账测试使用根 `devDependencies` 里的 `typescript`，运行前需要安装依赖（`npm ci`；agent worktree 先跑
`node scripts/prepare-agent-worktree.mjs <worktree>` 链接 `node_modules`）。`npm run verify:parity` 和 pre-commit 守卫同样
假定依赖已安装；这两个测试不能放进不安装 npm 依赖的 CI job。

## 基线守卫

只有入站字段对账有基线：`scripts/audit-baseline.json` 记录已知缺口数的上限（现在是 0），不超过上限时这一步只算提醒，超过就失败并指出降级办法。缺口修少了也要更新这个文件，否则守卫会一直报「已降到 N」。

其余各步没有基线，失败就是失败。入站对账的「解析了但从未使用」和字段缺口一样计入退出码：只要非零，命令就以 1 失败；
测试要求它保持 0，不能靠提高基线或增加豁免放行。`go-emit-parity.mjs` 的 `missing`、`optionalGaps`、`nulledOptional`、
`neverSent` 和过期豁免都会让命令失败。

## 出站审计能看多深

按对象路径核对出站字段。`entries[].detail.note` 只认当前数组元素的 `detail`，同名的顶层字段、兄弟对象、注释和其他函数中的赋值都不算。必填字段要出现在每个可见的嵌套对象里；可选字段允许按条件省略，但所有可见分支都没发过就要核对。即使允许省略，也不能给不可空字段发 `nil`。

改审计时，在临时副本里删掉 `buildAgentSnapshotPayload` 的 `payload["lastUsage"] = rec.Usage` 再跑 `npm run audit:emit`。应看到 `fetch_agent_timeline_response` 的 `agent.lastUsage` 出现在 `OPTIONAL_GAP`；顶层 `agent` 仍然存在。

## 动态出站负载清单

Go 的发送点有些 payload 是变量、循环合并或回调构造（例如 `broadcastDirectoryUpdate`），静态拿不到完整字段。
这些类型不会被当成确定缺口，而是列进报告：`--verbose` 打印 `DYNAMIC_PAYLOAD`，`--json` 的
`dynamicPayloads` 给出排序后的类型清单；嵌套变量字段仍在 `UNVERIFIED` 里。清单里的每一条都需要人工核对
或补行为测试，但它不会随着脚本升级悄悄消失。

## 已知局限

顶层字段按同一消息的发送分支取并集；只在一个分支漏发时，另一个分支可能掩盖它。Go 侧只跟踪当前函数里可定位的 map 初始化、发送前的直接赋值和单一返回的 builder，不做完整控制流分析。循环合并、接口传值、动态键、同名函数和递归调用要结合 `UNVERIFIED`、`DYNAMIC_PAYLOAD` 与真实响应测试核对。

## 豁免要有理由

未实现的子系统在脚本里列进 `DEFERRED_TYPES`、`DEFERRED_FIELDS` 或 `CONDITIONALLY_OMITTED`，**每条写清楚缺的是什么**。
`CONDITIONALLY_OMITTED` 只能登记 schema 里确实可选、且按条件省略的字段；`terminal_attention_required`
曾经过期地留在 `DEFERRED_TYPES` 里，现在已删除，由发送点正常校验。测试和 `--json` 的 `staleExemptions`
会拒绝指向不存在字段或 Go 已经开始发送的过期条目。

入站字段没有豁免。不要用 `_ = req.Field` 让审计变绿——它既掩盖漏解析，也会把解析后从未使用的字段伪装成已使用。修掉解析或真正把字段接到行为上。

## 操作序列检查

字段对账能证明「这个字段发了」，不能证明「这串操作之后界面是对的」。典型例子是归档：daemon 确实清理了 agent
与终端、也确实发了 `kind: "remove"`，但没带 `emptyProject`——前端删掉工作区后发现项目下没有子节点，就把整个项目组
一起删了。归档 workspace 看起来像删了项目。

这类缺陷在静态检查里**结构上不可见**：`workspace_update` 的 payload 是判别联合，分支里的字段不能只靠键名并集
证明每个操作序列都带齐，而它确实发过，所以连「发没发」都是绿的。

`audit:browser` 里因此有两段序列断言，都对活 daemon 发真实 WebSocket 请求：

| 检查                                            | 断言                                                                                   |
| ----------------------------------------------- | -------------------------------------------------------------------------------------- |
| Archiving the last workspace keeps its project  | 归档一个项目的最后一个工作区时，`remove` 更新必须带 `emptyProject` 且 `projectId` 一致 |
| Removing a project clears it from the directory | 移除项目时必须有更新携带 `removedProjectId`，且响应 `accepted: true`                   |

两条都用 `git init` 出来的临时仓库，不碰用户的真实项目。判据是「修复前的二进制会让它们失败」——这一点验证过：
用 `ab9f16418` 构建的二进制跑，两条都红，报的正是缺失的字段名。

**仍未覆盖**：`web/e2e` 下的 150+ 个 Playwright spec 覆盖的交互面远大于这两条。它们才是跨端契约的
完整验收面，跑它们比再加断言更值得。

## 编译得过不等于跑得起来

`GOOS=windows go build ./...` 通过，证明的只是「能在 Windows 上编译」。依赖可以在每个平台都编译成功，
然后在非 Linux/macOS 上返回一个 stub 错误——整个能力在移植时消失，而 CI 全绿。

`github.com/creack/pty` 就是这样：Windows 上编进 `pty_unsupported.go`，`open()` 返回
`errors.New("unsupported")`。字面量 `unsupported` 直接显示在 UI 里，用户看到的是一个词而不是错误信息。
`internal/terminal` 没有任何 Windows 专用文件，这个问题在交叉编译和单测里都看不见，只有真机点一次
「新建终端」才暴露。换成 `github.com/aymanbagabas/go-pty`（Unix + ConPTY 双后端）才修好。

判据：**移植一个能力时，检查它依赖的库在每个目标平台都有真实实现。** 查法是看那个库的
`*_windows.go` / `*_unsupported.go` 文件，或者直接看它是否在非目标平台返回哨兵错误。
`go vet` 和 `go build` 都不看这个。

同类还有：`os/exec` 找 Shell 的方式（`sh -c` 在 Windows 没有）、路径分隔符、进程组终止
（Windows 没有 POSIX 进程组）。

## 它看不见什么

字段对账读的是 Go **源码**里的 key，所以两种情况它必然漏：

**struct tag 让字段在序列化时消失。** `RequestID: requestID` 在源码里存在，检查全绿；但 tag 上的 `omitempty`
让空值把整个键去掉，而协议写的是 `requestId: z.string()`——missing 不是 undefined，是「不是 string」，
整条消息被判为 invalid union 丢弃。结果是每一个 `checkout_status_update` 都被前端扔掉，Changes 面板永远空着。
判据上必须区分「可选」（允许省略）和「必填但为空」（必须发 `""`）。

**一串操作之后界面该是什么样。** 归档 workspace 时 daemon 确实发了 `kind: "remove"`，但没带 `emptyProject`；
前端删掉工作区、发现项目下没有子节点，就把整个项目组删了。字段全对、消息也发了，错在「这条消息缺了一个
双方约定好的字段，而缺了它客户端会做出不同的事」。

这两类都只有真浏览器跑真交互才看得见。所以 `web/e2e` 下的 Playwright spec 是这一层的验收面，
`npm run audit:browser` 只覆盖其中挑出来的十几条。

试过在静态检查里加「协议必填 + Go 带 omitempty」这一条，首跑 145 条命中，绝大多数是不同结构体里同名的
`error`/`id`/`label`——判据不精确。噪声会让整个审计失去可信度（入站审计从 48 条误报收敛到 0 花了两轮），
所以没留它，改为写在这里。

## Playwright 套件是这一层的验收面

`web/e2e/browser/` 下的 spec 断言的是「一串操作之后界面该是什么」。这类缺陷字段对账结构上看不见：归档
workspace 时 `kind: "remove"` 确实发了、字段都在，错在缺一个双方约定好的 `emptyProject`，缺了客户端就多删一个项目组。

Go daemon 内置了 mock provider（`internal/agent/providers/mock_provider.go`），因此除 `*.real.spec.ts`（依赖真实凭据与外部 CLI）外的常规浏览器 spec 均直接对 Go daemon 运行。
