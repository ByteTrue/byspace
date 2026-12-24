import assert from "node:assert/strict";
import test from "node:test";

import {
  CONFIG_ASKS,
  DOORS,
  FORBIDDEN,
  IMPLEMENTATION,
  LIFECYCLE_ASKS,
  TRIGGERS,
  WEB_CONNECTION_FILE,
  bodyOf,
  doorBody,
  escape,
  lifecycleAskOffenders,
  lifecycleAskPattern,
  matches,
  mcpLifecycleOffenders,
  productSources,
  stripComments,
  structFields,
  webLifecycleMethods,
} from "./lifecycle-surface.mjs";

// Every door of every lifecycle verb, and what each one is allowed to be: a trigger. A door asks
// the daemon over the same RPC the other doors use and renders the state snapshot it answers
// with; it never looks a release up, downloads, installs, relaunches, signals or keeps a lock.
//
// The manifest in scripts/lifecycle-surface.mjs is the list. The tests below check both
// directions, so adding a door cannot smuggle in a second implementation:
//
//   - every door the manifest declares asks the daemon for its verb and implements nothing;
//   - every ask on the wire, every tray menu action and every web call into a lifecycle method
//     belongs to a door the manifest declares.
//
// The companion guard, scripts/lifecycle-ownership.test.mjs, checks where lifecycle logic may live
// at all.

const describe = (hits) => hits.map((hit) => `${hit.where}:${hit.line} — ${hit.text}`);

const label = (door) =>
  `${door.door} ${door.verb} door "${door.entry}" (${door.file}#${door.symbol}${
    door.switchCase ? ` · case ${door.switchCase}` : ""
  }${door.callback ? ` · ${door.callback}` : ""})`;

const calls = (code, name) => new RegExp(`\\.?\\b${escape(name)}\\s*\\(`).test(code);

// What a trigger puts on the wire. A Go trigger is declared in the manifest; a web trigger is
// whatever method of the connection layer sends a lifecycle ask, so a new one is covered on
// arrival.
function triggerAsks(name) {
  const trigger = TRIGGERS[name];
  if (trigger) {
    const located = bodyOf(trigger.file, trigger.symbol);
    assert.ok(located, `trigger ${name} is no longer declared in ${trigger.file}`);
    const code = stripComments(located.body);
    for (const ask of trigger.asks) {
      assert.ok(code.includes(ask), `trigger ${name} no longer sends ${ask}`);
    }
    return trigger.asks;
  }
  assert.ok(
    webLifecycleMethods().has(name),
    `${WEB_CONNECTION_FILE} has no lifecycle method called ${name}`,
  );
  const located = bodyOf(WEB_CONNECTION_FILE, name);
  const code = stripComments(located.body);
  return LIFECYCLE_ASKS.filter((ask) => code.includes(ask));
}

test("the manifest knows every lifecycle ask the daemon dispatches", () => {
  // The manifest is the list, so a lifecycle ask it does not name would be invisible to every
  // test above: a new update RPC could be added, and a door could send it, without either guard
  // noticing. Both directions are checked.
  const dispatched = new Set(
    matches(lifecycleAskPattern(), { files: (file) => file.startsWith("internal/server/") }).map(
      (hit) => hit.text,
    ),
  );
  const unlisted = [...matches(/daemon\.update\.[a-z_]+\.request/)]
    .map((hit) => hit.text)
    .filter((ask) => !LIFECYCLE_ASKS.includes(ask));
  assert.deepEqual(
    [...new Set(unlisted)],
    [],
    "the daemon dispatches an update ask the manifest does not list",
  );
  assert.deepEqual(
    LIFECYCLE_ASKS.filter((ask) => !dispatched.has(ask)),
    [],
    "the manifest lists a lifecycle ask the daemon no longer dispatches",
  );
});

test("every lifecycle ask in the Go and tooling trees is sent by a declared trigger or by the daemon itself", () => {
  const undeclared = lifecycleAskOffenders();
  assert.deepEqual(
    describe(undeclared),
    [],
    "a lifecycle ask is sent from a file no door declares",
  );
});

test("a lifecycle ask in scripts, workers or build fails", () => {
  const stray = [
    {
      file: "scripts/stray-lifecycle.mjs",
      source: 'const type = "restart_server_request";',
    },
    {
      file: "workers/relay/stray_lifecycle.go",
      source: 'package main\nconst ask = "daemon.update.install.request"',
    },
    {
      file: "build/stray-lifecycle.mjs",
      source: 'const ask = "daemon.config.reload.request";',
    },
  ];
  assert.deepEqual(
    lifecycleAskOffenders(stray)
      .map((hit) => hit.file)
      .sort(),
    stray.map((entry) => entry.file).sort(),
    "a lifecycle ask outside the declared doors did not fail",
  );
  assert.deepEqual(
    lifecycleAskOffenders([
      {
        file: "internal/cli/update_cli.go",
        source: 'const ask = "daemon.update.install.request";',
      },
      {
        file: "internal/server/server.go",
        source:
          'func (s *Server) handleSessionMessage(ctx context.Context, sink frameSink, raw json.RawMessage) { _ = "restart_server_request" }',
      },
    ]),
    [],
    "a declared trigger and the daemon dispatch must still pass",
  );
});

test("MCP exposes no lifecycle entry", () => {
  const files = new Set(productSources().map((entry) => entry.file));
  assert.ok(files.has("internal/server/mcp_server_tools.go"), "MCP tools file is not scanned");
  assert.ok(
    [...files].some((file) => file.startsWith("internal/server/mcp_server_")),
    "no MCP server source is scanned",
  );
  assert.deepEqual(
    describe(mcpLifecycleOffenders()),
    [],
    "MCP exposes a lifecycle ask, preference or implementation",
  );
  const defs = bodyOf("internal/server/mcp_server_tools.go", "mcpToolDefs");
  assert.ok(defs, "mcpToolDefs is gone, so the MCP lifecycle guard has nothing to check");
  assert.deepEqual(
    describe(
      mcpLifecycleOffenders([{ file: "internal/server/mcp_server_tools.go", source: defs.body }]),
    ),
    [],
    "mcpToolDefs exposes a lifecycle ask",
  );
  const stray = mcpLifecycleOffenders([
    {
      file: "internal/server/mcp_server_tools.go",
      source:
        'func mcpToolDefs() { return []mcpToolDefinition{{operation: "daemon.update.install.request"}} }',
    },
    {
      file: "internal/server/mcp_server_controls.go",
      source: "func restart(s *Server) { s.requestControl(ControlRequest{Restart: true}) }",
    },
  ]);
  assert.deepEqual(
    stray.map((hit) => hit.file),
    ["internal/server/mcp_server_tools.go", "internal/server/mcp_server_controls.go"],
    "a new MCP lifecycle entry did not fail the guard",
  );
});

test("every caller of a lifecycle trigger is a declared door", () => {
  const declaredFiles = new Set([
    ...DOORS.map((door) => door.file),
    ...Object.values(TRIGGERS).map((trigger) => trigger.file),
  ]);
  const doorUnits = new Set(DOORS.map((door) => `${door.file}#${door.symbol}`));
  const strays = [];
  for (const [name, trigger] of Object.entries(TRIGGERS)) {
    // Methods are left out: `x.Stop(` is a ticker as often as it is the tray asking the daemon to
    // stop, so the tray's client is covered by the type rule below instead.
    if (name.includes(".")) continue;
    const directory = trigger.file.slice(0, trigger.file.lastIndexOf("/") + 1);
    const pattern = new RegExp(`(?<!\\bfunc\\s)\\b${escape(trigger.symbol)}\\s*\\(`);
    for (const hit of matches(pattern, {
      files: (file) => file.startsWith(directory) && !file.slice(directory.length).includes("/"),
    })) {
      if (doorUnits.has(hit.where)) continue;
      strays.push(`${hit.where}:${hit.line} calls ${name}, which no door declares`);
    }
  }
  // The tray reaches the daemon through one client type. Only the client itself and the doors
  // that trigger it may name it, so a new file in the tray package cannot grow a second way to
  // ask the daemon for anything.
  for (const hit of matches(/\bdaemonClient\b/)) {
    if (!declaredFiles.has(hit.file)) {
      strays.push(`${hit.where}:${hit.line} uses the tray's daemon client, which no door declares`);
    }
  }
  assert.deepEqual(strays, [], "a lifecycle trigger is called from somewhere no door declares");
});

test("every tray menu action is a declared door", () => {
  const fields = structFields("internal/tray/tray_state.go", "trayCallbacks");
  assert.ok(
    fields && fields.length >= 4,
    "the tray's menu callbacks are gone, so this guard has nothing to check",
  );
  const declared = new Set(
    DOORS.filter((door) => door.door === "tray" && door.callback).map((door) => door.callback),
  );
  assert.deepEqual(
    fields.filter((field) => !declared.has(field)),
    [],
    "a tray menu action is missing from the manifest",
  );
  assert.deepEqual(
    [...declared].filter((field) => !fields.includes(field)),
    [],
    "the manifest declares a tray menu action the tray no longer has",
  );
});

test("the web reaches the daemon's lifecycle only through its connection layer", () => {
  const methods = webLifecycleMethods();
  for (const expected of [
    "restartServer",
    "shutdownServer",
    "getDaemonUpdateState",
    "checkAndInstallDaemonUpdate",
  ]) {
    assert.ok(methods.has(expected), `${WEB_CONNECTION_FILE} no longer has ${expected}`);
  }

  const wire = matches(new RegExp(LIFECYCLE_ASKS.map(escape).join("|")), {
    files: (file) => file.startsWith("web/src/"),
  });
  const outside = wire.filter(
    (hit) => !hit.file.startsWith("web/src/protocol/") && !hit.file.startsWith("web/src/daemon/"),
  );
  assert.deepEqual(
    describe(outside),
    [],
    "a web file builds a lifecycle ask itself instead of going through the connection layer",
  );

  const declared = new Set(DOORS.filter((door) => door.door === "web").map((door) => door.file));
  const callers = matches(new RegExp(`\\.?\\b(?:${[...methods].map(escape).join("|")})\\s*\\(`), {
    files: (file) => file.startsWith("web/src/") && !file.startsWith("web/src/daemon/"),
  });
  const undeclared = callers.filter((hit) => !declared.has(hit.file));
  assert.deepEqual(
    describe(undeclared),
    [],
    "a web file calls a lifecycle method and no door declares it",
  );
});

test("each door asks the daemon for its verb", () => {
  for (const door of DOORS) {
    const located = doorBody(door);
    assert.ok(located, `${label(door)} is not declared where the manifest says`);
    const { body } = located;

    const reachable = new Set(
      [...LIFECYCLE_ASKS, ...CONFIG_ASKS].filter((ask) => body.includes(ask)),
    );
    for (const name of door.via) {
      assert.ok(calls(body, name.split(".").pop()), `${label(door)} no longer calls ${name}`);
      for (const ask of triggerAsks(name)) reachable.add(ask);
    }
    for (const ask of door.asks) {
      assert.ok(reachable.has(ask), `${label(door)} never asks the daemon for ${ask}`);
    }

    if (door.runs) {
      assert.ok(body.includes(door.runs), `${label(door)} no longer runs ${door.runs}`);
    }
    if (door.renders) {
      assert.ok(body.includes(door.renders), `${label(door)} no longer renders ${door.renders}`);
    }
    if (door.uses) {
      assert.ok(body.includes(door.uses), `${label(door)} no longer goes through ${door.uses}`);
    }
    if (door.starts) {
      assert.ok(body.includes(door.starts), `${label(door)} no longer starts ${door.starts}`);
    }
    if (door.opens) {
      assert.ok(
        /\bopen\s*\(|OpenLocalWebApp/.test(body),
        `${label(door)} no longer opens the interface`,
      );
      assert.equal(
        reachable.size,
        0,
        `${label(door)} asks the daemon for something; opening is its own small action`,
      );
    }
  }
});

test("no door implements a lifecycle verb", () => {
  for (const door of DOORS) {
    const { body } = doorBody(door);
    const allowed = new Set(door.allows ?? []);

    for (const entry of IMPLEMENTATION) {
      if (allowed.has(entry.id)) continue;
      const hit = entry.pattern.exec(body);
      assert.equal(hit, null, `${label(door)} does ${entry.what} itself (${hit?.[0] ?? ""})`);
    }

    for (const id of door.forbids ?? []) {
      const hit = FORBIDDEN[id].exec(body);
      assert.equal(hit, null, `${label(door)} must never do "${id}" (${hit?.[0] ?? ""})`);
    }

    if (door.asksFirst) {
      // The one signal a door may send is the fallback for a daemon that cannot be asked, so the
      // ask has to come first: a verb that signals before asking is a second implementation.
      const askAt = body.search(/\bdaemonControl\s*\(/);
      const signalAt = body.search(/\bdaemon\.(?:StopRunning|StopRunningWithTimeout)\b/);
      assert.ok(
        askAt >= 0 && signalAt > askAt,
        `${label(door)} signals the daemon process before asking it`,
      );
    }
  }
});

test("no trigger holds lifecycle logic either", () => {
  // A trigger is the function that puts an ask on the wire. It is where a second implementation
  // hides most easily, because the door that calls it still looks like a trigger: the CLI's
  // update trigger used to look the feed up itself while `byspace update` stayed a command.
  const rules = (code, what, forbids) => {
    for (const entry of IMPLEMENTATION) {
      const hit = entry.pattern.exec(code);
      assert.equal(hit, null, `${what} does ${entry.what} itself (${hit?.[0] ?? ""})`);
    }
    for (const id of forbids) {
      const hit = FORBIDDEN[id].exec(code);
      assert.equal(hit, null, `${what} must never do "${id}" (${hit?.[0] ?? ""})`);
    }
  };

  for (const [name, trigger] of Object.entries(TRIGGERS)) {
    const located = bodyOf(trigger.file, trigger.symbol);
    assert.ok(located, `trigger ${name} is no longer declared in ${trigger.file}`);
    rules(stripComments(located.body), `trigger ${name}`, trigger.forbids ?? []);
  }
  for (const name of webLifecycleMethods()) {
    const located = bodyOf(WEB_CONNECTION_FILE, name);
    assert.ok(located, `${WEB_CONNECTION_FILE} no longer declares ${name}`);
    rules(stripComments(located.body), `the connection layer's ${name}`, ["preferences"]);
  }
});

// The surfaces each lifecycle verb has a door on today. A door that disappears from the manifest
// would silently stop being guarded, so the list is asserted rather than trusted.
const COVERAGE = {
  update: ["cli", "tray", "web"],
  restart: ["cli", "tray", "web"],
  stop: ["cli", "tray"],
  reload: ["cli"],
  start: ["cli"],
  // The tray renders the daemon's update state and asks for update, restart, stop and open; it
  // applies no setting of its own. The keep-awake executor used to sit in the tray package and
  // read the daemon's configuration; it is daemon-side now, so the tray has no settings door.
  settings: ["cli", "web"],
  open: ["cli", "tray"],
};

test("every lifecycle verb still has a door on every surface that has one", () => {
  const missing = [];
  for (const [verb, surfaces] of Object.entries(COVERAGE)) {
    for (const surface of surfaces) {
      if (!DOORS.some((door) => door.verb === verb && door.door === surface)) {
        missing.push(`${verb} has no ${surface} door`);
      }
    }
  }
  assert.deepEqual(missing, [], "a door disappeared from the manifest");

  const unknown = [...new Set(DOORS.map((door) => door.verb))].filter(
    (verb) => !(verb in COVERAGE),
  );
  assert.deepEqual(unknown, [], "the manifest declares a verb the coverage table does not know");
});

test("the manifest is honest about what it lists", () => {
  // A door whose file or symbol no longer resolves would make the two tests above pass on
  // nothing, so every entry has to resolve and every surface has to be present.
  for (const door of DOORS) {
    assert.ok(doorBody(door), `${label(door)} does not resolve`);
  }
  for (const surface of ["cli", "tray", "web"]) {
    assert.ok(
      DOORS.some((door) => door.door === surface),
      `the manifest lists no ${surface} door`,
    );
  }
  // 24 since the keep-awake executor moved to the daemon side and stopped being a door.
  assert.ok(DOORS.length >= 24, `only ${DOORS.length} doors are listed; the manifest has shrunk`);
});
