// The vocabulary the two lifecycle guards share: what the daemon side is, what counts as
// implementing a lifecycle verb rather than triggering it, and how a door's own code is located.
//
// One executable owns its lifecycle (docs/adr/0008-one-executable-owns-its-lifecycle.md). The
// daemon process looks a release up, downloads it, verifies it, installs it, holds the
// pending-restart state, watches for idleness and hands a restart to its successor. The CLI, the
// tray menu and the web settings are doors: they trigger that one implementation and render the
// state snapshot it answers with. Two guards keep it that way, and both read this file:
//
//   scripts/lifecycle-ownership.test.mjs    lifecycle implementations live only on the daemon side
//   scripts/lifecycle-entrypoints.test.mjs  every door of every lifecycle verb only triggers
//
// Both scan the working tree rather than `git ls-files`, so a fork that is not committed yet
// fails here too.

import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");

export function readSource(relative) {
  return readFileSync(join(repoRoot, relative), "utf8");
}

const isTestSource = (file) =>
  file.endsWith("_test.go") || /\.(?:test|spec)\.(?:ts|tsx|js|jsx|mjs|cjs)$/.test(file);

// The guard's own manifest names every pattern and ask, so it is not a product source.
const GUARD_DEFINITION = "scripts/lifecycle-surface.mjs";
const BINARY_EXTENSION =
  /\.(?:png|jpe?g|gif|webp|ico|icns|woff2?|ttf|otf|eot|wasm|pdf|zip|gz|dmg|exe|bin|node)$/i;

// Every product source the guards read: the Go tree, the web app, and the scripts, Workers and
// build metadata that ship or drive the executable. Generated validators and tests are not
// product code; the e2e helpers drive the daemon for the suite, they are not doors.
let cachedSources = null;

export function productSources() {
  if (cachedSources) return cachedSources;
  const files = ["main.go"];
  const walk = (dir) => {
    for (const entry of readdirSync(join(repoRoot, dir)).sort()) {
      const relative = `${dir}/${entry}`;
      if (statSync(join(repoRoot, relative)).isDirectory()) {
        if (relative === "web/src/protocol/generated") continue;
        walk(relative);
        continue;
      }
      if (
        dir.startsWith("internal/") ||
        dir === "internal" ||
        dir.startsWith("web/src/") ||
        dir === "web/src"
      ) {
        // Generated Go DTO/contract files embed wire message names as data, not lifecycle calls.
        if (/\.(go|ts|tsx)$/.test(entry) && !entry.endsWith(".gen.go")) files.push(relative);
        continue;
      }
      // scripts/, workers/ and build/ are scanned by content, not by one extension: a build
      // script, worker config or plist can smuggle a lifecycle fork just as a source file can.
      if (BINARY_EXTENSION.test(entry)) continue;
      files.push(relative);
    }
  };
  for (const tree of ["internal", "web/src", "scripts", "workers", "build"]) walk(tree);
  cachedSources = files
    .filter((file) => file !== GUARD_DEFINITION && !isTestSource(file))
    .map((file) => ({ file, source: readSource(file) }));
  return cachedSources;
}

// ---------------------------------------------------------------------------
// Locating code
// ---------------------------------------------------------------------------

// The index of the character that closes the bracket opened at `from`, or -1. Strings and
// comments are skipped, so a brace inside a message or a comment never ends a body early.
export function balancedSpan(source, from, open = "{", close = "}") {
  let depth = 0;
  for (let i = from; i < source.length; i += 1) {
    const ch = source[i];
    if (ch === "/" && source[i + 1] === "/") {
      const newline = source.indexOf("\n", i);
      if (newline < 0) return -1;
      i = newline;
      continue;
    }
    if (ch === "/" && source[i + 1] === "*") {
      const end = source.indexOf("*/", i + 2);
      if (end < 0) return -1;
      i = end + 1;
      continue;
    }
    if (ch === '"' || ch === "`" || (ch === "'" && startsString(source, i))) {
      i = skipQuoted(source, i);
      continue;
    }
    if (ch === open) depth += 1;
    else if (ch === close) {
      depth -= 1;
      if (depth === 0) return i;
    }
  }
  return -1;
}

// An apostrophe in prose ("don't") is not a string. One in expression position is.
const STRING_KEYWORDS = new Set([
  "return",
  "typeof",
  "case",
  "in",
  "of",
  "do",
  "else",
  "yield",
  "await",
  "delete",
  "void",
  "throw",
  "new",
]);

function startsString(source, index) {
  let i = index - 1;
  while (i >= 0 && /\s/.test(source[i])) i -= 1;
  if (i < 0) return true;
  if (!/[A-Za-z0-9_$)\]]/.test(source[i])) return true;
  const word = /[A-Za-z_$][A-Za-z0-9_$]*$/.exec(source.slice(0, i + 1))?.[0];
  return word !== undefined && STRING_KEYWORDS.has(word);
}

function skipQuoted(source, index) {
  const quote = source[index];
  if (quote === "`") {
    const end = source.indexOf("`", index + 1);
    return end < 0 ? source.length : end;
  }
  for (let i = index + 1; i < source.length; i += 1) {
    if (source[i] === "\\") {
      i += 1;
      continue;
    }
    if (source[i] === quote || source[i] === "\n") return i;
  }
  return source.length;
}

const lineOf = (source, index) => source.slice(0, index).split("\n").length;

// Comments replaced by spaces, so offsets and line numbers survive and a comment that names a
// retired fork or an implementation symbol cannot fail a guard on its own.
export function stripComments(source) {
  let out = "";
  for (let i = 0; i < source.length; i += 1) {
    const ch = source[i];
    if (ch === "/" && source[i + 1] === "/") {
      const newline = source.indexOf("\n", i);
      const end = newline < 0 ? source.length : newline;
      out += " ".repeat(end - i);
      i = end - 1;
      continue;
    }
    if (ch === "/" && source[i + 1] === "*") {
      const end = source.indexOf("*/", i + 2);
      const stop = end < 0 ? source.length : end + 2;
      out += source.slice(i, stop).replace(/[^\n]/g, " ");
      i = stop - 1;
      continue;
    }
    if (ch === '"' || ch === "`" || (ch === "'" && startsString(source, i))) {
      const end = skipQuoted(source, i);
      out += source.slice(i, end + 1);
      i = end;
      continue;
    }
    out += ch;
  }
  return out;
}

// The body of a named function: a Go function or method, a TypeScript function, a `const`
// callback, or a class method. Null when the name is not declared in the file.
export function bodyOf(file, symbol) {
  const source = readSource(file);
  const patterns = file.endsWith(".go")
    ? [`^func\\s+(?:\\([^)]*\\)\\s*)?${symbol}\\s*(?:\\[[^\\]]*\\])?\\(`]
    : [
        `(?:export\\s+)?(?:async\\s+)?function\\s+${symbol}\\s*\\(`,
        `(?:export\\s+)?const\\s+${symbol}\\s*=\\s*(?:useCallback|useMemo)?\\s*\\(?\\s*(?:async\\s*)?\\(`,
        `^\\s+(?:async\\s+)?${symbol}\\s*\\(`,
      ];
  for (const pattern of patterns) {
    const match = new RegExp(pattern, "m").exec(source);
    if (!match) continue;
    const paramsOpen = match.index + match[0].length - 1;
    const paramsClose = balancedSpan(source, paramsOpen, "(", ")");
    if (paramsClose < 0) continue;
    const brace = source.indexOf("{", paramsClose);
    if (brace < 0) continue;
    const end = balancedSpan(source, brace);
    if (end < 0) continue;
    return { source, body: source.slice(brace, end + 1), line: lineOf(source, match.index) };
  }
  return null;
}

// One arm of a switch inside a function body, from its `case` label to the next one.
export function switchCaseBody(functionBody, label) {
  const start = functionBody.search(new RegExp(`^\\tcase [^\\n]*"${label}"[^\\n]*:`, "m"));
  if (start < 0) return null;
  const rest = functionBody.slice(start);
  const next = rest.slice(1).search(/^\t(?:case\s|default:)/m);
  return next < 0 ? rest : rest.slice(0, next + 1);
}

// The function literal a struct field is given, e.g. `onCheck: func() { ... }`.
export function structFieldBody(functionBody, field) {
  const match = new RegExp(`\\b${field}:\\s*func\\b`).exec(functionBody);
  if (!match) return null;
  const paramsOpen = functionBody.indexOf("(", match.index + match[0].length);
  if (paramsOpen < 0) return null;
  const paramsClose = balancedSpan(functionBody, paramsOpen, "(", ")");
  if (paramsClose < 0) return null;
  const brace = functionBody.indexOf("{", paramsClose);
  if (brace < 0) return null;
  const end = balancedSpan(functionBody, brace);
  return end < 0 ? null : functionBody.slice(brace, end + 1);
}

// The fields a Go struct declares, in order.
export function structFields(file, name) {
  const source = readSource(file);
  const declaration = new RegExp(`type\\s+${name}\\s+struct\\s*\\{`).exec(source);
  if (!declaration) return null;
  const end = balancedSpan(source, declaration.index + declaration[0].length - 1);
  if (end < 0) return null;
  const body = source.slice(declaration.index + declaration[0].length, end);
  return [...body.matchAll(/^\s*([A-Za-z_][A-Za-z0-9_]*)\s+func\b/gm)].map((match) => match[1]);
}

// A Go file split into the units a symbol can be attributed to: every top-level function, and the
// package-level declarations around them. A lifecycle symbol in a function belongs to that
// function, so `runDaemonProcess` (the daemon itself) and `runOpenInterface` (a door) can share
// a file without sharing a verdict.
export function goUnits(file, source) {
  const functions = [];
  for (const match of source.matchAll(
    /^func\s+(?:\([^)]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:\[[^\]]*\])?\(/gm,
  )) {
    const paramsOpen = match.index + match[0].length - 1;
    const paramsClose = balancedSpan(source, paramsOpen, "(", ")");
    if (paramsClose < 0) continue;
    const brace = source.indexOf("{", paramsClose);
    if (brace < 0) continue;
    const end = balancedSpan(source, brace);
    if (end < 0) continue;
    functions.push({
      symbol: match[1],
      start: match.index,
      end,
      line: lineOf(source, match.index),
      // The signature is part of the unit: a symbol named in a parameter or a return type is the
      // function's, not the package's.
      body: source.slice(match.index, end + 1),
      bodyOffset: match.index,
    });
  }
  const units = functions.map((fn) => ({
    file,
    symbol: fn.symbol,
    line: fn.line,
    body: fn.body,
    lineAt: (offset) => lineOf(source, fn.bodyOffset + offset),
  }));
  let declarations = "";
  let cursor = 0;
  for (const fn of functions) {
    declarations += source.slice(cursor, fn.start);
    cursor = fn.end + 1;
  }
  declarations += source.slice(cursor);
  units.push({ file, symbol: null, line: 1, body: declarations, lineAt: () => 1 });
  return units;
}

// Every place a pattern matches in product sources, attributed to the function that holds it.
// Comments are stripped first, so a note that names a retired fork cannot fail a guard on its own.
const unitCache = new Map();

function codeUnits(file, source) {
  const cached = unitCache.get(file);
  if (cached && cached.source === source) return cached.units;
  const raw = file.endsWith(".go")
    ? goUnits(file, source)
    : [{ file, symbol: null, line: 1, body: source, lineAt: (offset) => lineOf(source, offset) }];
  const units = raw.map((unit) => ({
    file: unit.file,
    symbol: unit.symbol,
    line: unit.line,
    body: unit.body,
    lineAt: unit.lineAt,
    code: stripComments(unit.body),
  }));
  unitCache.set(file, { source, units });
  return units;
}

export function matches(pattern, { files = null, sources = null } = {}) {
  const found = [];
  for (const { file, source } of sources ?? productSources()) {
    if (files && !files(file)) continue;
    const units = codeUnits(file, source);
    for (const unit of units) {
      const code = unit.code;
      for (const match of code.matchAll(
        new RegExp(
          pattern.source,
          pattern.flags.includes("g") ? pattern.flags : `${pattern.flags}g`,
        ),
      )) {
        found.push({
          file,
          symbol: unit.symbol,
          line: unit.lineAt(match.index),
          text: match[0],
          where: `${file}${unit.symbol ? `#${unit.symbol}` : ""}`,
        });
      }
    }
  }
  return found;
}

// ---------------------------------------------------------------------------
// The daemon side
// ---------------------------------------------------------------------------

// The packages that own the lifecycle: the daemon's state machines, the update primitives they
// call, and what the executable registers on a machine.
export const DAEMON_PACKAGES = ["internal/server/", "internal/selfupdate/", "internal/daemon/"];

// The two functions in the CLI that are not doors: running the executable is the daemon itself,
// and process start settles a downloaded executable before anything else runs.
export const DAEMON_FUNCTIONS = new Set([
  "internal/cli/daemon_process.go#runDaemonProcess",
  "internal/cli/process_start.go#processStart",
]);

export function isDaemonSide(where) {
  return DAEMON_PACKAGES.some((prefix) => where.startsWith(prefix)) || DAEMON_FUNCTIONS.has(where);
}

const inPackages =
  (...prefixes) =>
  (where) =>
    prefixes.some((prefix) => where.startsWith(prefix));
const inFiles =
  (...files) =>
  (where) =>
    files.some((file) => where.split("#")[0] === file);

// What implementing a lifecycle verb looks like in code, and where each piece is allowed to live.
// A door that names one of these is doing the work itself instead of asking the daemon, which is
// exactly the fork the guards exist to catch.
export const IMPLEMENTATION = [
  {
    id: "update-primitives",
    what: "looking a release up, downloading it, verifying it, staging it or installing it",
    pattern:
      /\bselfupdate\.(?:Latest|DownloadAsset|StageBinary|StageVerifiedBinary|VerifyBinary|StageApp|InstallBinary|InstallVerifiedBinary|InstallApp|WithProgress|WithMirror|WithProxy|CheckMirror|CheckProxy|Mirror|Proxy|Newer|Released|Writable|BundleOf|Bundle|BinaryAsset|AppAsset|ResolveBinaryAsset|ParseChecksums|ErrNoChecksums|Replaced|RemoveStaleNew|RemoveOld|ReleaseBaseURL|Repo)\b/,
    allowed: inPackages("internal/server/", "internal/selfupdate/"),
  },
  {
    id: "release-feed",
    what: "reaching the release feed or its checksums",
    // A BySpace release URL need not contain `/download`: `/releases/latest`, `/releases/tag`,
    // the bare API collection and a bare `repos/ByteTrue/byspace/releases` path reach the feed too.
    pattern:
      /\breleases\/(?:download|latest|tag)\b|\bgithub\.com\/ByteTrue\/byspace\/releases(?!\/(?:download|latest|tag)\b)|\bapi\.github\.com\/repos\/ByteTrue\/byspace\/releases(?!\/(?:download|latest|tag)\b)|\brepos\/ByteTrue\/byspace\/releases(?!\/(?:download|latest|tag)\b)|\bSHA256SUMS\b/,
    allowed: (where, hit) => {
      if (where.startsWith("internal/selfupdate/")) return true;
      // The release verifier reads published assets as CI tooling; it cannot install or restart.
      if (where === "scripts/verify-release.mjs") return true;
      // Provider installation checks the upstream CLI's release feed, not BySpace's executable.
      if (
        where === "internal/providerinstallation/check.go#readRelease" ||
        where === "internal/providerinstallation/check.go#codexReleaseTag"
      ) {
        return true;
      }
      // Two user-facing links open the release page; they do not fetch or install a build. Only
      // the bare page URL is allowed there, not a deeper feed path.
      if (
        where === "web/src/changelog/internal/changelog-sheet.tsx" ||
        where === "web/src/devices/tailscale-row.tsx"
      ) {
        return hit.text === "github.com/ByteTrue/byspace/releases";
      }
      // The generated Mermaid runtime embeds its own third-party release-notes URL.
      if (where === "web/src/markdown/fence/mermaid/runtime/html.gen.ts") {
        return hit.text === "releases/tag";
      }
      return false;
    },
  },
  {
    id: "update-core",
    what: "building the daemon's update core",
    pattern: /\bserver\.NewUpdateCore\b/,
    // The daemon builds it; a CLI with no daemon to ask runs the same core, and nothing else does.
    allowed: (where) =>
      where.startsWith("internal/server/") ||
      where === "internal/cli/update_cli.go#runCoreUpdateCmd",
  },
  {
    id: "successor-spawn",
    what: "spawning the successor a restart hands off to",
    pattern: /\bdaemon\.StartBackgroundReplacement\b/,
    allowed: (where) =>
      where.startsWith("internal/daemon/") ||
      where === "internal/cli/daemon_process.go#runDaemonProcess",
  },
  {
    id: "start-spawn",
    what: "starting the executable in the background",
    pattern: /\bdaemon\.StartBackgroundArgs\b/,
    allowed: (where) =>
      where.startsWith("internal/daemon/") || where === "internal/cli/main.go#runDaemonCmd",
  },
  {
    id: "signal",
    what: "signalling the daemon process",
    pattern: /\bdaemon\.(?:StopRunning|StopRunningWithTimeout|WaitForShutdown)\b/,
    // `daemon stop` and `daemon restart` signal only after the daemon could not be asked; the
    // entry-point guard asserts that order.
    allowed: (where) =>
      where.startsWith("internal/daemon/") || where === "internal/cli/main.go#runDaemonCmd",
  },
  {
    id: "pid-lock",
    what: "writing the home's pid lock",
    // Reusing the path constant or spelling the lock filename directly is the same second lock
    // as calling the daemon writer. SysctlKinfoProc's first argument is a kernel MIB, not a path.
    pattern:
      /\b(?:daemon\.(?:WritePID|WritePIDLock|AcquirePIDLock|UpdatePIDLock|RemovePID|TouchPIDLock|PIDPath)|home\.PIDFilename)\b|(?<!\bunix\.SysctlKinfoProc\(\s*)["'`][^"'`\n]*\.pid["'`]|["'`][^"'`\n]*(?:byspace|daemon|tray|gui|app|instance|single)[a-z0-9_-]*\.lock["'`]/,
    allowed: (where) =>
      where.startsWith("internal/daemon/") ||
      where === "internal/cli/daemon_process.go#runDaemonProcess" ||
      where === "internal/home/home.go",
  },
  {
    id: "control-queue",
    what: "reading the daemon's control queue",
    pattern: /\bControlRequests\(\)/,
    allowed: (where) =>
      where.startsWith("internal/server/") ||
      where === "internal/cli/daemon_process.go#runDaemonProcess",
  },
  {
    id: "restart-request",
    what: "asking the process owner for a restart",
    pattern: /\bRequestRestart\(/,
    // Only the idle watcher hands a pending restart over: an install never restarts on its own.
    allowed: inFiles("internal/server/server.go", "internal/server/update_watcher.go"),
  },
  {
    id: "control-channel",
    what: "handing an ask straight to the process owner's control channel",
    pattern: /\b(?:requestControl|requestControlAfterAck)\s*\(|\bcontrolRequests\s*<-/,
    // The queue lives in server.go and the wire handler in ws_git_system.go is its one ingress.
    allowed: (where) =>
      where === "internal/server/server.go#requestControl" ||
      where === "internal/server/server.go#requestControlAfterAck" ||
      where === "internal/server/server.go#RequestRestart" ||
      where === "internal/server/server.go#deliverControlRequests" ||
      where === "internal/server/ws_git_system.go#handleSystemParityOps",
  },
  {
    id: "login-registration",
    what: "writing the machine's login registration",
    pattern: /\bdaemon\.SetLoginRegistration\b/,
    allowed: (where) =>
      where.startsWith("internal/daemon/") ||
      where === "internal/cli/daemon_process.go#runDaemonProcess" ||
      where === "internal/cli/login_registration.go#runLoginRegistration",
  },
  {
    id: "registration-read",
    what: "reading the machine's login registration",
    pattern: /\bdaemon\.DescribeLoginRegistration\b/,
    allowed: (where) =>
      where.startsWith("internal/daemon/") ||
      where === "internal/cli/login_registration.go#runLoginRegistrationStatus",
  },
];

export const implementationById = (id) => IMPLEMENTATION.find((entry) => entry.id === id);

// Every use of an implementation symbol that is not where it belongs.
export function implementationOffenders(ids, options = {}) {
  const offenders = [];
  for (const entry of IMPLEMENTATION) {
    if (ids && !ids.includes(entry.id)) continue;
    for (const hit of matches(entry.pattern, options)) {
      if (entry.allowed(hit.where, hit)) continue;
      offenders.push({
        id: entry.id,
        what: entry.what,
        ...hit,
      });
    }
  }
  return offenders;
}

// The daemon's lifecycle dispatch itself: the wire dispatcher, its lifecycle switch, and the
// permission table. Exact functions, not the whole server package, so a new server helper or MCP
// file cannot inherit an exemption by living under internal/server/.
export const DAEMON_LIFECYCLE_UNITS = new Set([
  "internal/server/server.go#handleSessionMessage",
  "internal/server/ws_git_system.go#handleSystemParityOps",
  "internal/authz/table.go",
]);

// ---------------------------------------------------------------------------
// The wire
// ---------------------------------------------------------------------------

// The daemon's lifecycle asks. Everything a door can ask the daemon to do about its own
// lifecycle goes through one of these, and the daemon dispatches all of them.
export const LIFECYCLE_ASKS = [
  "daemon.update.get_state.request",
  "daemon.update.check.request",
  "daemon.update.check_and_install.request",
  "daemon.update.install.request",
  "daemon.restart.request",
  "daemon.shutdown.request",
  "daemon.config.reload.request",
];

// The one settings channel: the daemon's configuration RPC.
export const CONFIG_ASKS = ["daemon.config.get.request", "daemon.config.set.request"];

export const escape = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// A pattern that matches any lifecycle ask by its wire name.
export function lifecycleAskPattern() {
  return new RegExp(`\\b(?:${LIFECYCLE_ASKS.map(escape).join("|")})\\b`);
}

// The daemon's own lifecycle preferences, by the keys its configuration stores them under. A
// second store for these keys is the settings fork.
export const PREFERENCE_KEYS = [
  "autoCheck",
  "autoDownload",
  "idleAutoRestart",
  "checkIntervalMinutes",
  "keepAwake",
  "startAtLogin",
];

// ---------------------------------------------------------------------------
// The doors
// ---------------------------------------------------------------------------

// The functions that put a lifecycle ask on the wire. A door calls one of them; the function
// itself holds no lifecycle logic, so it is held to the same rules as the door that calls it.
export const TRIGGERS = {
  daemonControl: {
    file: "internal/cli/commands_daemon_extra.go",
    symbol: "daemonControl",
    asks: ["daemon.restart.request", "daemon.shutdown.request"],
    forbids: ["update"],
  },
  runDaemonUpdateCmd: {
    file: "internal/cli/update_cli.go",
    symbol: "runDaemonUpdateCmd",
    asks: ["daemon.update.check.request", "daemon.update.install.request"],
    forbids: ["restart", "preferences"],
  },
  setStartAtLoginThroughDaemon: {
    file: "internal/cli/login_registration.go",
    symbol: "setStartAtLoginThroughDaemon",
    asks: ["daemon.config.set.request"],
    forbids: ["restart"],
  },
  "daemonConnection.UpdateState": {
    file: "internal/tray/daemon_api.go",
    symbol: "UpdateState",
    asks: ["daemon.update.get_state.request"],
    forbids: ["restart", "preferences"],
  },
  "daemonConnection.CheckForUpdates": {
    file: "internal/tray/daemon_api.go",
    symbol: "CheckForUpdates",
    asks: ["daemon.update.check_and_install.request"],
    forbids: ["restart", "preferences"],
  },
  "daemonConnection.RestartNow": {
    file: "internal/tray/daemon_api.go",
    symbol: "RestartNow",
    asks: ["daemon.restart.request"],
    forbids: ["update"],
  },
  "daemonConnection.Stop": {
    file: "internal/tray/daemon_api.go",
    symbol: "Stop",
    asks: ["daemon.shutdown.request"],
    forbids: ["update"],
  },
};

// The web app's lifecycle asks live in its daemon connection layer. A method that sends a
// lifecycle ask is a lifecycle method, whatever it is called.
export const WEB_CONNECTION_FILE = "web/src/daemon/daemon-connection.ts";

export function webLifecycleMethods() {
  const source = readSource(WEB_CONNECTION_FILE);
  const names = new Set();
  for (const match of source.matchAll(/^ {2}(?:async\s+)?([A-Za-z][A-Za-z0-9_]*)\s*\(/gm)) {
    const paramsOpen = match.index + match[0].length - 1;
    const paramsClose = balancedSpan(source, paramsOpen, "(", ")");
    if (paramsClose < 0) continue;
    const brace = source.indexOf("{", paramsClose);
    if (brace < 0) continue;
    const end = balancedSpan(source, brace);
    if (end < 0) continue;
    if (lifecycleAskPattern().test(source.slice(brace, end + 1))) names.add(match[1]);
  }
  return names;
}

// Every door of every lifecycle verb. `via` names the trigger the door calls; `asks` is what
// the daemon is asked for; `allows` is the implementation a door is permitted to touch (a door
// with no daemon to ask), and `forbids` is what this door must never do even though another door
// of the same verb may.
export const DOORS = [
  // ---- CLI ----
  {
    verb: "update",
    door: "cli",
    entry: "byspace update · byspace update check",
    file: "internal/cli/update_cli.go",
    symbol: "runUpdateCmd",
    via: ["runDaemonUpdateCmd"],
    asks: ["daemon.update.install.request", "daemon.update.check.request"],
    forbids: ["restart", "preferences"],
  },
  {
    verb: "update",
    door: "cli",
    entry: "byspace update with no daemon running",
    file: "internal/cli/update_cli.go",
    symbol: "runCoreUpdateCmd",
    via: [],
    asks: [],
    // Nothing is running, so this process runs the daemon's own core; there is nothing to restart.
    runs: "server.NewUpdateCore",
    allows: ["update-core"],
    forbids: ["restart", "preferences"],
  },
  {
    verb: "update",
    door: "cli",
    entry: "byspace daemon status · byspace status (update section)",
    file: "internal/cli/update_cli.go",
    symbol: "reportUpdateStatus",
    via: [],
    asks: ["daemon.update.get_state.request", "daemon.config.get.request"],
  },
  {
    verb: "restart",
    door: "cli",
    entry: "byspace restart · byspace daemon restart",
    file: "internal/cli/main.go",
    symbol: "runDaemonCmd",
    switchCase: "restart",
    via: ["daemonControl"],
    asks: ["daemon.restart.request"],
    allows: ["signal"],
    asksFirst: true,
  },
  {
    verb: "stop",
    door: "cli",
    entry: "byspace daemon stop",
    file: "internal/cli/main.go",
    symbol: "runDaemonCmd",
    switchCase: "stop",
    via: ["daemonControl"],
    asks: ["daemon.shutdown.request"],
    allows: ["signal"],
    asksFirst: true,
  },
  {
    verb: "reload",
    door: "cli",
    entry: "byspace reload · byspace daemon reload",
    file: "internal/cli/commands_daemon_extra.go",
    symbol: "runDaemonReload",
    via: [],
    asks: ["daemon.config.reload.request"],
    // A reload reports what needs a restart; the daemon schedules it for the next idle moment.
    forbids: ["restart", "signal"],
  },
  {
    verb: "start",
    door: "cli",
    entry: "byspace daemon start",
    file: "internal/cli/main.go",
    symbol: "runDaemonCmd",
    switchCase: "start",
    via: [],
    asks: [],
    // Nothing is running yet, so there is nobody to ask: the verb starts the executable.
    allows: ["start-spawn"],
    starts: "daemon.StartBackgroundArgs",
  },
  {
    verb: "settings",
    door: "cli",
    entry: "byspace daemon install-service · uninstall-service",
    file: "internal/cli/login_registration.go",
    symbol: "runLoginRegistration",
    via: ["setStartAtLoginThroughDaemon"],
    asks: ["daemon.config.set.request"],
    // With no daemon to ask, the registration is applied directly and stored in the daemon's
    // configuration, which the daemon applies again when it next starts.
    allows: ["login-registration"],
  },
  {
    verb: "settings",
    door: "cli",
    entry: "byspace daemon service-status",
    file: "internal/cli/login_registration.go",
    symbol: "runLoginRegistrationStatus",
    via: [],
    asks: [],
    renders: "daemon.DescribeLoginRegistration",
    allows: ["registration-read"],
  },
  {
    verb: "open",
    door: "cli",
    entry: "byspace web [link] · byspace:// deep link",
    file: "internal/cli/daemon_process.go",
    symbol: "runOpenInterface",
    via: [],
    asks: [],
    opens: true,
  },
  // ---- tray ----
  {
    verb: "update",
    door: "tray",
    entry: "Check for updates",
    file: "internal/tray/tray_menu.go",
    symbol: "trayMenuActions",
    callback: "onCheck",
    via: ["daemonConnection.CheckForUpdates"],
    asks: ["daemon.update.check_and_install.request"],
    // The tray reads no preference: whether a check installs is the daemon's answer.
    forbids: ["restart", "preferences"],
  },
  {
    verb: "restart",
    door: "tray",
    entry: "Restart now",
    file: "internal/tray/tray_menu.go",
    symbol: "trayMenuActions",
    callback: "onRestart",
    via: ["daemonConnection.RestartNow"],
    asks: ["daemon.restart.request"],
  },
  {
    verb: "stop",
    door: "tray",
    entry: "Quit",
    file: "internal/tray/tray_menu.go",
    symbol: "trayMenuActions",
    callback: "onQuit",
    via: ["daemonConnection.Stop"],
    asks: ["daemon.shutdown.request"],
  },
  {
    verb: "open",
    door: "tray",
    entry: "Open interface",
    file: "internal/tray/tray_menu.go",
    symbol: "trayMenuActions",
    callback: "onOpen",
    via: [],
    asks: [],
    opens: true,
  },
  {
    verb: "open",
    door: "tray",
    entry: "Open interface at a byspace:// link",
    file: "internal/tray/tray_menu.go",
    symbol: "trayMenuActions",
    callback: "onOpenURL",
    via: [],
    asks: [],
    opens: true,
  },
  {
    verb: "update",
    door: "tray",
    entry: "menu refresh",
    file: "internal/tray/tray_host.go",
    symbol: "sync",
    via: ["daemonConnection.UpdateState"],
    asks: ["daemon.update.get_state.request"],
  },
  // ---- web ----
  {
    verb: "update",
    door: "web",
    entry: "Check for updates (Host → Daemon)",
    file: "web/src/settings/daemon-update-card.tsx",
    symbol: "handleCheck",
    via: ["checkAndInstallDaemonUpdate"],
    asks: ["daemon.update.check_and_install.request"],
    forbids: ["restart", "preferences"],
  },
  {
    verb: "update",
    door: "web",
    entry: "update card state",
    file: "web/src/settings/daemon-update-card.tsx",
    symbol: "DaemonUpdateCard",
    via: ["getDaemonUpdateState"],
    asks: ["daemon.update.get_state.request"],
  },
  {
    verb: "restart",
    door: "web",
    entry: "Restart now (update card)",
    file: "web/src/settings/daemon-update-card.tsx",
    symbol: "handleRestart",
    via: ["restartServer"],
    asks: ["daemon.restart.request"],
    forbids: ["update"],
  },
  {
    verb: "restart",
    door: "web",
    entry: "Restart daemon (danger zone)",
    file: "web/src/settings/host-page.tsx",
    symbol: "RestartDaemonCard",
    via: ["restartServer"],
    asks: ["daemon.restart.request"],
  },
  {
    verb: "restart",
    door: "web",
    entry: "Restart after a network change",
    file: "web/src/settings/network-section.tsx",
    symbol: "promptRestart",
    via: ["restartServer"],
    asks: ["daemon.restart.request"],
  },
  {
    verb: "restart",
    door: "web",
    entry: "settings restart helper",
    file: "web/src/settings/daemon-restart.ts",
    symbol: "restartDaemonFromSettings",
    via: ["restartServer"],
    asks: ["daemon.restart.request"],
  },
  {
    verb: "settings",
    door: "web",
    entry: "Daemon → lifecycle preferences",
    file: "web/src/settings/daemon-lifecycle-section.tsx",
    symbol: "DaemonLifecycleSection",
    via: [],
    asks: [],
    // The one channel: the daemon's configuration RPC, read and written through this hook.
    uses: "useDaemonConfig",
  },
];

// The code a door's own body is, from its declaration to the end of the callback it declares.
// Comments are stripped: what a door does is what its code says, not what a note beside it says.
export function doorBody(door) {
  const located = bodyOf(door.file, door.symbol);
  if (!located) return null;
  let body = located.body;
  if (door.switchCase) {
    body = switchCaseBody(body, door.switchCase);
    if (!body) return null;
  }
  if (door.callback) {
    body = structFieldBody(body, door.callback);
    if (!body) return null;
  }
  return { body: stripComments(body), line: located.line };
}

// What a door must never do, beyond holding no implementation of its own.
export const FORBIDDEN = {
  // An update or a reload never restarts: the daemon relaunches itself when nothing is busy.
  restart:
    /\b(?:daemon.restart.request|daemonControl|RestartNow|RequestRestart)\b|\b(?:daemon\.StartBackground\w*|daemon\.StopRunning\w*)\b|\brestartServer\s*\(/,
  // A restart door never looks a release up.
  update: /daemon\.update\.|(?:getDaemonUpdateState|checkAndInstallDaemonUpdate)\s*\(/,
  // A reload never signals the process; it reports what needs a restart.
  signal: /\bdaemon\.(?:StopRunning|StopRunningWithTimeout|WaitForShutdown)\b/,
  // A door that checks for updates reads no preference: whether a check installs is the daemon's.
  preferences:
    /\b(?:autoCheck|autoDownload|idleAutoRestart|checkIntervalMinutes|keepAwake|startAtLogin)\b/,
};

// Every lifecycle ask outside the web that is neither a declared door/trigger nor the daemon's own
// dispatch. Scripts, Workers and build metadata are product sources too, so asking a daemon to
// update, restart, stop or reload from there is caught on arrival.
export function lifecycleAskOffenders(sources = null) {
  const declared = new Set([
    ...DOORS.map((door) => door.file),
    ...Object.values(TRIGGERS).map((trigger) => trigger.file),
  ]);
  const options = sources ? { sources } : {};
  return matches(lifecycleAskPattern(), {
    ...options,
    files: (file) =>
      !file.startsWith("web/src/") &&
      (file.endsWith(".go") ||
        file.startsWith("scripts/") ||
        file.startsWith("workers/") ||
        file.startsWith("build/")),
  }).filter((hit) => !DAEMON_LIFECYCLE_UNITS.has(hit.where) && !declared.has(hit.file));
}

// MCP is a client-facing tool surface, not another lifecycle door: none of its files may expose
// a lifecycle ask, implement a lifecycle verb, or name the daemon's lifecycle preferences.
export function mcpLifecycleOffenders(sources = null) {
  const options = sources ? { sources } : {};
  const isMcp = (file) =>
    file.startsWith("internal/server/mcp_server") || file.startsWith("internal/server/agent_mcp");
  const offenders = [];
  for (const hit of matches(lifecycleAskPattern(), { ...options, files: isMcp })) {
    offenders.push({ id: "lifecycle-ask", what: "putting a lifecycle ask on the wire", ...hit });
  }
  for (const entry of IMPLEMENTATION) {
    for (const hit of matches(entry.pattern, { ...options, files: isMcp })) {
      offenders.push({ id: entry.id, what: entry.what, ...hit });
    }
  }
  const preferences = new RegExp(`\\b(?:${PREFERENCE_KEYS.join("|")})\\b`);
  for (const hit of matches(preferences, { ...options, files: isMcp })) {
    offenders.push({
      id: "lifecycle-preferences",
      what: "naming the daemon's lifecycle preferences",
      ...hit,
    });
  }
  return offenders;
}
