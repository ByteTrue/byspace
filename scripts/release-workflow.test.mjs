import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { verifyReleaseJobs } from "./release-version-utils.mjs";
const release = readFileSync(
  new URL("../.github/workflows/release.yml", import.meta.url),
  "utf8",
).replaceAll("\r", "");
const ci = readFileSync(new URL("../.github/workflows/ci.yml", import.meta.url), "utf8").replaceAll(
  "\r",
  "",
);

test("tag builds and native CI avoid the saturated runner pool and expose an alternate runner", () => {
  for (const workflow of [ci, release]) {
    assert.match(workflow, /macos-15-intel/);
    assert.match(workflow, /macos-latest/);
    assert.match(workflow, /inputs\.macos_runner/);
  }
});

test("test builds validate the same six files as publishing builds, without publishing", () => {
  const pack = release.slice(release.indexOf("  publish:\n    needs:"));
  assert.match(pack, /make checksums/);
  assert.match(pack, /sha256sum --check/);
  assert.match(pack, /name: Publish to GitHub Release\n +if: .*outputs.publish/);
  assert.doesNotMatch(pack.split("steps:")[0], /if: .*outputs.publish/);
});
test("release versions run the full suite directly, even with a green parent", () => {
  assert.doesNotMatch(ci, /release_fast/);
  assert.match(ci, /scripts\/release-workflow\.test\.mjs/);
  assert.match(ci, /macos_runner/);
});

test("the Mac package check uses the version being built for stable and beta", () => {
  assert.match(release, /CFBundleShortVersionString.*\$VERSION/);
  assert.match(release, /VERSION: .*needs.context.outputs.version/);
  assert.doesNotMatch(release, /0\.36\.1/);
});

test("the release gate requires every job and shard declared by CI", () => {
  // The changes job runs before npm ci. Only expand the inline shard lists we use;
  // require an explicit update here if CI starts using additional matrix axes.
  const jobs = ci
    .replace(/^ +#.*\n/gm, "")
    .split("\njobs:\n")[1]
    .split(/^  [\w-]+:\n/m)
    .slice(1);
  const results = new Map();
  for (const job of jobs) {
    const name = job.match(/^    name: (.+)$/m)?.[1];
    assert.ok(name, "Every CI job needs an explicit name");
    const matrix = job.match(/^      matrix:\n((?:        .*\n)+)/m)?.[1];
    const shards = job.match(/^        shard: \[(.+)\]$/m)?.[1].split(/,\s*/);
    if (job.includes("      matrix:")) {
      assert.match(matrix ?? "", /^        shard: \[.+\]\n$/, "Expand new matrix axes for " + name);
      assert.ok(shards, "Expected an inline shard list for " + name);
    }
    for (const shard of shards ?? [null]) {
      const label = name
        .replace("${{ matrix.shard }}", String(shard))
        .replace("${{ strategy.job-total }}", String(shards?.length));
      assert.ok(!results.has(label), "Duplicate CI job: " + label);
      results.set(label, ["success"]);
    }
  }
  assert.deepEqual(verifyReleaseJobs(results), { missing: [], failed: [] });
  for (const name of results.keys()) {
    const partial = new Map(results);
    partial.delete(name);
    assert.deepEqual(verifyReleaseJobs(partial).missing, [name], "Unchecked CI job: " + name);
  }
});
