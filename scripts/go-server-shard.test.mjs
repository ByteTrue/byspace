import test from "node:test";
import assert from "node:assert/strict";
import { serverShard } from "./go-server-shard.mjs";

test("a partition covers every Go test name once, including examples and fuzz seeds", () => {
  const names = [
    "TestA",
    "TestAb",
    "TestAnother",
    "TestB",
    "TestC",
    "TestD",
    "TestD9",
    "TestLong",
    "ExampleHello",
    "FuzzEngine",
    "Test_foo",
    "TestAlias",
  ];
  const output = [...names, "ok  byspace/internal/server 1s", "BenchmarkExample"].join("\r\n");
  const partitions = [1, 2, 3, 4].map((index) => new RegExp(serverShard(output, index, 4)));
  for (const name of names) assert.equal(partitions.filter((re) => re.test(name)).length, 1, name);
  for (const re of partitions) {
    assert.ok(names.some((n) => re.test(n)));
    assert.equal(re.test("TestAliasMore"), false);
    assert.equal(re.test("BenchmarkExample"), false);
  }
});

test("a failed listing, empty partition or invalid index cannot pass as an empty suite", () => {
  for (const args of [
    ["FAIL", 1, 3],
    ["TestFoo\nTestFoo", 1, 2],
    ["TestFoo|TestBar", 1, 1],
    ["TestOne", 3, 4],
    ["TestOne", 0, 1],
    ["TestOne", 2, 1],
    ["TestOne", 1, 0],
  ])
    assert.throws(() => serverShard(...args));
});
