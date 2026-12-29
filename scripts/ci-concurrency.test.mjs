import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

test("full CI dispatches use the exact commit while other events retain their ref groups", () => {
  const ci = readFileSync(new URL("../.github/workflows/ci.yml", import.meta.url), "utf8");
  const concurrency = ci.replaceAll("\r", "").split("\nconcurrency:\n")[1].split("\n\n")[0];
  assert.equal(
    concurrency,
    [
      "  group: ci-${{ github.workflow }}-${{ github.event_name == 'workflow_dispatch' && github.sha || github.ref }}",
      "  cancel-in-progress: ${{ github.event_name == 'pull_request' || github.event_name == 'push' }}",
    ].join("\n"),
  );
});
