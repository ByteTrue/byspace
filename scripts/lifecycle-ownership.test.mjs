import assert from "node:assert/strict";
import test from "node:test";

import {
  IMPLEMENTATION,
  PREFERENCE_KEYS,
  bodyOf,
  implementationOffenders,
  matches,
  productSources,
  readSource,
  stripComments,
} from "./lifecycle-surface.mjs";

// One executable owns its lifecycle (docs/adr/0008-one-executable-owns-its-lifecycle.md). The
// daemon process looks a release up, downloads it, verifies it, installs it, holds the
// pending-restart state, watches for idleness and hands a restart to its successor; every door
// only triggers it. This guard fails when update, restart or start logic appears anywhere else:
// the second download path, the second lock file, the second settings store, the entry point that
// opens the interface on start or that restarts on its own.
//
// Each test names the fork it catches, so a failure says what came back rather than "a pattern
// matched". The companion guard, scripts/lifecycle-entrypoints.test.mjs, checks the other half:
// every door of every lifecycle verb only triggers the daemon.

const describe = (hits) => hits.map((hit) => `${hit.where}:${hit.line} — ${hit.text}`);

function assertNoImplementation(ids, because) {
  const offenders = implementationOffenders(ids);
  assert.deepEqual(
    describe(offenders),
    [],
    `${because}:\n${offenders
      .map(
        (offender) =>
          `  ${offender.where}:${offender.line} does ${offender.what} itself (${offender.text})`,
      )
      .join("\n")}`,
  );
}

// Code, not notes: a comment that mentions a retired symbol must not fail a guard on its own.
function codeOf(file, symbol) {
  const located = bodyOf(file, symbol);
  assert.ok(located, `${file} no longer declares ${symbol}`);
  return stripComments(located.body);
}

test("update logic exists only on the daemon side", () => {
  // The fork: a CLI self-updater, a tray updater or a web download that looks the release up and
  // installs it beside the daemon's own path. The three disagreed on version gating, checksum
  // enforcement and which executable they replaced, which is why there is one.
  assertNoImplementation(
    ["update-primitives", "release-feed", "update-core"],
    "a second update path appeared outside the daemon",
  );
  assert.ok(
    matches(/\bNewUpdateCore\(/, { files: (file) => file.startsWith("internal/server/") }).length >
      0,
    "the daemon no longer builds its update core, so this guard would pass on an empty surface",
  );
});

test("a restart is handed to the process owner, and only the owner spawns the successor", () => {
  // The fork: an entry point that relaunches the executable itself, takes a lock of its own or
  // asks the server to restart from somewhere other than the idle watcher. A server cannot
  // restart itself, and two processes must never fight over one daemon.
  assertNoImplementation(
    ["successor-spawn", "pid-lock", "control-queue", "restart-request"],
    "a second restart implementation appeared outside the daemon process",
  );
});

test("only the daemon process and the CLI's daemon verbs start or signal a process", () => {
  // The fork: a tray that relaunches itself, or a command that kills and starts a daemon instead
  // of asking it. `daemon start` has nobody to ask, and `daemon stop` / `daemon restart` signal
  // only after the daemon could not be asked — the entry-point guard asserts that order.
  assertNoImplementation(
    ["start-spawn", "signal"],
    "an entry point starts or signals a daemon process itself",
  );
});

test("starting never opens the interface", () => {
  // The fork: launching BySpace opens a browser as a side effect, so a headless machine, a
  // container and a service manager all end up with a window they never asked for. Opening is a
  // tray action and a command.
  const offenders = [];
  for (const [file, symbol] of [
    ["internal/cli/daemon_process.go", "runDaemonProcess"],
    ["internal/cli/process_start.go", "processStart"],
    ["internal/cli/main.go", "runDaemonCmd"],
    ["internal/cli/main.go", "Main"],
  ]) {
    for (const match of codeOf(file, symbol).matchAll(
      /\b(?:OpenLocalWebApp|OpenDefaultBrowser|tryLaunchInstalledPWA)\b/g,
    )) {
      offenders.push(`${file}#${symbol} opens the interface (${match[0]})`);
    }
  }
  assert.deepEqual(offenders, [], "a start entry point opens the interface");
});

test("an install never restarts", () => {
  // The fork: an update that ends running Agent sessions. Installing replaces the executable and
  // the running image keeps serving until the idle watcher finds nothing busy.
  assert.doesNotMatch(
    stripComments(readSource("internal/server/self_update.go")),
    /\b(?:requestControl|RequestRestart|StartBackground\w*)\b/,
    "installing an update asks for a restart",
  );
  const askers = [...new Set(matches(/\bRequestRestart\(/).map((hit) => hit.file))].sort();
  assert.deepEqual(
    askers,
    ["internal/server/server.go", "internal/server/update_watcher.go"],
    "something other than the idle watcher hands a pending restart to the process owner",
  );
});

test("one lock file per home", () => {
  // The fork: a second single-instance lock beside byspace.pid. Two locks meant two processes
  // could each believe they owned the home, which is how attach and take-over came to exist.
  assertNoImplementation(
    ["pid-lock"],
    "something outside the daemon process writes the home's pid lock",
  );
  const second = matches(
    /\b(?:byspace|daemon|tray|gui|app|instance|single)[a-z0-9_-]*\.(?:lock|pid)\b/,
  ).filter(
    (hit) => !hit.file.startsWith("internal/daemon/") && !hit.file.startsWith("internal/home/"),
  );
  assert.deepEqual(describe(second), [], "a second single-instance lock file appeared");
});

test("one login registration per home", () => {
  // The fork: the tray writing its own autostart entry beside the daemon's registration, so the
  // machine starts two things that fight. The daemon applies one registration as it starts.
  assertNoImplementation(
    ["login-registration", "registration-read"],
    "a second login registration is written outside the daemon's own",
  );
  const trayWriters = matches(/\bLaunchAgents\b|systemd\/user|CurrentVersion\\+Run|\bautostart\b/, {
    files: (file) => file.startsWith("internal/tray/"),
  });
  assert.deepEqual(describe(trayWriters), [], "the tray writes a login registration of its own");
});

// Where the daemon's lifecycle preferences may be named: the daemon resolves and applies them, the
// configuration file validates them, the wire schema carries them, copy describes them, and the
// declared doors render them.
const PREFERENCE_HOLDERS = (file) =>
  file.startsWith("internal/server/") ||
  file.startsWith("internal/store/") ||
  file.startsWith("web/src/protocol/") ||
  file.startsWith("web/src/i18n/") ||
  file === "internal/cli/login_registration.go" ||
  file === "internal/tray/app.go" ||
  file === "web/src/settings/daemon-lifecycle-section.tsx";

test("the lifecycle settings have one channel", () => {
  // The fork: a settings file or a loopback endpoint beside the daemon's configuration RPC, so
  // two stores for the same preferences disagree about auto-download and idle auto-restart.
  const retired = matches(/desktop\.json|_byspace\/desktop/);
  assert.deepEqual(
    describe(retired),
    [],
    "the retired desktop settings file or its loopback endpoint is back",
  );

  const keys = new RegExp(`\\b(?:${PREFERENCE_KEYS.join("|")})\\b`);
  const strays = matches(keys).filter((hit) => !PREFERENCE_HOLDERS(hit.file));
  assert.deepEqual(
    describe(strays),
    [],
    "the daemon's lifecycle preferences are named outside the daemon's configuration and the declared doors",
  );

  assert.doesNotMatch(
    stripComments(readSource("web/src/settings/daemon-lifecycle-section.tsx")),
    /\b(?:localStorage|indexedDB|fetch)\b/,
    "the web's lifecycle settings door keeps a store of its own instead of the daemon's configuration",
  );
});

const RETIRED_COMMANDS = ["serve", "app", "gui", "tray", "desktop", "foreground", "headless"];
const RETIRED_FLAGS = new Set(["foreground", "no-web-ui", "web-dir"]);

test("the retired start forks stay retired", () => {
  // The fork: a headless server command, a foreground flag or an app/gui/tray command coming back
  // beside the root command, and with them the supervisor that attached to, healed or killed an
  // external daemon. Running the executable is the daemon.
  const supervisor = matches(/\b(?:DaemonSupervisor|StopExternalDaemon|TakeOver)\b/);
  assert.deepEqual(
    describe(supervisor),
    [],
    "the supervisor that attached to, healed or killed an external daemon is back",
  );

  const known = /var knownCommandNames = map\[string\]bool\{([\s\S]*?)\n\}/.exec(
    readSource("internal/cli/classify.go"),
  );
  assert.ok(known, "internal/cli/classify.go no longer declares knownCommandNames");
  const dispatch = {
    "Main's command switch": codeOf("internal/cli/main.go", "Main"),
    "runDaemonCmd's subcommand switch": codeOf("internal/cli/main.go", "runDaemonCmd"),
    knownCommandNames: known[1],
  };
  const offenders = [];
  for (const [what, code] of Object.entries(dispatch)) {
    for (const name of RETIRED_COMMANDS) {
      if (new RegExp(`"${name}"`).test(code)) offenders.push(`${what} still knows "${name}"`);
    }
  }
  assert.deepEqual(offenders, [], "a retired start command is back");

  const flagSets = {
    "the daemon process": codeOf("internal/cli/daemon_process.go", "runDaemonProcess"),
    "the daemon verbs": codeOf("internal/cli/main.go", "runDaemonCmd"),
  };
  const retiredFlags = [];
  for (const [what, code] of Object.entries(flagSets)) {
    for (const match of code.matchAll(/fs\.(?:String|Bool|Int|Duration)\("([^"]+)"/g)) {
      if (RETIRED_FLAGS.has(match[1])) retiredFlags.push(`${what} still takes --${match[1]}`);
    }
  }
  assert.deepEqual(retiredFlags, [], "a flag the convergence removed is back");
});

test("the scanners still find the daemon side", () => {
  // A pattern that quietly matches nothing makes every test above pass on an empty surface,
  // which is how the first CLI audit reported "all clear".
  assert.ok(
    productSources().length > 500,
    `only ${productSources().length} product sources were read; the guard is scanning the wrong tree`,
  );
  for (const entry of IMPLEMENTATION) {
    const hits = matches(entry.pattern).filter((hit) => entry.allowed(hit.where));
    assert.ok(
      hits.length > 0,
      `nothing implements "${entry.what}" any more, so the guard would pass on an empty surface`,
    );
  }
});
