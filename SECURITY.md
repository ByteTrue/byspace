# Security

BySpace follows a client-server architecture, similar to Docker. The daemon runs on your machine and manages your coding agents. Clients (the web app/PWA or CLI) connect to the daemon to monitor and control those agents.

Your code never leaves your machine. BySpace is a local-first tool that connects directly to your development environment.

## Architecture

The BySpace daemon can run anywhere you want to execute agents: your laptop, a Mac Mini, a VPS, or a Docker container. The daemon listens for connections and manages agent lifecycles.

Clients connect to the daemon over WebSocket. There are two ways to establish this connection:

- **Relay connection** — The daemon connects outbound to every enabled Relay endpoint, and clients meet it there. No open ports required.
- **Direct connection** — The daemon listens on a network address and clients connect directly.

## Relay threat model

The relay is designed to be untrusted. All traffic between your phone and daemon is end-to-end encrypted. The relay server cannot read your messages, see your code, or modify traffic without detection. Even if the relay is compromised, your data remains protected.

### How it works

1. The daemon generates a persistent Curve25519 keypair on first run and stores it at `$BYSPACE_HOME/daemon-keypair.json` with mode `0600`
2. The pairing URL (rendered as a QR code or opened directly) carries the daemon's public key in its URL fragment (`https://app.byspace.cc.cd/#offer=...`). Fragments are not sent to the web server, so `app.byspace.cc.cd` never sees the key.
3. When the phone connects via the relay, it generates a fresh ephemeral Curve25519 keypair and sends an `e2ee_hello` message containing its public key. The daemon will not process any application messages until this handshake completes.
4. Both sides perform a Curve25519 ECDH key exchange to derive a shared key. All subsequent messages are encrypted with XSalsa20-Poly1305 (NaCl `box`). The encrypted bundle is `[24-byte nonce][ciphertext]`. Application text is carried as base64 ciphertext in WebSocket text frames and application binary as raw ciphertext in WebSocket binary frames.

The WebSocket opcode is preserved end to end; the receiver never guesses whether authenticated plaintext is text or binary from its byte contents. The plaintext handshake remains WebSocket text and contains only public keys and, in `e2ee_ready`, a per-session challenge nonce.

The relay sees only: IP addresses, timing, message sizes, session IDs, and the plaintext `e2ee_hello` / `e2ee_ready` handshake frames (which contain only public keys and the challenge nonce). Connected-host relay offers pin the remote daemon's public key and use this same E2EE inside the channel; v3 offers also carry a `routeId` and `minimumSecurityMode`, so the relay sees only the route identifier and never the offer key or content. It cannot read message contents, forge messages, or derive encryption keys from observing the handshake.

### Why the relay can't attack you

The daemon requires a valid cryptographic handshake before processing any commands. A compromised relay cannot:

- **Impersonate the daemon to your phone** — Without the daemon's secret key, it cannot derive the shared key, so any traffic it injects fails authenticated decryption on the phone
- **Send commands as you** — The daemon only accepts traffic that decrypts and authenticates under a shared key derived with its own secret key. The phone's keypair is ephemeral per connection, so there is no persistent phone-side secret to steal; protection comes from the daemon's secret key never leaving the daemon.
- **Read your traffic** — All messages are encrypted with XSalsa20-Poly1305 (NaCl box) after the handshake
- **Forge messages** — NaCl box provides authenticated encryption; tampered messages are rejected
- **Replay old messages across sessions** — Each session derives fresh encryption keys, so ciphertext from one session cannot be replayed into another session. Within a live session, replay protection is not yet implemented; the protocol uses random nonces and does not track nonce reuse or message counters.

### Trust model

The QR code or Pairing link is the trust anchor. It contains the daemon's public key, which is required to establish the encrypted connection, and names one Relay endpoint. Treat each link like a password — don't share it publicly.

## Local daemon trust boundary

By default, the daemon binds to `127.0.0.1`. With no password configured, the local control plane is trusted by network reachability — anything that can reach the daemon socket can control the daemon. This is the same security model Docker documents for its daemon: the security boundary is access to the socket or listening address.

The daemon also supports an optional host password (set in Devices, via `auth.password` in `config.json`, or the `BYSPACE_PASSWORD` env var). The password is stored bcrypt-hashed and is subject to the password policy (8+ characters, non-whitespace, at most 72 UTF-8 bytes, valid UTF-8). When configured, every daemon API HTTP request must carry `Authorization: Bearer <password>`. WebSocket clients prove a credential in `hello` after the socket opens: the host password, an enrolled Ed25519 device key proof (`byspace-device-auth/1` transcript), an invitation token, an owner-IPC local credential, or an agent credential. Missing, incorrect, revoked, expired, or unsupported admissions are answered with a structured `hello.rejected` frame (reason, accepted methods, optional message and recovery action) and the socket closes with the refusal close code. A `hello.sessionPermissions` ceiling can only narrow the credential's permissions; routed and host-link sessions also carry a source identity. Relay connections carry the same hello inside the E2EE channel, so the relay never sees the password, and a daemon with no password refuses anonymous relay sessions unless a device credential, invitation, or agent credential admits them under policy. Health, OAuth/MCP routes (which have their own auth, including `/_internal/mcp/agents` for per-agent capability tokens), and CORS preflight are exempt. The password is intended for direct-TCP exposure; it is **not** a substitute for the relay's E2E encryption on untrusted networks. Local CLI and tray doors reach the daemon through an owner-only IPC socket (0600 socket in a 0700 runtime directory) or a per-run Windows named pipe published in the daemon pid record whose protected DACL grants only the owning user; OS ownership is the credential there. Local Web UI serves static assets before auth and uses the host password for API/WebSocket access; its bootstrap hint materializes the request's default port, and it does not serve SPA HTML for `/mcp`, `/.well-known/*` or `/_internal/*` paths.

Access control adds accounts (owner or collaborator roles with explicit semantic permissions), hashed single-use invitations, revocable device/credential records, session scopes, and an access policy (`open`/`protected`, optional `relayRequiresAuth`). Session scopes are enforced both inbound on all resource-bearing request families and outbound on events and directory entries, and a remote caller without a proven device cannot turn on protection or relay auth (the way-back-in guard). Password changes, policy transitions, permission changes, and credential/account revocations evict sessions and pending handshakes and revoke related host channels, host routes, host links and network tunnel tickets/sessions. Host-link channels apply bounded flow control and acknowledgments (32 MiB channel, 4096 pending frames, 256 MiB shared, 64 MiB parent backpressure), intersect permissions with the parent caller, enforce route/channel caps, verify downstream server identity and rejections, and only admit routed `tunnel_hello` with `workspace.write`. Stored secrets are hashes only: passwords are bcrypt, invitations, agent CLI credentials, and MCP/agent-MCP tokens are SHA-256 hashed, and MCP OAuth client IDs are HMAC-signed with a 32-byte file-stored key. A damaged OAuth signing key disables sign-in rather than being replaced.

Network tunnel tickets are short-lived, single-use, permission-scoped, and admitted through `tunnel_hello` (including as the first frame of a routed host channel with `workspace.write`); destination policy rejects cloud metadata, link-local, and IPv4-mapped addresses. Stream flow control returns connection-level receive credit when a stream closes, bounds inbound queues and applies send high-water/backpressure, and exposure lifecycle delivers final error/closed snapshots. Built-in Cloudflare Tunnel and Tailscale Funnel providers run local CLIs (`BYSPACE_CLOUDFLARED_PATH` / `BYSPACE_TAILSCALE_PATH` override discovery); third-party plugin tunnel loading is a permanent non-goal. Tailscale extra listeners share the daemon's auth checks and host allowlist. MCP Server bearer tokens and OAuth-issued tokens are permission-scoped and revocable; OAuth uses PKCE S256, single-use short-lived authorization codes, bounded/expiring owner approvals, and one-time approval codes, and expired approvals are pushed on timers. The `/mcp` catalog exposes 40 permission-filtered tools with precise schemas and structured outputs; `/_internal/mcp/agents` binds hashed per-agent capability tokens to active agents and shares the throttled password limiter for owner fallback. Tunnel-exposed MCP requires bearer tokens or OAuth and runs on an isolated loopback-only listener serving only MCP/OAuth routes. Diagnostics reports redact sensitive values and offer/connect/invite/route/preimage/grant/token secrets and show connection failure classification. MCP Hub, plugin authentication/runtime, and third-party tunnel plugins remain separate by decision ([ADR-0009](docs/adr/0009-pairing-and-authorization-match-upstream.md), [ADR-0010](docs/adr/0010-parity-completion-boundaries.md)).

Connected clients are trusted operators of the daemon user. File previews follow that authority: a preview request may read any regular file the daemon process can read, while keeping path normalization and symlink checks in the daemon file service. Workspace-relative paths remain a UI convenience, not a security boundary.

When BySpace checks out a change request from a different repository, it does not run that workspace's `byspace.json` setup, automatic terminals, named scripts, or teardown until you explicitly run setup for that workspace. The decision lasts for the workspace and does not re-prompt after new commits. Same-repository changes, ordinary branches, local workspaces, agent launches, terminals, explicit shell commands, and metadata-generation instructions are outside this gate.

If you expose the daemon beyond loopback, such as by binding to `0.0.0.0`, forwarding it through a tunnel or reverse proxy, or publishing it from a Docker container, you are responsible for restricting and securing that access. Set a host password and enable access control; keep MCP Server bearer tokens or OAuth on whenever its tunnel is configured.

The official container serves the web UI (static files) and an optional
self-hosted relay from one image. It runs no agents, so it holds no
credentials. If you run the daemon in your own container (see
[docs/docker.md](docs/docker.md)), it runs as whatever user your image chooses;
the same loopback-trust and password rules apply.

For remote access, use the relay connection. It is the supported path for reaching the daemon off-machine, and it adds end-to-end encryption plus a pairing handshake before commands are accepted.

Host header validation and CORS origin checks are defense-in-depth controls for localhost exposure. They help block DNS rebinding and browser-based attacks, but they do not replace network isolation.

## DNS rebinding protection

CORS is not a complete security boundary. It controls which browser origins can make requests, but does not prevent a malicious website from resolving its domain to your local machine (DNS rebinding).

BySpace validates the `Host` header on every HTTP request and every WebSocket upgrade against an allowlist (Vite-style semantics). By default, only `localhost`, `*.localhost`, and any literal IP address (IPv4 or IPv6) are accepted. Additional hostnames can be configured via `hostnames` in `config.json` or the `BYSPACE_HOSTNAMES` env var. Entries beginning with `.` match a domain and its subdomains; the value `true` disables the allowlist entirely. Requests with unrecognized hosts are rejected with `403 Host not allowed`.

## HTML file preview

Previewing an `.html` file in the file pane renders it as a page, so markup an agent wrote — or markup that arrived with a repo you cloned — executes when you open it. The preview is built to contain that, not to trust it.

The document loads with an opaque origin and a policy that permits inline script and style and refuses everything else: no remote script, font, image, or media; no `fetch`, XHR, WebSocket, or beacon; no form posts; no plugins; no nested frames. It has no access to BySpace's DOM, cookies, or browser storage. The preview supplies in-memory `localStorage` and `sessionStorage` methods for controls in that document. Switching to Source and back keeps the unchanged document. Loading changed markup or closing the document discards that memory. It cannot navigate the top window, and it cannot open popups. It cannot read any file but itself.

One gap remains on web and desktop: a sandboxed document may navigate _itself_, and no CSP directive in current browsers prevents that. `navigate-to` was dropped from CSP Level 3 and is not enforced, and `<meta http-equiv="refresh">` needs no script at all. A hostile page can therefore reach a server by navigating away, carrying data available inside the preview, such as its own contents, browser and device properties, user input inside the page, and your IP address. It cannot read BySpace, another file, storage, or cookies.

If you don't trust a page, read it in `Source`, which executes nothing. Source is available as an editable view on supported web hosts and a read-only view everywhere else.

## Agent authentication

BySpace wraps agent CLIs (Claude Code, Codex, OpenCode) but does not manage their authentication. Each agent provider handles its own credentials. BySpace never stores or transmits provider API keys. Agents run in your user context with your existing credentials.

## Forge host trust

BySpace only talks to a forge host that is either a known cloud host or one the forge CLI is already authenticated to. It never probes or routes credentials to an unauthenticated, remote-derived host.

## Reporting vulnerabilities

If you discover a security vulnerability, report it privately through [GitHub Security Advisories](https://github.com/ByteTrue/byspace/security/advisories/new). Do not open a public issue.
