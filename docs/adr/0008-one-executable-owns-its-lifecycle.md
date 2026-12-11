# One Executable Owns Its Lifecycle

BySpace is one executable that is the daemon, the CLI and the tray at once, and headed and headless differ only by whether a tray is shown. We now keep that executable's lifecycle in the daemon process alone: release lookup, download, install, the pending-restart state, the idle watcher and the restart handoff. The CLI, the tray menu and the web settings are doors. A door triggers that one implementation and renders the state snapshot it returns, so doors differ in intent and never in implementation: `byspace update` installs, "Check for updates" in the tray and on the web card checks and respects the no-auto-download preference, and `byspace update check` only reports. When no daemon is running, the same core runs in the CLI process: it installs the executable that process runs from, and there is nothing to restart.

An update installs the new executable at once and never restarts on its own. The running image keeps serving until the idle watcher finds nothing busy and relaunches the daemon, and a pending restart waits for as long as work is in progress. Only the running daemon's executable is replaced; a CLI running from a different file reports both paths and versions instead of updating a second one. An explicit restart is immediate and unconditional, and a restart request is honoured even when another one is already pending.

Running the executable is the daemon. There is no foreground or background mode and no separate headless server command, and a second launch for the same home reports the running daemon and exits. The update preferences, keep-awake and start-at-login live in the daemon's configuration behind one channel. The web app shows one update card per Host, acting on that Host's daemon, and no longer treats the daemon that serves the page as a lifecycle input.

This extends [ADR-0003](0003-unified-release-binaries-and-windows-settle.md), which ships the single executable: that executable owns its lifecycle, and the Windows first-run settle and forward now runs at process start instead of only in the tray host.

## Considered Options

- **One update implementation per door** — a CLI self-updater, a tray updater and a daemon update RPC: rejected because the three disagreed on version gating, checksum enforcement, which executable they replaced and what the user saw. `byspace update` left a new file beside a daemon still running the old image, while the web button restarted at once and ended running Agent sessions.
- **Install and restart in one step**: rejected because an update that ends running Agent sessions destroys work in progress. Installing now and relaunching at the next idle moment keeps both, and "Restart now" covers the user who wants it immediately.
- **Stage the new executable and swap it at quit**: rejected because a staged file can be forgotten, and the daemon then reports a version it is not running. Installing at once and holding one pending-restart state makes "installed" mean the same thing at every door.
- **A headless server command beside the tray command, with a supervisor that attaches to, heals or kills an external daemon**: rejected because one executable produced two kinds of process, and attach, take-over and external termination existed only to reconcile them. Stop could not stop a tray-hosted daemon at all.
- **A desktop settings file beside the daemon's configuration RPC**: rejected because two stores for the same preferences disagree. The update preferences, keep-awake and start-at-login belong in the daemon's configuration.
- **Hiding the update card for the daemon that serves the page**: rejected because a remote Host's daemon then could not be updated the way the local one is.

## Consequences

- Lifecycle behaviour is implemented and tested once, on the daemon side, and doors are tested as triggers and renderers. Two repository guards keep it that way: lifecycle logic may exist only on the daemon side, and every door of every lifecycle verb only triggers the daemon.
- The pending-restart state is one snapshot that `byspace daemon status`, the tray and the web card render. There is no undo, because the executable is already replaced. An install is refused when the release publishes no checksum, when the target is not newer, or when the running build is not a release build.
- The daemon and the app ship together, so the protocol renames that follow this model need no compatibility shims.
- The desktop settings file is ignored rather than migrated, so those preferences start from their defaults.
- A second launch for the same home no longer attaches to or kills the running daemon. Separate homes and ports stay independent, so a development daemon and a production daemon still coexist.
- The relay role of the executable, its static directory option and the hosted web deployment are unchanged.
