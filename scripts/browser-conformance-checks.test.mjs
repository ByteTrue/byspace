import assert from "node:assert/strict";
import test from "node:test";
import { checkThinkingOptions, checkProviderRows } from "./browser-conformance-checks.mjs";

test("thinking conformance rejects equal-sized but different declared levels", () => {
  const model = { id: "fixture/reasoner", thinkingOptions: [{ id: "low" }, { id: "high" }] };
  assert.equal(checkThinkingOptions(model, ["Low", "Medium"]).ok, false);
  assert.equal(checkThinkingOptions(model, ["High", "Low"]).ok, true);
  assert.equal(checkThinkingOptions(model, ["Low", "High", "High"]).ok, false);
  assert.equal(checkThinkingOptions(null, ["Low", "High"]).ok, false);
  assert.equal(checkThinkingOptions(model, ["Low", "XHigh"]).ok, false);
});

test("Provider rows and definitions stay separate from quota source labels", () => {
  const definitions = ["claude", "codex", "opencode", "pi"].map((provider) => ({
    provider,
    source: "builtin",
  }));
  const rows = [
    "provider-row-pi",
    "provider-row-claude",
    "provider-row-codex",
    "provider-row-opencode",
  ];
  // Quota inventory can independently show Copilot or Oh My Pi: it is not passed as Provider rows.
  assert.equal(checkProviderRows(definitions, rows).ok, true);
  assert.equal(checkProviderRows(definitions, [...rows, "provider-row-copilot"]).ok, false);
  assert.equal(
    checkProviderRows([...definitions, { provider: "omp", source: "custom" }], rows).ok,
    false,
  );
  assert.equal(checkProviderRows(definitions, rows.slice(1)).ok, false);
  assert.equal(checkProviderRows(definitions.slice(1), rows).ok, false);
});
