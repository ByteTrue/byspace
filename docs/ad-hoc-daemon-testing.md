# Ad-hoc daemon testing

Reproduce daemon behaviour in an isolated test server without touching the main daemon on port 6777.

**Do not spawn a real daemon to reproduce something.** `byspace daemon start --home <tmp>` is not actually isolated: without `--addr` it resolves the packaged listen address `127.0.0.1:6777`, so it either refuses against the daemon that already owns that port or takes the production port for a throwaway home. A second instance only reports the daemon that owns a home — nothing heals or takes one over — so the app then shows empty data under a new server id until you stop the interloper yourself. Nothing is deleted, but it looks like data loss. Use an in-process Go test server, or a Vitest run, instead.

The ban is on that ad-hoc spawn, not on the approved E2E worker below. When deliberately exercising a real provider or model call against the development home, use `npm run dev:daemon`; see [docs/development.md](development.md#running-the-dev-server). Ordinary browser conformance does not use that home or an existing daemon.

## Disposable browser conformance

Build the same-origin UI and executable in sequence, then run the audit:

```bash
npm run build:daemon-web-ui
npm run build:daemon
npm run audit:browser
```

For a memory-constrained checkout, prefix the builds with `GOMAXPROCS=2 GOFLAGS='-p=1'`. The audit owns one temporary E2E worker and one headless Chromium browser. No Vite server, personal configuration, copied credentials, or existing daemon is needed. The worker uses an OS-assigned loopback port excluding production/development ports and serves the embedded UI itself. Missing embedded assets fail the run instead of falling back to another host.

`scripts/browser-conformance-host.mjs` uses the approved `startIsolatedHostDaemon` helper, not `daemon start`. Native providers are disabled with missing-executable overrides; Pi's command is a controlled local RPC peer, leaving its enabled setting unset to verify the daemon's actual default. Chief remains present, but its schedulers and Telegram integration are off. Relay, tunnel, MCP injection, login registration, provider release checks (`daemon.providerUpdateChecks: false`), and automatic daemon updates are disabled before startup. User/config directories and GitHub configuration are empty temporary directories; inherited integration settings and GitHub tokens are cleared. The runner does not load `.env.test` or run the general E2E suite's GitHub setup.

Provider assertions inspect Provider rows and daemon definitions, never page-wide account/quota labels. The real model picker must select the resolved catalog entry and show its exact declared thinking levels. Chief placement, workspace archive/removal transitions, and protocol-console validation remain hard failures. The runner closes Chromium and the worker even when an assertion throws; cleanup verifies recorded worker/provider PIDs and the listening port are gone, then removes the temporary home. Catchable interruption also closes the worker; no process can clean itself up after a forced OS kill.

Run the assertion regressions and the real-worker failure-cleanup regression separately:

```bash
node --test scripts/browser-conformance-checks.test.mjs
node --test --test-concurrency=1 scripts/browser-conformance.lifecycle.spec.mjs
```

The lifecycle regression requires the same built executable/UI. Neither command contacts an existing host. The explicit operator path remains available when you intentionally want to inspect a particular host:

```bash
npm run audit:browser -- --base http://127.0.0.1:6778
```

That path operates on the supplied host, including temporary workspace transitions; it is not isolated and must not be used as the ordinary verification command. For a separate app origin, set `BYSPACE_CONFORMANCE_DAEMON_BASE` explicitly. It is ignored by the disposable path.

The in-process server is for test code only. A product daemon is the executable itself — `byspace`, or `byspace daemon start` to make sure one is running — never a `Server` constructed directly.

## Multiple daemons and the browser (end-to-end)

Some behaviour only exists once two real daemons and a browser are in the loop: host-list sync, tunnel authorization, the pairing flow, a password gate that only a relay connection hits. Unit tests and the in-process server below run one daemon, so they cannot see it. Two real bugs in the host-sync epic — a dropped direct-connection password, and a CLI command that booted the production home — showed up only on this path.

Run it locally without touching 6777. Build the binary first (`go build -o .dev/bin/byspace.exe .`), then:

```bash
# a relay the two daemons meet on
./.dev/bin/byspace.exe relay --addr 127.0.0.1:8791 &

# two daemons, each with its own home and port, both pointed at that relay
./.dev/bin/byspace.exe --addr 127.0.0.1:8792 --home "$TEMP/v2a" --relay ws://127.0.0.1:8791/ws &
./.dev/bin/byspace.exe --addr 127.0.0.1:8793 --home "$TEMP/v2b" --relay ws://127.0.0.1:8791/ws &

# the web app, pointed at daemon A
BYSPACE_LISTEN=127.0.0.1:8792 npm run dev:app &
```

Drive the browser with the Playwright MCP server. The form fields carry `data-testid`s (`welcome-direct-connection`, `direct-password-input`, `tunnels-add-listen-host`, ...) — click and fill through those, and read state back with `page.evaluate(() => JSON.parse(localStorage.getItem('@byspace:daemon-registry')))`.

Two rules that keep this off the production home:

- **Every daemon gets its own `--home` under a temp dir and a port that is not 6777 or 6778.** The root command takes `--addr` explicitly and `daemon start` forwards it, but `daemon start` is still the spawn this doc bans: launch the executable directly, so the daemon you started is one you can see and stop.
- **Do not run `byspace pair`, `onboard`, or any CLI command that resolves a home without pointing it at the temp home.** A command that cannot reach its `--addr` falls back to reading a home, and `--home` unset resolves to `~/.byspace`. That is how `pair` once booted the production home. To get a second daemon's pairing link, read `server-id` and `daemon-keypair.json` from its temp home directly, or pass `--home "$TEMP/v2b"`.

Stop the daemons and the web app when done and remove the temp homes. Confirm 6777 is still the production PID before and after.

### The relay handshake the browser actually performs

`scripts/e2e-relay-client-check.mjs` drives the shipped TypeScript relay channel (`web/src/daemon/e2ee`) against a real daemon through a real relay. Run it after changing anything in the e2ee handshake, the relay auth path, or the binary-frame gates:

```bash
BYSPACE_HOME=$TEMP/v2a ./.dev/bin/byspace.exe relay --addr 127.0.0.1:8791 &
BYSPACE_HOME=$TEMP/v2a ./.dev/bin/byspace.exe --addr 127.0.0.1:8792 --home $TEMP/v2a --relay ws://127.0.0.1:8791/ws &
printf 'pw\npw\n' | ./.dev/bin/byspace.exe daemon set-password --addr 127.0.0.1:8792
E2E_HOME=$TEMP/v2a E2E_PASSWORD=pw node scripts/e2e-relay-client-check.mjs
```

It checks two things a Go test cannot see. First, the daemon's per-session e2ee challenge: the Go client answers it, so the Go relay tests keep passing while the TypeScript client stays silent and every browser frame is dropped. Second, the terminal gate: the probe sends terminal input from a socket that proved no password, and the daemon's `ws_runtime_metrics` line must keep `sessions.terminals` at 0. `E2E_SKIP_AUTH=1` leaves out the authenticated control, which is what you want on a fresh daemon; a full run ends with `terminals` at 1.

Use a fresh `connectionId` per run (the script does, from a timestamp). A reused one lets a socket left over from an earlier run receive frames meant for this one, which looks like a decryption failure.

`scripts/e2e-host-replica-check.mjs` covers the other half: start one daemon (`./.dev/bin/byspace.exe --addr 127.0.0.1:8792 --home $TEMP/h`) and run it with no relay. It drives `hosts.sync.exchange` through `web/src/daemon/daemon-connection.ts` against that daemon and checks the record round trip: write, read back, delete leaving a tombstone, a record carrying a password refused, a carried record merged in from another replica, and the 256 KB cap. Run it after changing anything in `internal/hostsync` or the sync RPC.

## In-process test server (Go)

`newTestServer(t, homeDir)` builds a `Server` against a temp home and registers `Close` on the test's cleanup, so nothing survives the run and no port is bound until you ask for one. It lives in `internal/server/cli_credential_test.go:113`; nine test files use it.

```go
func TestSomething(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	// ... drive srv directly, or expose it over a real socket:
	ts := httptest.NewServer(srv)
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	// websocket.Dial(ctx, wsURL, ...) — see TestWebSocketHandshakeEchoesTheBearerSubprotocol
}
```

Run one file: `go test ./internal/server -run TestSomething`. The temp home is the isolation; there is no port to collide on unless you create the `httptest` server, and that one takes an OS-assigned port.

## Gotchas

- **Provider snapshots are async.** Providers are probed in the background after start, so an early `get_providers_snapshot_request` returns `status: "loading"` for most entries. Poll until the provider you care about settles.
- **ACP providers spawn real processes.** Probing an ACP provider (e.g. Gemini with `extends: "acp"`) runs its binary, which must be installed and on PATH, and takes 5–15 seconds. Default suites use the built-in mock provider instead.
- **`fetch_agents_request` before most reads.** The session expects that handshake first; without it some requests appear to hang.
