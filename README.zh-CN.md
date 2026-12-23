<p align="center">
  <img src="assets/logo.svg" width="64" height="64" alt="BySpace logo">
</p>

<h1 align="center">BySpace</h1>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <a href="https://github.com/ByteTrue/byspace/stargazers">
    <img src="https://img.shields.io/github/stars/ByteTrue/byspace?style=flat&logo=github" alt="GitHub stars">
  </a>
  <a href="https://github.com/ByteTrue/byspace/releases">
    <img src="https://img.shields.io/github/v/release/ByteTrue/byspace?style=flat&logo=github" alt="GitHub release">
  </a>
</p>

<p align="center">Claude Code、Codex、Copilot、OpenCode 和 Pi agents 的统一界面。</p>

<p align="center">
  <img src="assets/hero-mockup.png" alt="BySpace app screenshot" width="100%">
</p>

<p align="center">
  <img src="assets/mobile-mockup.png" alt="BySpace mobile app" width="100%">
</p>

---

在你自己的机器上并行运行 agents。无论在手机上还是桌前，都能推进交付。

- **自托管：** Agents 在你的机器上运行，使用完整的本地开发环境、工具、配置和技能。
- **多提供商：** 通过同一个界面使用 Claude Code、Codex、Copilot、OpenCode 和 Pi。为每个任务选择合适的模型。
- **跨设备：** 支持 Web 和 CLI。在桌前开始工作，用手机查看进度，也可以从终端脚本化操作。
- **隐私优先：** BySpace 没有遥测、追踪，也不会强制登录。

## 快速开始

BySpace 会运行一个名为 daemon 的本地服务，用来管理你的 coding agents。Web app、手机 PWA 和 CLI 等客户端都会连接到它。

### 前置条件

你至少需要安装一个 agent CLI，并用你的凭据完成配置：

- [Claude Code](https://docs.anthropic.com/en/docs/claude-code)
- [Codex](https://github.com/openai/codex)
- [GitHub Copilot](https://github.com/features/copilot/cli/)
- [OpenCode](https://github.com/anomalyco/opencode)
- [Pi](https://pi.dev)

### Web app

打开 [app.byspace.cc.cd](https://app.byspace.cc.cd)。或者用下面的 CLI 启动 daemon，它会在你自己的机器上提供同一套 Web UI。

如果要从手机连接，在 Settings 中扫描显示的二维码。

### 桌面端与 CLI

从 [GitHub Releases](https://github.com/ByteTrue/byspace/releases) 下载对应平台的桌面端或独立 CLI 二进制文件，将 `byspace` 放入 `PATH` 后启动：

```bash
byspace
```

BySpace 默认在 `127.0.0.1:6777` 启动。终端会询问是否启用端到端加密 relay；也可以通过 TCP、Tailscale 或其他 VPN 直接连接。

完整安装和配置见：

- [开发与安装](docs/development.md)
- [架构](docs/architecture.md)
- [Server 与 CLI 参考](docs/architecture.md)

## CLI

你能在 app 中完成的事情，也都可以在终端中完成。

```bash
byspace run --provider claude/opus-4.6 "implement user authentication"
byspace run --provider codex/gpt-5.4 --worktree feature-x "implement feature X"

byspace ls                           # 列出正在运行的 agents
byspace attach abc123                # 实时流式查看输出
byspace send abc123 "also add tests" # 发送后续任务

# 在远程 daemon 上运行
byspace --host workstation.local:6777 run "run the full test suite"
```

更多内容见 [Server 与 CLI 参考](docs/architecture.md)。

## Skills

安装 BySpace 内置 skills：

```bash
npx skills add ByteTrue/byspace
```

然后在任意 agent 对话中使用：

- `/byspace-handoff` — 在 agents 之间交接工作。我会用它先和 Claude 规划，再交给 Codex 实现。
- `/byspace-advisor` — 启动单个 agent 作为 advisor，提供第二意见，但不把工作委托出去。
- `/byspace-committee` — 组建两个风格互补的 agents，让它们后退一步做根因分析并产出计划。

## 开发

Monorepo 包结构速览：

- `main.go` 和 `internal/`：包含 daemon、CLI、托盘和 relay 的 Go 单二进制
- `web/`：用于浏览器、已安装 PWA 和 Local Web UI 的 React、Vite 应用，内置 wire schemas（`web/src/protocol/`）、daemon 连接层与 E2EE relay 传输层（`web/src/daemon/`）及语法高亮（`web/src/highlight/`）
- `workers/relay/`：Go relay 的 Cloudflare Durable Object 宿主

常用命令：

```bash
# 在两个终端中分别运行开发 daemon 和 Web 应用
npm run dev:daemon
npm run dev:app

# 将 Go 二进制构建到 .dev/bin/byspace
make build

# 全仓库检查
npm run typecheck
npm run lint
```

安装与配置见 [docs/development.md](docs/development.md)，各包职责见 [docs/architecture.md](docs/architecture.md)。

### 自托管 relay TLS

自托管 relay 默认使用 `ws://`，除非显式启用 TLS。对于 nginx 后面、监听 443 的 relay，可以在 **Settings → your host → Relay** 添加一个 Relay endpoint，或写入配置：`address` 是配对链接公布的公网地址，`internalAddress` 是 daemon 实际拨号的内网地址。

```json
{
  "daemon": {
    "relayEndpoints": [
      {
        "id": "relay_vps",
        "label": "VPS relay",
        "address": "relay.example.com:443",
        "useTls": true,
        "internalAddress": "127.0.0.1:8080",
        "internalUseTls": false,
        "enabled": true
      }
    ]
  }
}
```

也可以在命令行添加并启用：`byspace onboard --relay-endpoint relay.example.com:443`。官方托管 relay 是列表里预置的一条普通端点，可以与自托管 relay 同时启用。配对链接打开的 Web 应用由独立的 Web base URL 决定（`byspace onboard --web-origin <url>` 或 Relay 设置页）。

最小 nginx WebSocket 代理配置：

```nginx
server {
  listen 443 ssl;
  server_name relay.example.com;

  ssl_certificate /etc/letsencrypt/live/relay.example.com/fullchain.pem;
  ssl_certificate_key /etc/letsencrypt/live/relay.example.com/privkey.pem;

  location /ws {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
  }
}
```

## License

Apache-2.0。BySpace 是 [Paseo](https://github.com/getpaseo/paseo) 的 fork，
Paseo 版权归 Mohamed Boudra 所有（2025 至今），同样以 Apache-2.0 授权。
