import { readFileSync } from "node:fs";

// Relative weights in ms, never a test inventory. The Go entries retain the
// Windows v0.36.1 audit baseline (top-level PASS times >= 2s) for the tests that
// still exist in v0.37.1; removed tests were pruned and unseen tests use 0.39s.
// Browser means per timed case are refreshed from successful CI run 51369352232
// (2026-12-23); specs skipped in that run use the overall case mean.
// Refresh from go test -v ./internal/server and the Playwright list reporter.
export const timings = JSON.parse(
  readFileSync(new URL("./shard-timings.json", import.meta.url), "utf8"),
);

// Longest processing time first. All runners must agree even if discovery order differs.
export function partition(weights, count) {
  if (!Number.isInteger(count) || count < 1 || count > weights.size)
    throw Error("Invalid shard count");
  const shards = Array.from({ length: count }, () => ({ names: [], ms: 0 }));
  const order = [...weights.keys()].sort().sort((a, b) => weights.get(b) - weights.get(a));
  for (const name of order) {
    const ms = weights.get(name);
    if (!Number.isFinite(ms) || ms <= 0) throw Error("Invalid weight: " + name);
    const target = shards.reduce((a, b) => (a.ms <= b.ms ? a : b));
    target.names.push(name);
    target.ms += ms;
  }
  return shards;
}
