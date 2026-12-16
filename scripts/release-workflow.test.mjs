import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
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
