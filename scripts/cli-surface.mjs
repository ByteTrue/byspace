// Extracts the CLI surface the node build shipped, and the surface the Go build offers now.
//
// The port is a rewrite, not a redesign: every command and subcommand the node CLI accepted has to
// still exist, because they are in scripts, in docs, and in people's fingers. This comparison is a
// guard against the failure mode that actually happened — four commands quietly went missing and
// nobody noticed until someone typed one of them.

import { readdirSync, readFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const repoRoot = join(dirname(fileURLToPath(import.meta.url)), "..");

export function nodeSurface() {
  return JSON.parse(readFileSync(join(repoRoot, "scripts", "node-surface-snapshot.json"), "utf8"))
    .cli;
}

// goSurface reads `internal/cli/main.go`. Only the dispatch switch counts: the usage text is a
// summary that drifts, and reading it is how the first audit produced a false report.
export function goSurface(root = repoRoot) {
  const source = readFileSync(join(root, "internal", "cli", "main.go"), "utf8");
  const dispatch = source.match(/func Main\([\s\S]*?\n\}/);
  if (!dispatch) throw new Error("internal/cli/main.go: could not find func Main");

  const topLevel = new Set();
  // A case may list several literals: `case "heartbeat", "schedule":`.
  for (const match of dispatch[0].matchAll(/case\s+((?:"[^"]*"\s*,\s*)*"[^"]*")\s*:/g)) {
    for (const literal of match[1].matchAll(/"([^"]*)"/g)) {
      // Flags are dispatched before the switch and handled as top-level cases.
      if (literal[1].startsWith("-")) continue;
      topLevel.add(literal[1]);
    }
  }

  // The command groups live in several files (commands_extra.go, commands_parity.go, ...), so the
  // dispatch tables are collected across the whole package. Reading only main.go reported every
  // group as empty, which is the same false-negative as reading the usage text.
  const cliDir = join(root, "internal", "cli");
  const packageSource = readdirSync(cliDir)
    .filter((name) => name.endsWith(".go") && !name.endsWith("_test.go"))
    .map((name) => readFileSync(join(cliDir, name), "utf8"))
    .join("\n");
  const groups = {};
  for (const [group, names] of Object.entries(groupDispatchTables(packageSource))) {
    groups[group] = [...names].sort();
  }

  return { topLevel: [...topLevel].sort(), groups };
}

// groupDispatchTables finds the switch inside each `run<Group>Cmd` function.
//
// Every command group in internal/cli is one function with a `switch sub` inside it. Reading those
// switches is the only way to know what a group accepts — the same mistake as reading only
// single-literal cases would report a group as missing commands it has.
export function groupDispatchTables(source) {
  const tables = {};
  const functions = source.matchAll(/func run(\w+?)(?:Group)?Cmd\([\s\S]*?\n\}\n/g);
  for (const fn of functions) {
    const name = fn[1].toLowerCase();
    const body = fn[0];
    const names = new Set();
    for (const match of body.matchAll(/case\s+((?:"[^"]*"\s*,\s*)*"[^"]*")\s*:/g)) {
      for (const literal of match[1].matchAll(/"([^"]*)"/g)) {
        if (literal[1].startsWith("-")) continue;
        names.add(literal[1]);
      }
    }
    if (names.size > 0) tables[name] = names;
  }
  // The agent commands live in runAgentGroupCmd, which the regex above catches as "agent".
  // heartbeat and schedule share one function; both names map to the same table.
  if (tables.heartbeat) tables.schedule ??= tables.heartbeat;
  return tables;
}

// CLI subcommands deliberately retired from the Node surface, with the decision that removed them.
// Mirrors scripts/parity-surface.mjs: keeps node-surface-snapshot.json as an untouched historical
// record while ensuring deliberate removals are explicitly accounted for.
const RETIRED_CLI_SUBCOMMANDS = {
  workspace: new Map([
    [
      "rename",
      "docs/adr/0001-one-workspace-per-branch.md (workspaces are named directly by their git branch; replaced by branch rename)",
    ],
  ]),
};

export function retiredCliSubcommands() {
  return RETIRED_CLI_SUBCOMMANDS;
}

// surfaceGaps reports what the node CLI accepted and the Go CLI does not.
export function surfaceGaps(root = repoRoot) {
  const node = nodeSurface();
  const go = goSurface(root);

  const missingTopLevel = node.topLevel.filter((name) => !go.topLevel.includes(name));
  const missingSubcommands = {};
  for (const [group, names] of Object.entries(node.groups)) {
    const available = go.groups[group] ?? [];
    const retired = RETIRED_CLI_SUBCOMMANDS[group];
    const missing = names.filter((name) => !available.includes(name) && !retired?.has(name));
    if (missing.length > 0) missingSubcommands[group] = missing;
  }
  return { missingTopLevel, missingSubcommands };
}
