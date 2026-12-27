---
title: Connectivity
description: Connect a BySpace client to your daemon through SSH, the relay, or Tailscale.
nav: Connectivity
order: 4
category: Getting started
---

# Connectivity

Your BySpace app connects to the daemon running on your computer or server. A daemon can attach to several Relay endpoints at once, and each device keeps its own ordered route list to every Host. The daemon and CLI can also reach a daemon through SSH or named-pipe host targets. Mobile clients can connect through the BySpace relay or directly with Tailscale.

This is client-to-daemon transport. The upstream Hub service that started agents from GitHub, Slack, and Discord events was retired.

- [SSH and named pipes](#ssh-and-named-pipes)
- [BySpace relay](#byspace-relay)
- [Routes and route priority](#routes-and-route-priority)
- [Daemon tunnels](#daemon-tunnels)
- [Tailscale](#tailscale)
- [Notifications](#notifications)

## Notifications

Open **Settings → Notifications** and allow notifications in the browser. By default, BySpace alerts you when an agent requests permission, an agent encounters an error, or a terminal needs input. Turn on **Agent finished** or **Terminal finished** if you also want completion alerts. **Hide previews** keeps names, paths and activity text out of alerts. These settings apply to this browser across Hosts and do not change sidebar attention.

To get alerts when BySpace is closed, enable **Browser notifications** for each Host you want. On iPhone or iPad, open BySpace from the Home Screen first. Reopen BySpace to renew background delivery if it has been more than 48 hours since the last connection. After changing privacy settings while offline, reconnect to the Host to sync them.

## SSH and named pipes

SSH transport connects to an existing daemon through your local OpenSSH client. It does not install, start, or configure BySpace on the remote host. Named-pipe targets use `pipe://` (or a Windows `\\.\pipe\...` path).

The web/PWA app hides the Remote SSH entry and rejects `ssh://` in the direct connection form. Stored Remote SSH connections from an older build remain visible in the host's Connections list as unsupported, with a Remove action.

Configure SSH authentication before connecting:

1. Start the BySpace daemon on the remote host.
2. Confirm `ssh user@host` works with a key or SSH agent. BySpace uses non-interactive SSH and follows your OpenSSH config.
3. Confirm the remote host key once in a terminal. BySpace fails closed on host-key verification or SSH authentication errors instead of prompting interactively.

The CLI and connected-host registry accept an SSH URI, preserving the SSH username:

```bash
byspace --host ssh://user@host ls -a
byspace --host ssh://user@host:2222 ls -a
byspace --host 'ssh://user@host:2222?daemonPort=7777&password=my-secret' ls -a
```

The daemon is expected at `127.0.0.1:6777` on the remote host; the port in the SSH URL is the SSH server port and `daemonPort` selects the remote daemon port. Put `--host` before the command for one-off CLI use, or register a connected host:

```bash
byspace host add 'ssh://deploy@build-box:2222?daemonPort=7777' --label build-box
byspace host add 'pipe:///run/byspace/direct.sock' --label local-pipe
```

`byspace daemon status` checks only the local daemon; use `byspace --host ssh://user@host ls` to verify a remote connection. `byspace --host ssh://user@host run --cwd /path/on/remote ...` requires a working directory that exists on the remote host.

## BySpace relay

The relay works without Tailscale, port forwarding, or network configuration. Traffic is end-to-end encrypted. A daemon attaches to every enabled Relay endpoint at the same time, so the hosted relay and self-hosted relays are one daemon-wide list. New installations pre-populate the official hosted endpoint, disabled until you enable it.

### Manage Relay endpoints

Open **Settings → your host → Relay** to view, add, edit, disable, or remove Relay endpoints. Each endpoint has a label, an address (`host:port` or a `ws://`/`wss://` URL), a TLS setting, an enabled switch, and an optional internal address the daemon dials while Pairing links keep advertising the public address. Addresses normalize to lowercase hosts and the port implied by TLS; invalid or duplicate addresses are rejected. An unreachable endpoint can still be saved and shows its error while it retries.

Every enabled endpoint attaches at once with its own `connected`, `reconnecting`, or `error` status, last error, and connected-since time. Changes apply live without restarting unchanged endpoints. Managing Relay endpoints and the Web base URL uses daemon configuration permission; viewing or copying Pairing links uses pairing permission.

Each enabled endpoint has its own Pairing link and QR code, shown on the Relay page and printed by `byspace pair`. The link carries the daemon identity plus that endpoint's address, TLS setting, and label. Opening it uses the configured Web base URL; pasting it into any BySpace web app still dials the relay named inside the link, not the page origin. HTTPS web apps can only dial non-loopback `wss://` endpoints, so use a TLS relay there.

### Web base URL

The Relay page also sets the canonical Web base URL that every Pairing link opens. It is independent of the Relay endpoints: use the hosted Cloudflare app while attaching to a self-hosted VPS relay, or point links at your own web app. Leave it empty for the hosted app of this build's release channel. `byspace onboard --web-origin <url>` writes the same value from the CLI.

### Enable relay from the web app

1. Open **Settings → your host → Relay**.
2. Enable the official relay endpoint, or add and enable a self-hosted endpoint.
3. Scan the QR code for that endpoint with BySpace on your phone, or copy its Pairing link and choose **Paste pairing link** in the phone app.

### Enable relay from the CLI

```bash
byspace onboard --relay
```

`--relay` enables the official endpoint (and adds it back if removed). Use `--relay-endpoint your-relay.example.com:443` to add or update a self-hosted endpoint and enable it; the other endpoints stay in the list. `--no-relay` disables every endpoint.

Then print the Pairing links:

```bash
byspace pair
```

BySpace prints a QR code and Pairing link for each enabled Relay endpoint. Use `--relay <label|address>` to filter to one endpoint and `--no-qr` to print only links. `byspace pair` prints links for the daemon as it is configured and does not enable the relay. Scan a QR code with BySpace on your phone, or choose **Paste pairing link** in the phone app.

## Routes and route priority

A Host saves every route on this device in one ordered list: Relay routes and direct, Tailscale, socket, pipe, and routed connections together. Drag routes in **Settings → your host → Connections** to set priority. Saved order is the automatic priority model; latency never reorders it.

In automatic mode, the client probes the saved routes in parallel on connect or reconnect and uses the first healthy route in that order. Once connected, it stops probing other routes and never switches for lower latency. If the active route drops, automatic mode runs the selection again and retries when no route is healthy.

Pin one route to force it: a pinned route bypasses the saved order, is used exclusively, and never falls back to another route. When unavailable, the Host stays visibly disconnected with its failure reason and retries only that route. Unpin it to return to automatic selection; reordering while a route is pinned keeps the pin. The selection badge on Connections shows **Automatic** or **Pinned to <route>**.

Each route shows its last-known end-to-end probe latency. The value refreshes on connection probes and reconnects, or when you press **Test**; a connected route does not measure latency in the background. Failed routes keep structured failure details on the row and in diagnostics.

Pasting a second Pairing link for the same Host and Daemon key adds another Relay route instead of creating a second Host, updates a saved route with the same normalized endpoint, and takes the Relay endpoint label as the route name. A Pairing link with a different Daemon key asks for the existing identity-change confirmation. On a connected Host, **Relay endpoints on this host** lets you add one Relay route with one action; routes are never added automatically.

Creating an **Invitation** chooses one target — one Relay endpoint, direct, or Tailscale — and issues one single-use invitation link for that choice. One Invitation token never backs multiple relay links.

## Daemon tunnels

A daemon tunnel forwards a port on a remote daemon's machine to a local port on
your machine — for example, a dev server running in another studio. The tunnel
travels the connection path your app uses to reach that daemon, end-to-end
encrypted. **This is an experimental feature and is off by default.**

Requirements:

- Both daemons require authentication for the connection (set a host password, or admit the peer with a device credential or invitation).
- Tunnels are enabled on both daemons (experimental). Open **Tunnels** on each
  machine and press **Enable**, or set `daemon.tunnel.enabled: true` in
  `config.json`.

If your `config.json` still has `daemon.tunnel.allowedPorts` or
`daemon.tunnel.allowedTargets`, delete them: the daemon ignores them now, and
the schema flags them as unknown.

When your app reaches the remote daemon through a Relay route, tunnels go through
that Relay endpoint too; a direct connection carries them directly. Traffic
stays end-to-end encrypted either way.

To create one, open **Tunnels** on any host you are connected to, press
**Add tunnel**, and choose both ends: **Listen on** is the host that opens the
local port, **Port host** is the host whose port is exposed. Either direction
works, so a rule can run from a host that is not the one you are looking at.
**Remote host** (defaulting to that host's own machine) reaches another machine
on its network. The tunnel is persistent: it reconnects on its own after either
daemon or the relay restarts.

## Tailscale

Install [Tailscale](https://tailscale.com/download) on the daemon machine and your phone. Sign in to the same tailnet on both devices.

### 1. Find the daemon machine's Tailscale IP

Run this on the daemon machine:

```bash
tailscale ip -4
```

Copy the address it prints. The example below uses `100.101.102.103`.

### 2. Configure the daemon

Open `~/.byspace/config.json` and set `daemon.listen` to the Tailscale IP:

```json
{
  "$schema": "https://app.byspace.cc.cd/schemas/byspace.config.v1.json",
  "version": 1,
  "daemon": {
    "listen": "100.101.102.103:6777"
  }
}
```

Keep the other settings already in the file. If it has a `daemon` object, add `listen` inside that object.

To restrict access with a password, see [Password authentication](/docs/configuration#password-authentication).

Restart the daemon:

```bash
byspace daemon restart
```

If BySpace Desktop manages the daemon, use **Settings → your host → Overview → Restart daemon**.

### 3. Connect the phone app

1. Connect Tailscale on your phone.
2. Open BySpace and go to **Settings → Add host → Direct connection**.
3. Enter the Tailscale IP in **Host**.
4. Enter `6777` in **Port**.
5. Leave **Use SSL** off and select **Connect**.

If the host was already paired through the relay, BySpace adds the direct connection to the same host.

## Troubleshooting

- **A Relay endpoint stays disconnected:** Open **Settings → your host → Relay** and read its status and last error. Every enabled endpoint attaches independently, so one failing does not stop the others; fix its address or TLS setting and save, or disable it.
- **The Host uses a route you did not expect:** Open **Settings → your host → Connections** and check the saved order and pin. Automatic selection takes the first healthy route in saved order, not the lowest latency; a pinned route never falls back. Press **Test** to refresh the last-known latency on every route.
- **Pairing links open the wrong web app:** Set the Web base URL in **Settings → your host → Relay**, or run `byspace onboard --web-origin <url>`. A Pairing link pasted into another web app still dials the Relay endpoint embedded in the link.
- **SSH authentication failed:** Run `ssh user@host` in a terminal and fix the key, agent, host key, or `~/.ssh/config` entry there. BySpace does not prompt for SSH passwords.
- **SSH connects but BySpace is refused:** Run `byspace daemon status` on the remote host. SSH transport does not start the daemon.
- **Connection timed out:** Check that Tailscale is connected on both devices and that you used the daemon machine's Tailscale IP.
- **Connection refused:** Run `byspace daemon status` and confirm the daemon is running on the configured IP and port.
- **Config change has no effect:** Run `byspace reload`. `daemon.listen` is a startup setting, so restart when the command reports it.
