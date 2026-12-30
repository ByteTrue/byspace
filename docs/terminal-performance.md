# Terminal performance

How terminal output stays low-latency, what the invariants are, and how to measure before/after any
change. Read this before touching `internal/terminal/`, the terminal paths in
`internal/server/ws_workspace.go`, or `web/src/terminal/runtime/`.

## The pipeline

```
pty (go-pty, internal/terminal/pty.go)
  → 32 KiB read loop; one goroutine per session
  → OSC 633 activity detection + OSC 10/11/12 color replies
  → coalescer: leading-edge synchronous flush, then a 5 ms trailing window
  → VTGrid.Write, revision++, Backlog.Append, subscriber fan-out
  → private worker connection for user Terminals
  → per-sink sender goroutine + overflow gate (internal/server/ws_workspace.go)
  → binary frame [opcode:1][slot:1][payload] (internal/terminal/frames.go)
  → web/src/daemon/daemon-connection.ts → terminal-stream-router.ts
  → TerminalStreamController → terminal-emulator-runtime.ts (xterm.write)
```

The elected daemon starts one private role of the same executable per user Terminal. The PTY, grid and coalescer remain together there across an eligible graceful restart. A wakeup samples the byte backlog from the last delivered revision. Eviction requires a snapshot. Device claims, slot mappings and client grants stay with the daemon and are established afresh. Managed tasks stay in process.
The grid and backlog advance together at publication. Advancing the grid on each read would
put unpublished bytes in a snapshot and repeat them in the next live frame.

On Windows, an app execution alias such as the WindowsApps entry for PowerShell 7 can fail with access denied when the PTY starts inside its Job. Auto skips these aliases before launch and prefers an installed PowerShell 7 executable, then Windows PowerShell, then CMD. An explicit shell that fails to start reports its error. The worker never retries outside the Job.

## Invariants

- **The coalescer is a leading+trailing throttle.** `outputCoalesceWindow` is 5 ms
  (`internal/terminal/pty.go`). The first chunk after idle flushes synchronously; only a
  sustained burst waits for the trailing timer. Trailing-only would add a window to every
  keystroke echo.
- **A flushed batch carries one revision.** Merging happens before `revision++`, so each
  subscriber sees one event per revision.
- **Resume uses a per-sink cursor.** `terminalDelivered` records the last revision each socket
  received and outlives the subscription. On `restore.resume`, the server replays
  `Backlog.Since(revision)`. The gap is capped at `MaxBacklogChars` (1,000,000 bytes per
  terminal) and invalidated by `Backlog.Reset()` or eviction, which force a snapshot.
- **A stalled viewer cannot block the publisher.** The wire gate uses both 256 KiB streamed
  and 4 MiB buffered, treating unknown transport pressure as behind. A separate 256 KiB queue
  limit covers a blocked write that cannot reach the wire gate. Either overflow replaces pending
  output with a screen at its own revision. Advance the cursor only after a successful send.
- **Input-mode tracking runs in the PTY's VT grid.** `ReplayPreamble()` serializes the current
  bracketed-paste, application-keys, mouse, alt-screen, cursor, Kitty keyboard (`CSI >|=|< u`), and
  Windows ConPTY `win32-input-mode` (`CSI ? 9001 h/l`) state from `VTGrid`. The client mirrors
  those modes in `web/src/protocol/terminal-input-mode.ts` and encodes keys in
  `web/src/protocol/terminal-key-input.ts`. Shared fixture cases in
  `internal/terminal/testdata/input-mode-cases.json` keep the Go and TypeScript trackers aligned.
- **Windows ConPTY `OpenConsole.exe` (`1.23`) stops flushing bare ESC once any Win32 input record
  arrives.** Sending even one `CSI ... _` sequence (such as `Shift+Enter`) sets OpenConsole's
  `_encounteredWin32InputModeSequence` flag for the session, swallowing bare `\x1b` and two-byte
  `\x1b<char>` inputs. Keep `Escape` and plain `Alt+<single key>` on Win32 press/release records
  whenever `?9001h` is active, and leave xterm's beta `vtExtensions.win32InputMode` off so Windows
  IME composition and `Ctrl+V` paste stay intact.
- **Client output writes are not serialized per frame.** Plain writes drain back-to-back into
  xterm; only barrier operations (`clear`, `snapshot`, writes carrying `suppressInput`) wait,
  behind a zero-length sentinel write. See `web/src/terminal/runtime/terminal-emulator-runtime.ts`.
- **Snapshot rendering must skip empty-char placeholder cells.** A double-width glyph owns the
  following column; `renderTerminalRow` in `web/src/protocol/terminal-snapshot.ts` skips a
  cell whose `char` is `""` instead of emitting a space.
- **Only the presented pane stays subscribed.** `isTerminalStreamActive` requires the workspace
  to be focused and the pane to be active (`web/src/panels/terminal-pane.tsx`). A hidden pane
  unsubscribes; returning subscribes with `resume: true` so the daemon replays the gap instead
  of resetting. The workspace deck bounds retention with
  `WORKSPACE_DECK_MAX_MOUNTED_WORKSPACES = 10` and
  `WORKSPACE_DECK_INACTIVE_TTL_MS = 10 minutes`
  (`web/src/screens/workspace/workspace-deck-retention.ts`). A different renderer, an
  unavailable transport, a missing cursor, or an evicted gap falls back to a snapshot.
- **Byte resume preserves the existing renderer.** Replay only the gap while the cursor is valid.
  Otherwise restore the grid and requested history once. Capture uses the same retained rows
  (up to 1,000 history rows or 131,072 history cells) even after byte eviction. Preserve split
  parser prefixes across this boundary so the next live frame completes the pending character
  or control sequence.
- **First attach waits for final renderer geometry without stealing PTY ownership.** The emulator
  opens with the DOM renderer and installs WebGL on the next animation frame; their cell metrics
  differ, so do not attach until a measurable fit completes after the swap.
  `subscribe.restore.size` is applied as a `claim` before the snapshot is generated, so include
  it only when the pane may claim now. A pane mounted while the window is blurred omits it.
- **Passive resizes are coalesced, explicit claims are not.**
  `PASSIVE_TERMINAL_RESIZE_COALESCE_MS` is 250 ms and carries only the settled size. Focus,
  click, reflow, drag, and window resize send immediately with `shouldClaim: true`.
- **Terminal size has one daemon-owned claimant.** `claim` takes ownership even when the
  dimensions are unchanged. Only the current owner may update passively. A missing intent may
  fit an unclaimed PTY or the sender’s own PTY
  (`internal/terminal/size_ownership.go`).
- **Palette and size have independent owners.** Only the live binding can claim or update them.
  Answer complete OSC 10/11/12 queries once on PTY arrival, including across reads.
- **JSON input shares the connection reader with binary keys.** A slow PTY write can delay later
  frames on that connection. Concurrent dispatch would allow keys to overtake one another.

## Measuring

There is no standalone benchmark for the Go PTY-to-frame path. Use the daemon metrics for the
server side and the browser specs for user-perceived latency.

### Daemon metrics

Every 30 seconds a `ws_runtime_metrics` line lands in `$BYSPACE_HOME/daemon.log`
(`internal/server/runtime_metrics.go`). Read:

- `outboundBinaryFrameTypesTop` for `terminal_output` and `terminal_snapshot` counts;
- `bufferedAmount` p50/p95/max for socket write backlog;
- `latency` for synchronous per-request dispatch time, not full round-trip latency;
- `goroutines` and `memory` for fan-out cost;
- `eventLoopDelay` for how late the 30-second metrics ticker fired. Despite the retained field
  name, this measures Go scheduler/GC stalls, not terminal frame latency or a JavaScript event
  loop.

### Browser performance specs

The specs are gated behind `BYSPACE_TERMINAL_PERF_E2E=1`:

- `web/e2e/browser/terminal-performance.spec.ts`: a 50,000-line burst must render within 30
  seconds and echo p95 must stay below 150 ms;
- `web/e2e/browser/terminal-keystroke-stress.spec.ts`: per-stage keydown-to-xterm-commit timing,
  zero snapshot frames during the workload, and rAF gap and Long Task budgets below 1,000 ms.

```bash
BYSPACE_TERMINAL_PERF_E2E=1 E2E_WORKERS=1 BYSPACE_TERMINAL_TRANSPORT=direct \
npm run test:e2e --workspace=@bytetrue/web -- \
  e2e/browser/terminal-performance.spec.ts \
  e2e/browser/terminal-keystroke-stress.spec.ts \
  --retries=0
```

Use `BYSPACE_TERMINAL_TRANSPORT=relay` for the local Relay/E2EE path. That mode starts
the local Go relay (`byspace relay`) on a random loopback port via `web/e2e/support/helpers/local-go-relay.ts`. Run the two transports serially with one worker and no retries. Relay numbers
measure the local code path, not Internet round-trip time. Compare percentiles only between runs
on the same runner class; sequence integrity and the one-second frame budgets are the fixed
gates.

Each run attaches a Playwright report with the browser, viewport, OS, architecture, commit,
transport, stage timings, sequence integrity, snapshot/restore counts, and rAF/Long Task
observations. Parse integrity from xterm's canonical buffer after the final sentinel;
concatenated raw frames are not rendered text because Windows ConPTY repaint sequences can repeat
or overwrite cells. Raw frame traces remain the source for transport latency. There is no
dedicated terminal-performance CI job or Windows performance gate today.

## Remaining contention

- A large `agent_stream` message competes with terminal traffic for daemon CPU/GC and with
  terminal rendering for browser main-thread time. See
  [agent-stream-performance.md](agent-stream-performance.md) for that pipeline's budgets.
- Relay-attached browser clients still pay client-side E2EE cost in
  `web/src/daemon/daemon-connection-relay-e2ee-transport.ts`.
