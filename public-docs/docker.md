---
title: Docker
description: Self-host the BySpace web UI and relay with the official containers.
nav: Docker
order: 6
category: Getting started
---

# Docker

BySpace has no server to babysit: the daemon runs on your own machine
(Desktop app or standalone `byspace` binary from GitHub Releases), and the web
UI is static files. The official container is one image,
`ghcr.io/bytetrue/byspace`, serving the web UI and the relay from the same
port.

Start it:

```bash
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/compose.yml
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/Caddyfile
docker compose up -d
```

Open `http://localhost:8080` and follow the connect guide: install `byspace`
on your machine from [GitHub Releases](https://github.com/ByteTrue/byspace/releases), pair, done.

## Optional: self-hosted relay

The relay is in the same container — `wss://your-host/ws` — so there is no
separate profile. Add it to the daemon's Relay endpoints under **Settings → your
host → Relay**, or with `byspace onboard --relay-endpoint your-host:443`. It
joins the pre-populated official endpoint at `app.byspace.cc.cd:443`; the daemon
attaches to every enabled endpoint at once, and you can enable, disable, or
remove either one.

The web UI origin and the Relay endpoints are independent. Set the Web base URL
to this container's URL so Pairing links open it, or leave the hosted default;
pasting a Pairing link into the hosted web app still works because the Relay
endpoint is embedded in the link.

## Version pinning

Pin `BYSPACE_VERSION` for reproducible deploys (e.g. `0.16.4`); `latest`
follows the newest stable release. Beta builds publish the exact prerelease
tag only (e.g. `0.17.0-beta.1`) and never touch `latest`.

## TLS

Enable the `tls` profile and set a domain; caddy terminates TLS with automatic
certificates. One domain covers both the web UI and the relay WebSocket —
`https://your-host/` and `wss://your-host/ws` from one cert:

```bash
BYSPACE_DOMAIN=app.example.com docker compose --profile tls up -d
```

Plain HTTP is fine for trying things out on a trusted LAN, but the browser
then withholds PWA install, Web Push, and clipboard access, and daemon
passwords on direct connections travel in cleartext. See
[Docker](/docs/docker) in the repo for the full tradeoff table.

## What is where

| Piece  | Runs where                             | Notes                                                                                     |
| ------ | -------------------------------------- | ----------------------------------------------------------------------------------------- |
| Web UI | container `byspace`, port `:8080`      | static build, no daemon inside                                                            |
| Daemon | your machine (`byspace` binary)        | `byspace onboard --web-origin https://your-host` sets the Web base URL Pairing links open |
| Relay  | same container, or `app.byspace.cc.cd` | add `wss://your-host/ws` as a Relay endpoint; all enabled endpoints attach at once        |

## Running the daemon in a container

Agents run your real project toolchains, so the daemon normally belongs next
to them, on your machine. If you want a headless daemon anyway, copy the
`byspace` binary into your own image and add the CLIs you use:

```Dockerfile
FROM ghcr.io/bytetrue/byspace:latest AS byspace
FROM node:22
COPY --from=byspace /usr/local/bin/byspace /usr/local/bin/byspace
RUN npm install -g @anthropic-ai/claude-code @openai/codex opencode-ai
EXPOSE 6777
CMD ["byspace", "--addr", "0.0.0.0:6777"]
```

Set `BYSPACE_HOME` to a volume for persistent state, and `BYSPACE_PASSWORD`
whenever the port is reachable beyond loopback.

## Security

The container serves static files and the relay; daemon auth applies when the
web UI talks to your daemon, exactly as with the hosted web UI. The relay is
untrusted by design — all relay traffic is end-to-end encrypted.

Set `BYSPACE_PASSWORD` on the daemon for any direct connection that leaves
loopback. See [Security](/docs/security) for the full trust model.
