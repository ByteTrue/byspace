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

<p align="center">One interface for Claude Code, Codex, OpenCode, and Pi agents.</p>

<p align="center">
  <img src="assets/hero-mockup.png" alt="BySpace app screenshot" width="100%">
</p>

<p align="center">
  <img src="assets/mobile-mockup.png" alt="BySpace mobile app" width="100%">
</p>

Run agents in parallel on your own machines. Ship from your phone or your desk.

- **Self-hosted:** Agents run on your machine with your full dev environment. Use your tools, your configs, and your skills.
- **Multi-provider:** Claude Code, Codex, OpenCode, and Pi through the same interface. Pick the right model for each job. Any ACP-compatible agent (e.g. GitHub Copilot) connects through the provider catalog.
- **Cross-device:** web and CLI. Start work at your desk, check in from your phone, script it from the terminal.
- **Privacy-first:** BySpace doesn't have any telemetry, tracking, or forced log-ins.

## Getting Started

BySpace runs a local server called the daemon that manages your coding agents. The web app, the phone PWA, and the CLI connect to it.

### Prerequisites

You need at least one agent CLI installed and configured with your credentials:

- [Claude Code](https://docs.anthropic.com/en/docs/claude-code)
- [Codex](https://github.com/openai/codex)
- [OpenCode](https://github.com/anomalyco/opencode)
- [Pi](https://pi.dev)

### Web app

Open the web app at [app.byspace.cc.cd](https://app.byspace.cc.cd). Or run the daemon from the CLI below, which serves the same web UI on your own machine.

To connect from your phone, open **Settings → your host → Pair Device**.

### Desktop & CLI

Download the Desktop app or the standalone CLI binary for your platform from [GitHub Releases](https://github.com/ByteTrue/byspace/releases), place `byspace` on your `PATH`, and start it:

```bash
byspace
```

BySpace starts locally on port `6777`, then asks whether to enable the end-to-end encrypted relay for device pairing. If you decline, connect directly over TCP, Tailscale, or another VPN. This path is useful for servers and remote machines.

For full setup and configuration, see:

- [Development and setup](docs/development.md)
- [Architecture](docs/architecture.md)
- [Server and CLI reference](docs/architecture.md)

### Self-hosting with Docker

Self-host the web UI and relay with the official container. The daemon is not in it — it runs on your own machine:

```bash
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/compose.yml
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/Caddyfile
docker compose up -d
```

Open `http://localhost:8080` and follow the connect guide to pair your daemon. The relay is in the same container; add `--profile tls` plus `BYSPACE_DOMAIN` for automatic TLS (one domain covers both the web UI and the relay). See the [self-hosting documentation](docs/docker.md) for details.

## CLI

Everything you can do in the app, you can do from the terminal.

```bash
byspace run --provider claude/opus-4.6 "implement user authentication"
byspace run --provider codex/gpt-5.5 --worktree feature-x "implement feature X"

byspace ls                           # list running agents
byspace attach abc123                # stream live output
byspace send abc123 "also add tests" # follow-up task

# run on a remote daemon; --cwd is a path on that host
byspace run --host workstation.local:6777 --cwd /workspace "run the full test suite"
```

See the [CLI reference](docs/architecture.md) for more.

## Skills

Install the bundled BySpace skills:

```bash
npx skills add ByteTrue/byspace
```

Then use them in any agent conversation:

- `/byspace-handoff` — hand off work between agents. I use this to plan with Claude and then handoff to Codex to implement.
- `/byspace-advisor` — spin up a single agent as an advisor for a second opinion, without delegating the work itself.
- `/byspace-committee` — form a committee of two contrasting agents to step back, do root cause analysis, and produce a plan.

## Development

Quick monorepo package map:

- `main.go` and `internal/`: Go single binary for the daemon, CLI, desktop tray host, and relay
- `web/`: React and Vite client for the browser, installed PWA, and Local Web UI, including wire schemas (`web/src/protocol/`), daemon client + E2EE relay transport (`web/src/client/`), and syntax highlighting (`web/src/highlight/`)
- `workers/relay/`: Cloudflare Durable Object host for the Go relay

Common commands:

```bash
# run the development daemon and web app in separate terminals
npm run dev:daemon
npm run dev:app

# build the Go binary at .dev/bin/byspace
make build

# repo-wide checks
npm run typecheck
npm run lint
```

See [docs/development.md](docs/development.md) for setup and [docs/architecture.md](docs/architecture.md) for package responsibilities.

## License

Apache-2.0. BySpace is a fork of [Paseo](https://github.com/getpaseo/paseo), which is
copyright (c) 2025-present Mohamed Boudra and licensed under Apache-2.0.
