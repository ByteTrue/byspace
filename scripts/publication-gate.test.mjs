import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";

// The changes job runs before dependency installation. Exercise the checked-in Bash with
// synthetic refs and a successful push lookup, without a Git remote or GitHub credentials.
function workflow(name) {
  return readFileSync(
    new URL("../.github/workflows/" + name + ".yml", import.meta.url),
    "utf8",
  ).replaceAll("\r", "");
}
const release = workflow("release");
const deploy = workflow("deploy-app");
const sha = "a".repeat(40);
const other = "b".repeat(40);
const tag = "v1.2.3";
const linux = { skip: process.platform !== "linux" };

function step(source, header) {
  const block = source.split("      - " + header + "\n")[1]?.split(/\n      - /)[0];
  assert.ok(block, header);
  const body = block.split("        run: |\n")[1];
  assert.ok(body, header);
  return body.split(/\n(?= {0,9}\S)/)[0].replace(/^ {10}/gm, "");
}

function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), "publication-gate-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  writeFileSync(join(cwd, "package.json"), '{"version":"1.2.3"}');
  writeFileSync(join(cwd, "gh"), '#!/bin/bash\n[[ "$1 $2" == "run list" ]] || exit 1\necho 42\n', {
    mode: 0o700,
  });
  writeFileSync(
    join(cwd, "git"),
    `#!/bin/bash
case "$1:$2" in
  fetch:origin) exit 0 ;;
  rev-parse:HEAD) echo "$HEAD_SHA" ;;
  rev-parse:origin/main|rev-parse:FETCH_HEAD) echo "$MAIN_SHA" ;;
  rev-parse:refs/tags/*|rev-list:-n*) echo "$TAG_SHA" ;;
  rev-parse:"$GITHUB_SHA^{commit}") echo "$GITHUB_SHA" ;;
  *) exit 1 ;;
esac
`,
    { mode: 0o700 },
  );
  mkdirSync(join(cwd, "scripts"));
  const verifier = join(cwd, "scripts/verify-full-ci.mjs");
  writeFileSync(
    verifier,
    `
import assert from "node:assert/strict";
assert.deepEqual(process.argv.slice(2), ["--sha", "${sha}"]);
assert.equal(process.env.GH_TOKEN, "fixture");
process.exit(Number(process.env.VERDICT));
`,
  );
  return {
    removeVerifier: () => rmSync(verifier),
    run(body, overrides = {}) {
      const result = spawnSync("bash", ["-e", "-c", body], {
        cwd,
        encoding: "utf8",
        env: {
          PATH: [cwd, dirname(process.execPath), "/usr/bin", "/bin"].join(":"),
          GITHUB_REPOSITORY: "ByteTrue/byspace",
          GITHUB_EVENT_NAME: "push",
          GITHUB_SHA: sha,
          HEAD_SHA: sha,
          MAIN_SHA: sha,
          TAG_SHA: sha,
          SHA: sha,
          EXPECTED_SHA: sha,
          GH_TOKEN: "fixture",
          GITHUB_REF: "refs/tags/" + tag,
          RELEASE_TAG: tag,
          SOURCE_REF: tag,
          TAG: tag,
          GITHUB_ENV: join(cwd, "env"),
          GITHUB_OUTPUT: join(cwd, "output"),
          SHOULD_PUBLISH: "true",
          VERDICT: "0",
          ...overrides,
        },
      });
      assert.notEqual(result.status, null, result.stderr);
      return result.status;
    },
    output: () => readFileSync(join(cwd, "output"), "utf8"),
  };
}

test("a successful push lookup alone cannot authorize tag or manual publication", linux, (t) => {
  const f = fixture(t);
  const context = step(release, "id: release");
  for (const event of ["push", "workflow_dispatch"]) {
    const env = { GITHUB_EVENT_NAME: event };
    assert.equal(f.run(context, { ...env, VERDICT: "17" }), 17, event);
    assert.equal(f.run(context, env), 0, event);
    assert.notEqual(f.run(context, { ...env, TAG_SHA: other }), 0);
  }
  const moved = { MAIN_SHA: other };
  assert.notEqual(f.run(context, moved), 0);
  // A packaging retry can still target an older, fully verified release tag.
  assert.equal(
    f.run(context, { ...moved, GITHUB_EVENT_NAME: "workflow_dispatch", GITHUB_SHA: other }),
    0,
  );
  f.removeVerifier();
  assert.notEqual(f.run(context), 0);
  assert.notEqual(f.run(context, { GITHUB_EVENT_NAME: "workflow_dispatch" }), 0);
});

test("manual package checks need no verifier and cannot push an image or publish", linux, (t) => {
  const f = fixture(t);
  f.removeVerifier();
  const dry = { GITHUB_EVENT_NAME: "workflow_dispatch", SHOULD_PUBLISH: "false", SOURCE_REF: sha };
  assert.equal(f.run(step(release, "id: release"), dry), 0);
  assert.equal(f.run(step(release, "name: Check whether the image may be pushed"), dry), 0);
  assert.match(f.output(), /^publish=false$/m);
  assert.match(f.output(), /^push=false$/m);
  assert.match(
    release,
    /SHOULD_PUBLISH: \$\{\{ github.event_name != 'workflow_dispatch' \|\| inputs.publish \}\}/,
  );
  assert.match(
    release,
    /^  docker:\n    needs: context\n    if: needs.context.outputs.publish == 'true'$/m,
  );
  assert.match(workflow("docker"), /push: false/);
  assert.doesNotMatch(workflow("docker"), /push: true/);
});

test("publication and deployment recheck full evidence at the checked-out SHA", linux, (t) => {
  const f = fixture(t);
  const image = step(release, "name: Revalidate remote release tag before image push");
  const publish = step(release, "name: Recheck full CI before publication");
  const initial = step(deploy, "name: Verify exact current-main CI SHA");
  const deployCheck = step(deploy, "name: Recheck full CI before deployment");
  const manual = { GITHUB_REF: "refs/heads/main", GITHUB_EVENT_NAME: "workflow_dispatch" };
  for (const [body, env] of [
    [image, {}],
    [publish, {}],
    [publish, { GITHUB_EVENT_NAME: "workflow_dispatch", GITHUB_SHA: other }],
    [initial, {}],
    [initial, manual],
    [deployCheck, {}],
    [deployCheck, manual],
  ]) {
    assert.equal(f.run(body, env), 0);
    assert.equal(f.run(body, { ...env, VERDICT: "17" }), 17);
    assert.notEqual(f.run(body, { ...env, HEAD_SHA: other }), 0);
  }
  assert.notEqual(f.run(image, { TAG_SHA: other }), 0);
  assert.notEqual(f.run(deployCheck, { GITHUB_SHA: other }), 0);
  assert.notEqual(f.run(deployCheck, { MAIN_SHA: other }), 0);
  assert.notEqual(f.run(deployCheck, { TAG_SHA: other }), 0);
  f.removeVerifier();
  for (const body of [image, publish, initial, deployCheck]) assert.notEqual(f.run(body), 0);
});

test("each publication gate runs directly before its write with the same condition", () => {
  function check(source, gate, write, condition) {
    const steps = source.split(/^      - /m);
    const index = steps.findIndex((block) => block.startsWith("name: " + gate + "\n"));
    assert.ok(index > 0, gate);
    assert.ok(steps[index + 1].startsWith(write), write);
    for (const block of steps.slice(index, index + 2)) {
      assert.equal(block.match(/^        if: (.+)$/m)?.[1], condition);
      assert.doesNotMatch(block, /continue-on-error:/);
    }
  }
  check(
    release,
    "Revalidate remote release tag before image push",
    "uses: docker/build-push-action@",
    "steps.plan.outputs.push == 'true'",
  );
  check(
    release,
    "Recheck full CI before publication",
    "name: Publish to GitHub Release",
    "needs.context.outputs.publish == 'true'",
  );
  check(deploy, "Recheck full CI before deployment", "name: Deploy the release channel", undefined);
});
