import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");

// The daemon decides which web search vendors exist (supportedWebVendor); the settings page offers
// MCP_HUB_WEB_VENDORS. A vendor on one side only is either unreachable or rejected on save.

function goWebVendors() {
  const source = readFileSync(join(root, "internal/mcphub/config/config.go"), "utf8");
  const body = source.match(
    /func supportedWebVendor\(name string\) bool \{\s*switch name \{\s*case ([^:]+):/,
  );
  assert.ok(body, "supportedWebVendor's case list not found in internal/mcphub/config/config.go");
  return [...body[1].matchAll(/"([^"]+)"/g)].map((match) => match[1]);
}

function webWebVendors() {
  const source = readFileSync(join(root, "web/src/protocol/mcp-hub/rpc-schemas.ts"), "utf8");
  const body = source.match(/export const MCP_HUB_WEB_VENDORS = \[([^\]]+)\] as const;/);
  assert.ok(body, "MCP_HUB_WEB_VENDORS not found in web/src/protocol/mcp-hub/rpc-schemas.ts");
  return [...body[1].matchAll(/"([^"]+)"/g)].map((match) => match[1]);
}

test("the settings page offers exactly the web search vendors the daemon accepts", () => {
  const go = goWebVendors();
  const web = webWebVendors();
  assert.ok(go.length > 0, "found no Go web vendors");
  assert.deepEqual([...web].sort(), [...go].sort());
});
