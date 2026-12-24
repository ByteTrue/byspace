import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { readGh, remoteTagCommit } from "./release-reads.mjs";
import {
  selectRuns,
  actions,
  verifyAssets,
  verifyNotes,
  verifyDocker,
  verifyWeb,
} from "./verify-release.mjs";
import { verifyReleaseJobs } from "./release-version-utils.mjs";
import { releaseJobNames } from "./verify-release.mjs";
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

test("race partitions only server, and runs the other packages exactly once", () => {
  const race = ci.split("  go-tests-race:\n")[1].split("\n  go-tests-macos:")[0];
  assert.match(race, /shard: \[race, race-server-1, race-server-2, race-server-3\]/);
  assert.match(
    race,
    /if \[\[ "\$\{\{ matrix.shard \}\}" == race \]\]; then\s+go test -race \.\/internal\/cli \.\/internal\/store -count=1\s+else\s+node scripts\/go-server-shard.mjs \$\{\{ strategy.job-index \}\} \$\(\( \$\{\{ strategy.job-total \}\} - 1 \)\) --race/,
  );
});

test("all browser jobs verify the shared inventory and only one runs relay deployment", () => {
  assert.match(
    ci,
    /--project=browser --project=compact --list --reporter=\.\.\/scripts\/playwright-shard.mjs/,
  );
  assert.match(ci, /path: \|[^:]+\.dev\/browser-tests.json/);
  assert.match(
    ci,
    /npm run test:e2e .* "\$files" --reporter=list,\.\.\/scripts\/playwright-shard.mjs/,
  );
  assert.doesNotMatch(ci, /--shard=/);
  assert.match(ci, /if: matrix.shard == 1\s+run: .* --project=relay-deployment/);
  assert.equal(ci.match(/--project=relay-deployment/g).length, 1);
  assert.match(
    ci,
    /if: matrix.shard == 2\s+run: npm run test:e2e:compact --workspace=@bytetrue\/web/,
  );
  assert.equal(ci.match(/npm run test:e2e:compact/g).length, 1);
});

test("Linux keeps non-server tests and runs each server partition without race instrumentation", () => {
  const normal = ci.slice(ci.indexOf("  go-tests:\n"), ci.indexOf("  go-tests-race:\n"));
  assert.ok(normal.includes("packages=$(go list ./...)"));
  assert.ok(normal.includes("grep -vxF 'github.com/ByteTrue/byspace/internal/server'"));
  assert.ok(normal.includes("go test $other"));
  assert.ok(
    normal.includes(
      "node scripts/go-server-shard.mjs ${{ matrix.shard }} ${{ strategy.job-total }}\n",
    ),
  );
  assert.equal(normal.match(/Install agent CLIs for provider tests/g)?.length, 2);
});

test("the release gate requires every job and shard declared by CI", () => {
  const names = releaseJobNames(ci);
  const results = new Map(names.map((name) => [name, ["success"]]));
  assert.deepEqual(new Set(names), new Set(verifyReleaseJobs(new Map()).missing));
  assert.deepEqual(verifyReleaseJobs(results), { missing: [], failed: [] });
  for (const name of results.keys()) {
    const partial = new Map(results);
    partial.delete(name);
    assert.deepEqual(verifyReleaseJobs(partial).missing, [name], "Unchecked CI job: " + name);
  }
});

const tag = "v1.2.3";
const sha = "f".repeat(40);
const info = { releaseTag: tag, version: "1.2.3", isBeta: false };

test("missing tags are empty; a peeled annotation wins over the tag object", () => {
  const ref = "refs/tags/" + tag;
  assert.equal(remoteTagCommit("", tag), "");
  assert.equal(remoteTagCommit(sha + "\t" + ref, tag), sha);
  assert.equal(
    remoteTagCommit("a".repeat(40) + "\t" + ref + "\n" + sha + "\t" + ref + "^{}", tag),
    sha,
  );
  assert.throws(() => remoteTagCommit("unexpected response", tag), /Unexpected/);
});

test("CI registration and paginated job reads recover from dropped requests", async () => {
  for (const args of [
    ["run", "list"],
    ["api", "repos/test/repo/actions/runs/1/jobs", "--paginate", "--slurp"],
  ]) {
    const delays = [];
    const failures = [
      'Get "https://api.github.com": EOF',
      "net/http: TLS handshake timeout",
      "gh: HTTP 502",
    ];
    const out = await readGh(
      args,
      () => {
        if (failures.length)
          throw Object.assign(new Error("gh failed"), {
            stderr: failures.shift(),
            stdout: "partial",
          });
        return "complete";
      },
      (delay) => delays.push(delay),
    );
    assert.equal(out, "complete");
    assert.deepEqual(delays, [1000, 2000, 4000]);
  }
});

test("persistent read errors stop; auth, missing resources and mutations never get retried", async () => {
  for (const [message, count] of [
    ["unexpected EOF", 4],
    ["HTTP 401", 1],
    ["HTTP 403", 1],
    ["HTTP 404", 1],
    ["invalid repository", 1],
  ]) {
    let calls = 0;
    await assert.rejects(
      readGh(
        ["run", "list"],
        () => {
          calls++;
          throw new Error(message);
        },
        () => {},
      ),
      { message },
    );
    assert.equal(calls, count);
  }
  for (const args of [
    ["workflow", "run", "CI"],
    ["api", "repos/test/repo", "-X", "POST"],
  ]) {
    assert.throws(() => readGh(args, () => assert.fail("unexpected write")), /read-only/);
  }
});

const start = "2026-01-01T00:00:00Z";
const finish = "2026-01-01T00:01:00Z";
const runs = ["ci", "release", "release-notes-sync", "deploy-app", "docker"].map((id, index) => ({
  id,
  path: `.github/workflows/${id}.yml`,
  event: "push",
  head_sha: sha,
  head_branch: index ? tag : "main",
  status: "completed",
  conclusion: "success",
  created_at: index ? finish : start,
  updated_at: "2026-01-01T00:03:00Z",
}));

test("a different ref, event or commit cannot stand in for missing runs", () => {
  for (const replacement of [
    { head_sha: "another" },
    { event: "workflow_dispatch" },
    { head_branch: "main" },
  ]) {
    const changed = [...runs.slice(0, -1), { ...runs.at(-1), ...replacement }];
    assert.deepEqual(selectRuns(changed, tag, sha).missing, ["docker.yml"]);
  }
  assert.throws(
    () => selectRuns([...runs, { ...runs[1], conclusion: "cancelled" }], tag, sha),
    /cancelled/,
  );
});

test("time overlapping runs once and require exact CI shards and relay checks", async () => {
  const steps = [
    "Deploy the release channel",
    "Verify the deployed relay preserves frame order",
    "Pair a fresh browser through the deployed relay",
  ].map((name) => ({ name, conclusion: "success" }));
  const jobs = verifyReleaseJobs(new Map()).missing.map((name) => ({
    name,
    conclusion: "success",
    started_at: start,
    completed_at: finish,
  }));
  const api = (path) => {
    if (path.startsWith("actions/runs?")) return { workflow_runs: runs, total_count: runs.length };
    if (path.startsWith("actions/runs/ci/")) return { jobs, total_count: jobs.length };
    return { jobs: [{ name: "deploy", conclusion: "success", steps }], total_count: 1 };
  };
  const archived = jobs.filter((job) => !job.name.startsWith("go-tests (race-server-"));
  const historical = (path) =>
    path.startsWith("actions/runs/ci/")
      ? { jobs: archived, total_count: archived.length }
      : api(path);
  await assert.rejects(actions(historical, tag, sha, false), /all required jobs/);
  await actions(
    historical,
    tag,
    sha,
    false,
    {},
    archived.map((job) => job.name),
  );
  const report = await actions(api, tag, sha, false);
  assert.equal(report.tagWorkflowsSeconds, 120);
  assert.equal(report.ciThroughPublishSeconds, 180);
  assert.equal(report.runs[0].jobs[0].durationSeconds, 60);
  const partial = {};
  await assert.rejects(
    actions(
      (path) => {
        if (path.includes("/jobs")) throw new Error("HTTP 403");
        return api(path);
      },
      tag,
      sha,
      false,
      partial,
    ),
    /HTTP 403/,
  );
  assert.equal(partial.tagWorkflowsSeconds, 120);
  jobs.push(jobs[0]);
  await assert.rejects(actions(api, tag, sha, false), /all required jobs/);
  jobs.pop();
  steps[2].conclusion = "skipped";
  await assert.rejects(actions(api, tag, sha, false), /Pair a fresh browser/);
});

test("only a published body from the tagged changelog passes, including GitHub mentions", () => {
  const changelog = "## 1.2.3 - 2026-01-01\n\n- Fix by [@demo](https://github.com/demo)";
  const published = {
    tag_name: tag,
    published_at: finish,
    draft: false,
    prerelease: false,
    body: "## 1.2.3 - 2026-01-01\r\n\r\n- Fix by @demo",
  };
  verifyNotes(published, info, changelog);
  for (const change of [{ body: "placeholder" }, { draft: true }, { prerelease: true }]) {
    assert.throws(
      () => verifyNotes({ ...published, ...change }, info, changelog),
      /Release body|publication state/,
    );
  }
});

const hash = (value) => createHash("sha256").update(value).digest("hex");
const manifest = JSON.stringify({
  manifests: ["amd64", "arm64"].map((architecture) => ({
    platform: { os: "linux", architecture },
  })),
});
const digest = "sha256:" + hash(manifest);

test("hash all six downloaded files and bind the container to the release commit", async () => {
  const names = [
    "darwin-arm64.dmg",
    "darwin-arm64.zip",
    "linux-amd64",
    "linux-arm64",
    "windows-amd64.exe",
    "windows-arm64.exe",
  ].map((file) => "byspace-" + file);
  const descriptor = "BySpace-1.2.3-container.txt";
  const files = new Map(names.map((name) => [name, name]));
  files.set(
    descriptor,
    `image=ghcr.io/bytetrue/byspace:1.2.3\ndigest=${digest}\nplatforms=linux/amd64,linux/arm64\nsource=${sha}\n`,
  );
  const line = (name) => hash(files.get(name)) + "  " + name + "\n";
  files.set(descriptor + ".sha256", line(descriptor));
  files.set("SHA256SUMS", names.map(line).join(""));
  const assets = [...files.keys()].map((name) => ({ name, size: 10, state: "uploaded" }));
  const read = (url, consume) => {
    const body = files.get(url.split("/").at(-1));
    return consume ? consume(new Response(body)) : body;
  };
  const report = await verifyAssets(info, sha, assets, read);
  assert.equal(report.digest, digest);
  assert.equal(Object.keys(report.sha256).length, 7);
  await assert.rejects(verifyAssets(info, "wrong", assets, read), /descriptor or source/);
  files.set(names.at(-1), "damaged");
  await assert.rejects(verifyAssets(info, sha, assets, read), /Checksum mismatch/);
  files.set("SHA256SUMS", line(names[0]).repeat(6));
  await assert.rejects(verifyAssets(info, sha, assets, read), /duplicate/);
});

test("compare latest with the versioned manifest according to release channel", async () => {
  const read = (url) => (url.includes("/token?") ? '{"token":"anonymous"}' : manifest);
  assert.deepEqual(await verifyDocker(info, digest, read), { "1.2.3": digest, latest: digest });
  await assert.rejects(verifyDocker({ ...info, isBeta: true }, digest, read), /digest for latest/);
});

test("check the live channel bundle version and relay health independently", async () => {
  const origin = "https://app-beta.byspace.cc.cd";
  const files = new Map([
    [origin + "/", '<title>BySpace</title><script src="/assets/index-demo.js"></script>'],
    [origin + "/assets/index-demo.js", 'name:"byspace",version:"1.2.3-beta.1"'],
    [origin + "/health", '{"status":"ok"}'],
  ]);
  const beta = { isBeta: true, version: "1.2.3-beta.1" };
  const read = (url) => files.get(url);
  assert.equal((await verifyWeb(beta, read)).origin, origin);
  await assert.rejects(verifyWeb({ ...beta, version: "1.2.3" }, read), /Web version/);
  files.set(origin + "/health", '{"status":"down"}');
  await assert.rejects(verifyWeb(beta, read), /Unhealthy/);
});
