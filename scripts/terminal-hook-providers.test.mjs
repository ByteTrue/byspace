import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { listProtocolFiles } from "./protocol-source.mjs";

// Three lists describe the same set of providers: the Go registry that installs hooks, the
// protocol enum clients validate against, and the web settings list that renders switches.
// Pi lived in the latter two but not the Go registry, so every daemon start and every toggle
// silently left its extension on disk. Keep the lists mechanically equal.

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const read = (relative) => readFileSync(join(repoRoot, relative), "utf8");

// The body of a composite literal, brace- or bracket-matched so nested entries cannot end it
// early.
function literalBody(source, declaration, open, close) {
  const start = source.indexOf(open, source.indexOf(declaration));
  assert.ok(start > 0, `${declaration} not found`);
  let depth = 0;
  for (let i = start; i < source.length; i += 1) {
    if (source[i] === open) depth += 1;
    else if (source[i] === close && (depth -= 1) === 0) return source.slice(start, i + 1);
  }
  throw new Error(`${declaration} is not closed`);
}

function quoted(body) {
  return [...body.matchAll(/"([^"]+)"/g)].map((match) => match[1]);
}

test("terminal activity hook providers agree across Go, protocol, and web", () => {
  const goProviders = literalBody(
    read("internal/agent/hooks/registry.go"),
    "var Providers",
    "{",
    "}",
  );
  const goIds = [...goProviders.matchAll(/\bID:\s+"([^"]+)"/g)].map((match) => match[1]);

  const protocolSource = listProtocolFiles(repoRoot)
    .map((file) => read(file))
    .find((source) => source.includes("TERMINAL_AGENT_HOOK_PROVIDER_IDS"));
  assert.ok(protocolSource, "TERMINAL_AGENT_HOOK_PROVIDER_IDS not found in protocol modules");
  const protocolIds = quoted(
    literalBody(protocolSource, "TERMINAL_AGENT_HOOK_PROVIDER_IDS", "[", "]"),
  );

  const webProviders = literalBody(
    read("web/src/settings/terminal-agent-hooks-config.ts"),
    "TERMINAL_AGENT_HOOK_PROVIDERS",
    "[",
    "]",
  );
  const webIds = [...webProviders.matchAll(/\{\s*id:\s*"([^"]+)"/g)].map((match) => match[1]);

  // An empty extractor would make the comparisons below pass on an empty surface.
  assert.ok(goIds.length >= 4, `Go provider list looks empty: ${goIds.length}`);
  assert.ok(protocolIds.length >= 4, `protocol provider list looks empty: ${protocolIds.length}`);
  assert.ok(webIds.length >= 4, `web provider list looks empty: ${webIds.length}`);

  const sorted = (ids) => [...ids].sort();
  assert.deepEqual(sorted(goIds), sorted(protocolIds), "Go registry and protocol disagree");
  assert.deepEqual(sorted(goIds), sorted(webIds), "Go registry and web settings disagree");
});
