import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import test from "node:test";
import { partition, timings } from "./ci-shards.mjs";
import { browserShard, fileFilter } from "./playwright-shard.mjs";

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
