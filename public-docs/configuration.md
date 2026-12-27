---
title: Configuration
description: Configure BySpace via config.json, environment variables, and CLI overrides.
nav: Configuration
order: 40
category: Configuration
---

# Configuration

BySpace loads configuration from a single JSON file in your BySpace home directory, with optional environment variable and CLI overrides.

## Where config lives

By default, BySpace uses `~/.byspace` as its home directory. The configuration file is:

```bash
~/.byspace/config.json
```

You can change the home directory by setting `BYSPACE_HOME` or passing `--home` to `byspace daemon start`.

## Precedence

BySpace merges configuration in this order:

1. Defaults
2. `config.json`
3. Environment variables
4. CLI flags

Lists append across sources (for example, `hostnames` and `cors.allowedOrigins`).

## Example

Minimal example that configures listening address and hostnames:

```json
{
  "$schema": "https://app.byspace.cc.cd/schemas/byspace.config.v1.json",
  "version": 1,
  "daemon": {
    "listen": "127.0.0.1:6777",
    "hostnames": ["localhost", ".localhost"]
  }
}
```

`daemon.hostnames` controls which HTTP Host headers the daemon accepts.

## Apply changes

After saving `config.json`, reload it:

```bash
byspace reload
```

The daemon validates the complete file before applying anything. It applies runtime-safe changes and lists any settings that still need a restart. A setting that needs a restart is scheduled for the next idle moment: the daemon restarts itself once nothing is busy, the same way it restarts into an installed update. `byspace restart` applies it right now, and with **Restart automatically when idle** off the reload says so and you restart by hand.

Runtime-safe settings include the Relay endpoint list, the canonical Web base URL, hostnames, CORS origins, trusted proxies, Git process limits, agent profiles, provider definitions, metadata generation, the provider catalog timeout, and the update preferences, keep-awake and start-at-login. Removing one of these settings applies its omitted-field behavior; removing a provider removes it from future launches. Relay endpoint changes start, stop, and retarget outbound attachments live without restarting unchanged healthy endpoints.

Listen addresses, worktree allocation, logging, credentials, and local model settings require a restart. The daemon password changes live without a restart. Reload applies other valid edits in the same file before reporting those paths.

Environment variables and daemon start flags remain authoritative. Reload reports a changed file setting under `overrideControlledPaths` when a launch override prevents it from taking effect. This includes one-launch overrides such as listen addresses, `BYSPACE_RELAY_ENDPOINT`, logging configuration, and `BYSPACE_PASSWORD`. List settings such as hostnames and CORS origins still append across sources, so values from `config.json` continue to apply. Remove the override and restart the daemon if you want the file value to become authoritative.

## Updates and startup

The daemon's own lifecycle settings live in the same file, and the daemon's configuration is the only channel that reads and writes them, so the app, the tray and the CLI never disagree about them:

```json
{
  "daemon": {
    "update": {
      "autoCheck": true,
      "autoDownload": true,
      "idleAutoRestart": true,
      "checkIntervalMinutes": 360
    },
    "keepAwake": "system",
    "startAtLogin": true
  }
}
```

- `update.autoCheck` — the daemon looks for a newer BySpace on its own; `update.checkIntervalMinutes` is how often, six hours by default.
- `update.autoDownload` — a check installs the release it finds, including a check you start from the tray or the app.
- `update.idleAutoRestart` — once an update is installed, the daemon restarts into it as soon as nothing is busy. Turn it off to keep the current version until you restart by hand.
- `keepAwake` — `system` holds system sleep off while agents work, `display` keeps the screen on too, `off` holds nothing.
- `startAtLogin` — one registration per home starts the daemon when you log in. The daemon applies it as it starts, replacing whatever that home's entry held.

The update preferences and start-at-login are on unless you turn them off, and `keepAwake` defaults to `system`. The same settings appear under **Settings → your host → Daemon → Updates and startup**; see [Updates](/docs/updates) for what an update does.

## Agent providers

Agent providers, both the first-class ones BySpace ships with and custom entries you add under `agents.providers`, are documented on their own page.

See [Providers](/docs/providers) for the mental model and [Supported providers](/docs/supported-providers) for the full list of agents BySpace can launch. For pointing Claude at Anthropic-compatible endpoints (Z.AI, Alibaba/Qwen), multiple profiles, custom binaries, ACP agents, and the `additionalModels` merge behavior, see [Custom providers](/docs/custom-providers). The full field reference lives on GitHub at [docs/custom-providers.md](https://github.com/ByteTrue/byspace/blob/main/docs/custom-providers.md).

## Worktrees

New worktrees are created under `$BYSPACE_HOME/worktrees` by default. To place new worktrees somewhere else, set `worktrees.root`:

```json
{
  "worktrees": {
    "root": "/mnt/fast/byspace-worktrees"
  }
}
```

Relative paths are resolved against `BYSPACE_HOME`. Existing worktrees remain where they are; changing this setting only changes where BySpace creates and discovers BySpace-managed worktrees going forward.

## Bundled web UI

The daemon always serves its embedded web interface from the same HTTP server. There is no flag, environment variable or config key that turns it off, and no static-directory override for the daemon to take.

Opening that interface is separate from starting. `byspace web` opens the running daemon's interface in a browser, `byspace web <link>` opens it at a deep link, and the tray's **Open interface** does the same; starting never opens it. Opening the daemon HTTP origin, for example `http://localhost:6777/`, serves the same app. Static UI files load without daemon auth; API and WebSocket requests still require the configured password.

## Logging

Daemon logging uses separate console and file sinks by default:

- Console: `info` and above
- File (`$BYSPACE_HOME/daemon.log`): `trace` and above
- File rotation: `10m` max file size, `2` retained files total (active + 1 rotated)

```json
{
  "log": {
    "console": {
      "level": "info",
      "format": "pretty"
    },
    "file": {
      "level": "trace",
      "path": "daemon.log",
      "rotate": {
        "maxSize": "10m",
        "maxFiles": 2
      }
    }
  }
}
```

## Password authentication

You can require a password to connect to the daemon. When set, daemon API requests need an `Authorization: Bearer <password>` header and WebSocket clients prove a credential in `hello` after the socket opens; rejected admissions return a structured `hello.rejected` frame. Health checks, CORS preflight, OAuth/MCP routes (which have their own auth), and static UI files are exempt, so the app shell can load while agent data and commands stay protected. See [Security](/docs/security#password-authentication) for the full rules.

The easiest way to set a password is with the CLI:

```bash
byspace daemon set-password
```

This prompts for a password and applies it immediately through the same live RPC the Devices screen uses. Setting or changing the password disconnects other remote sessions while keeping the current session connected; removing it reopens the daemon. The bcrypt hash is persisted to `config.json` without a restart.

Alternatively, set the `BYSPACE_PASSWORD` environment variable (plaintext, hashed automatically at startup):

```bash
BYSPACE_PASSWORD=my-secret byspace daemon start
```

When `BYSPACE_PASSWORD` is set, the password is managed by the environment and cannot be changed from the app or CLI.

Or write the hash directly in `config.json`:

```json
{
  "daemon": {
    "auth": {
      "password": "$2b$12$..."
    }
  }
}
```

Editing the stored hash and running `byspace reload` applies it live; sessions authenticated with the previous password are disconnected without a restart.

### Connecting with a password

The CLI picks up a password from, in order:

1. The `password` query parameter on a `tcp://` host URI:

   ```bash
   byspace --host "tcp://192.168.1.10:6777?password=my-secret" ls
   ```

2. The `BYSPACE_PASSWORD` environment variable, used as a fallback when the host carries no embedded password (works for `localhost:6777`, bare `host:port`, or `tcp://` hosts without a `password=` query):

   ```bash
   BYSPACE_PASSWORD=my-secret byspace ls
   BYSPACE_PASSWORD=my-secret byspace --host 192.168.1.10:6777 ls
   ```

A `password=` in the URI always wins over the env var, so you can keep `BYSPACE_PASSWORD` set globally and still target a different daemon by spelling its password into the URI.

On a mobile device, enter the password in the direct connection setup screen.

## Relay endpoints

A daemon attaches to every enabled Relay endpoint at the same time. The endpoint list is daemon-wide configuration in `daemon.relayEndpoints`. New homes pre-populate one ordinary official entry (`relay_official`, label `Official relay`, address `app.byspace.cc.cd:443`, TLS on) with `enabled: false`. Toggle it, edit it, remove it, or add it back from **Settings → your host → Relay**. An absent `relayEndpoints` key materializes the official entry; an explicitly empty list stays empty.

Each entry has:

- `id` — a stable endpoint identity.
- `label` — the name shown in Relay settings and carried by its Pairing link.
- `address` — the client-facing address, as `host:port` or a `ws://`, `wss://`, `http://`, or `https://` URL. Hostnames lowercase and the port defaults from TLS (443 or 80), so equivalent addresses normalize to one endpoint; invalid and duplicate addresses are rejected.
- `useTls` — whether clients dial `wss://` instead of `ws://`. HTTPS web apps can only dial non-loopback `wss://` endpoints; BySpace warns on `ws://` but still saves it for a local network.
- `internalAddress` and `internalUseTls` — optional private address the daemon dials while Pairing links keep advertising `address`.
- `enabled` — whether the daemon attaches to this endpoint.

Every enabled endpoint has its own outbound connection supervisor and reports `connected`, `reconnecting`, or `error` status with its last error and connected-since time; one unreachable endpoint does not stop the others. **Settings → your host → Relay** edits the list and shows each endpoint's status and Pairing link. Managing the list and Web base URL uses daemon configuration permission; viewing or copying Pairing links uses pairing permission.

Each enabled endpoint produces its own Pairing link and QR code. The link carries the shared daemon identity plus that endpoint's address, TLS setting, and label. Disabled endpoints produce no Pairing link.

### Web base URL

Pairing links open the canonical Web base URL in `app.baseUrl`, independent of the Relay endpoints. Leave it empty to use the hosted app for this build's release channel (`app.byspace.cc.cd` stable, `app-beta.byspace.cc.cd` prerelease). **Settings → your host → Relay** edits it; `byspace onboard --web-origin <url>` writes it and allowlists the origin in `daemon.cors.allowedOrigins`. The trailing slash is trimmed.

The Web base URL only chooses which web app a Pairing link opens. Pasting a Pairing link into any static BySpace web app still reads the Relay endpoint from the link and dials it, not the page origin.

### Launch overrides and CLI onboarding

`BYSPACE_RELAY_ENDPOINT` and `byspace daemon start --relay <host:port|ws(s)://...>` replace the whole persisted endpoint set for that daemon launch with one enabled endpoint; they do not rewrite `config.json`. `BYSPACE_RELAY_USE_TLS=true` or `--relay-use-tls` forces TLS for that launch override. Relay enablement otherwise has no environment variable: edit the endpoint list, or use `byspace onboard`:

- `byspace onboard --relay` enables the official hosted endpoint, adding it back if it was removed.
- `byspace onboard --no-relay` disables every endpoint.
- `byspace onboard --relay-endpoint <host:port|ws(s)://...>` adds or updates that persisted endpoint and enables it without replacing the others.
- `byspace onboard --web-origin <url>` writes the canonical Web base URL and adds the origin to the CORS allowlist.

See [Connectivity](/docs/connectivity) to choose a connection method and [Security](/docs/security) for the relay encryption model.

## Common env vars

- `BYSPACE_HOME`, set BySpace home directory
- `BYSPACE_HOST`, set the daemon target for CLI commands
- `BYSPACE_PASSWORD`, on the daemon, the password to require (plaintext, hashed at startup); on the CLI, the password used to connect when the host URI doesn't include one
- `BYSPACE_LISTEN`, override `daemon.listen`
- `BYSPACE_RELAY_ENDPOINT`, replace the Relay endpoint list for this daemon launch with one endpoint
- `BYSPACE_RELAY_USE_TLS`, use wss for the launch Relay endpoint override
- `BYSPACE_HOSTNAMES`, override/extend `daemon.hostnames`
- `BYSPACE_ALLOWED_HOSTS`, deprecated alias for `BYSPACE_HOSTNAMES`
- `BYSPACE_TRUSTED_PROXIES`, configure trusted reverse proxy ranges for `X-Forwarded-*` headers
- `BYSPACE_LOG_CONSOLE_LEVEL`, override `log.console.level`
- `BYSPACE_LOG_FILE_LEVEL`, override `log.file.level`
- `BYSPACE_LOG_FILE_PATH`, override `log.file.path`
- `BYSPACE_LOG_FILE_ROTATE_SIZE`, override `log.file.rotate.maxSize`
- `BYSPACE_LOG_FILE_ROTATE_COUNT`, override `log.file.rotate.maxFiles`
- `OPENAI_API_KEY`, override OpenAI provider key
- `BYSPACE_LOCAL_MODELS_DIR`, control local model directory

`BYSPACE_*` names are the only accepted environment variables.

## Schema

For editor autocomplete/validation, set `$schema` to:

```
https://app.byspace.cc.cd/schemas/byspace.config.v1.json
```
