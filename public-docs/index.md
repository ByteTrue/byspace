---
title: Getting started
description: Install BySpace and start running coding agents from anywhere.
nav: Getting started
order: 1
category: Getting started
---

# Getting started

BySpace runs your coding agents on your machine and gives you a web, phone PWA, and CLI client to drive them from anywhere. Three common ways to install.

## Web app

Open the web app at [app.byspace.cc.cd](https://app.byspace.cc.cd). Run the daemon from the CLI below and the same web UI is served from your own machine.

To connect from your phone, open **Settings → your host → Pair Device**.

## Server / CLI

For headless machines, dev boxes, or any setup where you want the daemon running without the desktop app, download the `byspace` binary for your platform from [GitHub Releases](https://github.com/ByteTrue/byspace/releases), place it on your `PATH`, and run:

```bash
byspace
```

BySpace starts the daemon locally, then asks whether to enable the end-to-end encrypted relay and print a pairing QR code. If you decline, enter the daemon address manually over TCP, Tailscale, or another VPN.

The daemon can also serve the browser web app itself, so you can use the full UI without the hosted app. See [Self-hosting the web UI](/docs/web-ui).

Configuration and local state live under `BYSPACE_HOME` (defaults to `~/.byspace`).

## Docker

Self-host the web UI and relay with the official container:

```bash
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/compose.yml
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/Caddyfile
docker compose up -d
```

Then open `http://localhost:8080` and follow the connect guide to pair your daemon. The daemon is not in the container — it runs on your own machine. See [Docker](/docs/docker) for TLS, version pinning, and security notes.

## Where next

- [Connectivity](/docs/connectivity), connect through the relay or Tailscale.
- [Docker](/docs/docker), self-host the web UI and relay with the official containers.
- [Workspaces](/docs/workspaces), the project, workspace, and session model BySpace is built around.
- [Providers](/docs/providers), what a provider is and how BySpace wraps existing CLIs.
- [Orchestration](/docs/orchestration), let one agent delegate work to other providers and models.
- [CLI reference](/docs/cli), every command.
- [Self-hosting the web UI](/docs/web-ui), serve the browser app from your own daemon.
- [GitHub repo](https://github.com/ByteTrue/byspace)
- [Report an issue](https://github.com/ByteTrue/byspace/issues)

## Prerequisites

BySpace manages other agents, it doesn't ship one. Before it's useful, install at least one provider CLI yourself and make sure it works with your credentials. See [Supported providers](/docs/supported-providers) for the full list.

You'll also want the [GitHub CLI](https://cli.github.com/) (`gh`) installed and authenticated. BySpace uses it for PR-aware worktrees and a few orchestration features.
