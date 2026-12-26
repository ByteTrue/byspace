import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import test from "node:test";
import { partition, timings } from "./ci-shards.mjs";
import { browserShard, fileFilter, filesForShards } from "./playwright-shard.mjs";

const desktop = { project: "browser", name: "sidebar-workspace.spec.ts", ids: ["desktop"] };
const compact = { project: "compact", name: "../compact/core-flows.spec.ts", ids: ["phone"] };

test("discovery requires both projects, but only desktop tests are sharded", () => {
  assert.deepEqual(filesForShards([desktop, compact]), { [desktop.name]: desktop.ids });
  assert.throws(() => filesForShards([desktop]), /core-flows/);
  assert.throws(() => filesForShards([compact]), /sidebar-workspace/);
  assert.throws(() => filesForShards([desktop, { ...compact, ids: [] }]), /core-flows/);
});

test("browser and compact must stay in their own directories and exclude live specs", () => {
  for (const invalid of [
    { ...desktop, project: "compact" },
    { ...compact, project: "browser" },
    { ...desktop, name: "provider.real.spec.ts" },
    { ...compact, name: "../compact/provider.real.spec.ts" },
    { ...desktop, project: "real-provider" },
  ]) {
    assert.throws(() => filesForShards([desktop, compact, invalid]), /Unexpected/);
  }
});

test("a desktop shard cannot accept compact tests or require the whole inventory", () => {
  const nested = { ...desktop, name: "nested/feature.spec.ts" };
  assert.deepEqual(filesForShards([nested], { shard: true }), { [nested.name]: nested.ids });
  assert.throws(() => filesForShards([nested, compact], { shard: true }), /Unexpected/);
});

test("long cases balance across shards regardless of discovery order", () => {
  const entries = [
    ["a", 10],
    ["b", 1],
    ["c", 9],
    ["d", 2],
  ];
  const shards = partition(new Map(entries), 2);
  assert.deepEqual(
    shards.map((s) => s.ms),
    [11, 11],
  );
  assert.deepEqual(partition(new Map(entries.toReversed()), 2), shards);
});

test("browser filters select each discovered file once, including new and nested specs", () => {
  const files = {
    "a.spec.ts": ["1", "2"],
    "sub/a.spec.ts": ["3"],
    "A.spec.ts": ["4"],
    "[x]+.spec.ts": ["5"],
    "agent-message-submission.spec.ts": ["6"],
  };
  const filters = [1, 2, 3].map((index) => {
    const names = browserShard(files, index + "/3");
    assert.ok(names.length);
    const pattern = fileFilter(names);
    assert.match(pattern, /^\/.*\/$/);
    return new RegExp(pattern.slice(1, -1));
  });
  for (const name of Object.keys(files))
    assert.equal(filters.filter((f) => f.test("/root/web/e2e/browser/" + name)).length, 1, name);
  for (const f of filters) {
    assert.equal(f.test("/root/web/e2e/browser/other/a.spec.ts"), false);
    assert.equal(f.test("/root/web/e2e/browser/aXspec.ts"), false);
    assert.equal(f.test("/root/web/e2e/browser/relay-deployment-reconnect.real.spec.ts"), false);
  }
});

test("bad shard inputs cannot turn into empty or full-suite runs", () => {
  for (const shard of ["0/1", "1/0", "2/1", "1/2", "1.5/2", "1/1/1", "1"]) {
    assert.throws(() => browserShard({ "only.spec.ts": ["test"] }, shard));
  }
  assert.throws(() => browserShard({}, "1/1"));
  assert.throws(() => browserShard({ "empty.spec.ts": [] }, "1/1"));
  for (const ms of [
    ...Object.values(timings.browser),
    timings.browserDefault,
    ...Object.values(timings.server),
    timings.serverDefault,
  ]) {
    assert.ok(Number.isSafeInteger(ms) && ms > 0);
  }
});

test("recorded browser timings name current spec files", () => {
  for (const name of Object.keys(timings.browser)) {
    assert.ok(
      existsSync(new URL("../web/e2e/browser/" + name, import.meta.url)),
      "stale browser timing: " + name,
    );
  }
});
