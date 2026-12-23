# Self-hosting BySpace

BySpace has no server to babysit: the daemon runs on your own machine
(Desktop app or standalone `byspace` binary from GitHub Releases), and the web
UI is static files. What you can self-host is one container,
`ghcr.io/bytetrue/byspace`, which serves the web UI and the relay from the
same port:

- `https://your-host/` — the web UI (static build, no daemon inside).
- `wss://your-host/ws` — a Relay endpoint you can add alongside the hosted
  one. The daemon attaches to every enabled Relay endpoint at once.

Agents need your real dev environment, so the daemon belongs on the machine
that holds your repositories. If you want a containerized daemon anyway, build
your own image — see
[Running the daemon in a container](#running-the-daemon-in-a-container).

Image sources live in [`docker/`](../docker/).

## Quick start

```bash
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/compose.yml
curl -O https://raw.githubusercontent.com/ByteTrue/byspace/main/docker/Caddyfile
docker compose up -d
```

Open `http://localhost:8080` and follow the connect guide: install `byspace`
on your machine from GitHub Releases, pair, done.

Without TLS this is fine for trying things out on a trusted LAN. For anything
else, read [TLS](#tls) and [the HTTP cost table](#what-you-lose-on-plain-http)
first.

## What is where

| Piece  | Runs where                             | Notes                                                                                                        |
| ------ | -------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Web UI | container `byspace`, port `:8080`      | static build, no daemon inside                                                                               |
| Daemon | your machine (`byspace` binary)        | `byspace onboard --web-origin http://your-host:8080` sets the canonical Web base URL that Pairing links open |
| Relay  | same container, or `app.byspace.cc.cd` | add `wss://your-host/ws` as a Relay endpoint; the daemon attaches to every enabled endpoint at once          |

Sessions on a self-hosted relay live in memory only; restarting the container
just forces reconnects.

## Using only the relay

The web UI is optional. If you use the hosted web UI (`app.byspace.cc.cd`)
and only want your own relay, add it to the daemon's Relay endpoint list:

```bash
byspace onboard --relay-endpoint your-host:443
```

`--relay-endpoint` adds or updates that persisted Relay endpoint and enables it
without replacing the others. New homes start with only the official endpoint,
disabled, so this leaves your self-hosted relay as the enabled one. Manage the
list in **Settings → your host → Relay**; the daemon attaches to every enabled
endpoint at once. If the daemon should dial the container on a private address
while Pairing links advertise a public name, set that endpoint's internal
address in Relay settings.

Behind the hosted HTTPS web UI, browsers refuse non-loopback `ws://`
connections, so a self-hosted relay must sit behind TLS — see the next
section. A bare host with no port defaults to `wss://` on port 443; pass
`ws://host:port` if your relay is plain HTTP (that only works from non-HTTPS
pages).

## Version pinning

Pin `BYSPACE_VERSION` for reproducible deploys (e.g. `0.16.4`); `latest`
follows the newest stable release. Beta builds publish the exact prerelease
tag only (e.g. `0.17.0-beta.1`) and never touch `latest`.

```bash
BYSPACE_VERSION=0.16.4 docker compose up -d
```

## TLS

Enable the `tls` profile and set a domain; caddy terminates TLS with
automatic certificates. One domain covers both the web UI and the relay
WebSocket — `https://your-host/` and `wss://your-host/ws` from one cert:

```bash
BYSPACE_DOMAIN=app.example.com docker compose --profile tls up -d
```

With TLS on, onboard the daemon fully self-hosted:

```bash
byspace onboard --web-origin https://app.example.com --relay-endpoint app.example.com:443
```

`--web-origin` writes the canonical Web base URL Pairing links open and adds
that origin to the CORS allowlist; it does not choose the Relay endpoint. All
Pairing links then open this web app while carrying whichever enabled Relay
endpoint each one belongs to. The same Web base URL is editable under
**Settings → your host → Relay**.

Already behind your own reverse proxy? Forward normal HTTP and WebSocket
upgrades to the container's `:8080` and terminate TLS yourself. If you reach
the daemon by DNS name, allow that host header with `BYSPACE_HOSTNAMES` on
the daemon.

### Raw public IP with Let's Encrypt

When running without a domain, Caddy can issue a Let's Encrypt `shortlived`
IP certificate (valid ~6 days, auto-renewed):

```caddyfile
{
	auto_https disable_redirects
	default_sni 203.0.113.10
}

http://203.0.113.10 {
	respond "not found" 404
}

203.0.113.10 {
	tls {
		issuer acme {
			profile shortlived
			disable_tlsalpn_challenge
		}
	}
	reverse_proxy 127.0.0.1:8080
}
```

- `default_sni` is required because RFC 6066 clients omit SNI when dialing a
  literal IP address; without it Caddy rejects the handshake with
  `tls: internal error`.
- `disable_tlsalpn_challenge` forces `http-01` over port 80 when middleboxes
  reset `tls-alpn-01`'s `*.in-addr.arpa` SNI on port 443.
- Note that running `byspace relay` directly defaults to `:8787`, whereas the
  container image passes `--addr 0.0.0.0:8080`. Pass `--metrics-addr` (or
  `BYSPACE_RELAY_METRICS_ADDR`) with a private/loopback address to serve
  anonymous aggregate counters at `/metrics`.

TLS also matters for what the browser allows — see the next section.

## What you lose on plain HTTP

The web UI is a PWA and talks WebSockets, so a plain-`http://` origin behaves
differently than a secure one:

| Capability                            | Plain HTTP                                              | HTTPS            |
| ------------------------------------- | ------------------------------------------------------- | ---------------- |
| Terminal clipboard copy/paste         | unavailable (browser denies clipboard API off-loopback) | works            |
| PWA install                           | no                                                      | yes              |
| Web Push                              | no                                                      | yes              |
| Daemon password on direct connections | sent in cleartext                                       | protected by TLS |

Direct `ws://` connections to an `https://` page are blocked by browsers for
non-loopback hosts; use the relay (or TLS on the daemon side) for remote
access. E2EE relay traffic is unaffected: it is encrypted end-to-end
regardless of TLS.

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

- The container serves static files and the relay. Daemon auth applies when
  the web UI talks to your daemon, exactly as with the hosted web UI.
- The relay is untrusted by design; all relay traffic is end-to-end encrypted
  (see [SECURITY.md](../SECURITY.md)).
- Set `BYSPACE_PASSWORD` on the daemon for any direct connection that leaves
  loopback.

See [SECURITY.md](../SECURITY.md) for the full trust model.

## Building locally

```bash
docker build -f docker/Dockerfile -t byspace:local .
```

The build compiles from source in this checkout: the web UI is built into
`internal/webui/dist` and embedded into the single Go `byspace` binary (`byspace relay --addr 0.0.0.0:8080`). `BYSPACE_VERSION`
is an optional build arg that asserts the source-tree version. On release
tags, CI publishes the image multi-arch (amd64/arm64) to
`ghcr.io/bytetrue/byspace`.
