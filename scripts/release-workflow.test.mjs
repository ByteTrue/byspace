import { nativeExecution, workflow as armWorkflow } from "./native-ci.fixture.mjs";
import test from "node:test";
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createHash } from "node:crypto";
import { readGh, remoteTagCommit } from "./release-reads.mjs";
import {
  selectRuns,
  releaseWorkflows,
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

test("the reviewed CI fixture matches the checked-in workflow blob", () => {
  const blob = createHash("sha1")
    .update(`blob ${Buffer.byteLength(ci)}\0`)
    .update(ci)
    .digest("hex");
  assert.equal(
    blob,
    armWorkflow.sha,
    "Review CI routing, native commands and jobs before rotating the pin",
  );
});

test("native CI runs on Apple Silicon while release builds retain both runner pools", () => {
  const mac = ci.split("  go-tests-macos:\n")[1].split("\n  go-tests-windows:")[0];
  assert.match(mac, /^    runs-on: macos-15$/m);
  assert.ok(mac.includes('test "$(uname -m)" = arm64'));
  assert.match(release, /macos-15-intel/);
  assert.match(release, /macos-latest/);
  assert.match(release, /inputs\.macos_runner/);
});

test("test builds validate the same six files as publishing builds, without publishing", () => {
  const pack = release.slice(release.indexOf("  publish:\n    needs:"));
  assert.match(pack, /make checksums/);
  assert.match(pack, /sha256sum --check/);
  assert.match(pack, /name: Publish to GitHub Release\n +if: .*outputs.publish/);
  assert.doesNotMatch(pack.split("steps:")[0], /if: .*outputs.publish/);
});
test("release versions have no shortcut through a green parent", () => {
  assert.doesNotMatch(ci, /release_fast/);
  assert.match(ci, /scripts\/release-workflow\.test\.mjs/);
  assert.doesNotMatch(ci, /macos_runner/);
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
    assert.deepEqual(selectRuns({ runs: changed, tag, sha }).missing, ["docker.yml"]);
  }
  assert.throws(
    () => selectRuns({ runs: [...runs, { ...runs[1], conclusion: "cancelled" }], tag, sha }),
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
  await assert.rejects(actions({ legacy: true, api: historical, tag, sha }), /all required jobs/);
  await actions({
    legacy: true,
    api: historical,
    tag,
    sha,
    expectedJobs: archived.map((job) => job.name),
  });
  const report = await actions({ legacy: true, api, tag, sha });
  assert.equal(report.tagWorkflowsSeconds, 120);
  assert.equal(report.ciThroughPublishSeconds, 180);
  assert.equal(report.runs[0].jobs[0].durationSeconds, 60);
  const partial = {};
  await assert.rejects(
    actions({
      legacy: true,
      api: (path) => {
        if (path.includes("/jobs")) throw new Error("HTTP 403");
        return api(path);
      },
      tag,
      sha,
      report: partial,
    }),
    /HTTP 403/,
  );
  assert.equal(partial.tagWorkflowsSeconds, 120);
  jobs.push(jobs[0]);
  await assert.rejects(actions({ legacy: true, api, tag, sha }), /all required jobs/);
  jobs.pop();
  steps[2].conclusion = "skipped";
  await assert.rejects(actions({ legacy: true, api, tag, sha }), /Pair a fresh browser/);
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
const nativeFiles = [
  "byspace-darwin-arm64.dmg",
  "byspace-darwin-arm64.zip",
  "byspace-linux-amd64",
  "byspace-linux-arm64",
  "byspace-windows-amd64.exe",
  "byspace-windows-arm64.exe",
];

function fakeReleaseService() {
  const { readFileSync: readFixture, writeFileSync: writeFixture } = require("node:fs");
  const { basename } = require("node:path");
  const { createHash: hashAsset } = require("node:crypto");
  const state = JSON.parse(readFixture("service.json", "utf8"));
  const [command, action, ...args] = process.argv.slice(2);
  const tool = basename(process.argv[1]);
  const save = () => writeFixture("service.json", JSON.stringify(state));
  const output = (result) => console.log(JSON.stringify(result));
  const releases = "repos/ByteTrue/byspace/releases";
  const endpoint = releases + "/1";
  function upload(path) {
    const contents = readFixture(path);
    const name = basename(path);
    if (state.release.assets.some((asset) => asset.name === name)) {
      throw new Error("Duplicate upload " + name);
    }
    if (name === state.interruptOn) {
      state.release.assets.push({ id: 20, name, size: 0, state: "starter" });
      save();
      process.exit(1);
    }
    state.release.assets.push({
      id: state.nextId++,
      name,
      size: contents.length,
      state: "uploaded",
      digest:
        "sha256:" +
        hashAsset("sha256")
          .update(name === state.corruptOn ? "wrong" : contents)
          .digest("hex"),
    });
    save();
    if (name === state.moveTagOn) {
      state.remote = "b".repeat(40);
      save();
    }
  }

  function create({ draft, prerelease, releaseTag, target }) {
    state.release = {
      id: 1,
      tag_name: releaseTag,
      target_commitish: target,
      draft,
      prerelease,
      published_at: draft ? null : "2026-12-29T00:00:00Z",
      assets: [],
    };
    if (!draft) state.publications++;
    save();
  }

  function git() {
    if (command === "fetch" && action === "origin") {
      state.fetched = state.remote;
      save();
    } else if (command === "rev-parse" && action === "HEAD") {
      console.log(state.head);
    } else if (command === "rev-parse" && action === `refs/tags/${process.env.TAG}^{commit}`) {
      console.log(state.fetched);
    } else {
      throw new Error("Unexpected git call");
    }
  }

  function legacyRelease() {
    switch (action) {
      case "view":
        if (!state.release) process.exitCode = 1;
        break;
      case "create":
        create({
          draft: args.includes("--draft"),
          prerelease: args.includes("--prerelease"),
          releaseTag: args[0],
          target: state.head,
        });
        break;
      case "upload":
        for (const path of args.filter((arg) => arg.startsWith("dist/"))) upload(path);
        break;
      default:
        throw new Error("Unexpected release command " + action);
    }
  }

  function readApi() {
    if (action === endpoint) {
      output(existingRelease());
    } else if (action === "--paginate" && args[0] === releases + "?per_page=100") {
      if (state.listUnavailable) process.exit(1);
      output(state.release ? [state.release] : []);
    } else if (action === "--paginate" && args[0] === endpoint + "/assets?per_page=100") {
      const { assets } = existingRelease();
      output(assets);
      if (state.failFinalAssetPage && assets.some((asset) => asset.name === "SHA256SUMS")) {
        process.exit(1);
      }
    } else {
      throw new Error("Unexpected collection " + args[0]);
    }
  }

  function mutateApi() {
    const [method, path, ...fields] = args;
    function field(name) {
      return fields.find((value) => value.startsWith(name + "="))?.slice(name.length + 1);
    }
    if (method === "POST" && path === releases) {
      if (state.release) throw new Error("Duplicate release");
      create({
        draft: field("draft") === "true",
        prerelease: field("prerelease") === "true",
        releaseTag: field("tag_name"),
        target: field("target_commitish"),
      });
      output(state.release);
    } else if (method === "DELETE" && path.startsWith(releases + "/assets/")) {
      const draft = existingRelease();
      const id = Number(basename(path));
      draft.assets = draft.assets.filter((asset) => asset.id !== id);
      save();
    } else if (method === "PATCH" && path === endpoint && field("draft") === "false") {
      const draft = existingRelease();
      draft.draft = false;
      draft.published_at = "2026-12-29T00:00:00Z";
      state.publications++;
      state.assetsAtPublication = draft.assets;
      save();
      if (state.losePublishResponse) process.exit(1);
      output(state.release);
    } else {
      throw new Error("Unexpected release mutation " + method + " " + path);
    }
  }

  function curl() {
    existingRelease();
    const url = new URL(args.at(-1));
    if (
      url.origin !== "https://uploads.github.com" ||
      url.pathname !== "/" + endpoint + "/assets"
    ) {
      throw new Error("Wrong upload endpoint");
    }
    const path = args[args.indexOf("--data-binary") + 1].slice(1);
    if (url.searchParams.get("name") !== basename(path)) throw new Error("Wrong upload name");
    upload(path);
  }

  function existingRelease() {
    if (!state.release) throw new Error("Release does not exist");
    return state.release;
  }

  if (tool === "docker") {
    if (command === "buildx" && action === "imagetools" && args[0] === "inspect") {
      if (args[1] !== process.env.IMAGE || args[2] !== "--raw") process.exit(2);
      process.stdout.write(state.registry);
    } else if (command === "run") {
      if (args.at(-1) !== "ghcr.io/bytetrue/byspace@" + process.env.IMAGE_DIGEST) process.exit(2);
    } else if (command === "port") console.log("127.0.0.1:12345");
    else if (command !== "rm") process.exit(2);
  } else if (tool === "curl" && command === "--fail") {
    if (!args.at(-1).startsWith("http://127.0.0.1:12345/")) process.exit(2);
  } else if (tool === "git") git();
  else if (tool === "curl") curl();
  else if (command === "release") legacyRelease();
  else if (command === "api" && action === "--method") mutateApi();
  else if (command === "api") readApi();
  else throw new Error(`Unexpected ${tool} call: ${process.argv.slice(2).join(" ")}`);
}

function stageRelease({ t, releaseTag = "v1.2.3" }) {
  const cwd = mkdtempSync(join(tmpdir(), "byspace-release-workflow-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  mkdirSync(join(cwd, "dist"));
  const checksums = [];
  for (const name of nativeFiles) {
    const contents = `fixture contents for ${name}\n`;
    writeFileSync(join(cwd, "dist", name), contents);
    checksums.push(`${hash(contents)}  ${name}\n`);
  }
  writeFileSync(join(cwd, "dist", "SHA256SUMS"), checksums.join(""));
  const env = {
    PATH: `${cwd}:/usr/bin:/bin`,
    TAG: releaseTag,
    VERSION: releaseTag.slice(1),
    SHA: "a".repeat(40),
    IMAGE: "ghcr.io/bytetrue/byspace:" + releaseTag.slice(1),
    IMAGE_DIGEST: digest,
    PUSH_IMAGE: "true",
    BUILT_DIGEST: digest,
    GITHUB_EVENT_NAME: "push",
    GITHUB_RUN_ID: "1",
    GITHUB_RUN_ATTEMPT: "1",
    GITHUB_OUTPUT: join(cwd, "output"),
    GITHUB_ENV: join(cwd, "variables"),
    GITHUB_REPOSITORY: "ByteTrue/byspace",
    GH_TOKEN: "fake-release-token",
    RUNNER_TEMP: cwd,
    NATIVE_ASSETS: release.match(/^      NATIVE_ASSETS: (.+)$/m)?.[1],
  };
  for (const tool of ["gh", "git", "curl", "docker"]) {
    writeFileSync(join(cwd, tool), `#!${process.execPath}\n(${fakeReleaseService})();\n`, {
      mode: 0o700,
    });
  }
  symlinkSync(process.execPath, join(cwd, "node"));
  mkdirSync(join(cwd, "scripts"));
  writeFileSync(
    join(cwd, "scripts", "verify-full-ci.mjs"),
    `
    import {readFileSync} from "node:fs";
    const state = JSON.parse(readFileSync("service.json", "utf8"));
    const [flag, sha, ...extra] = process.argv.slice(2);
    if (flag !== "--sha" || sha !== state.head || extra.length) throw new Error("Invalid CI request");
    if (state.rejectAfterUpload && state.release?.assets.length === 9)
      throw new Error("Full CI rejected after upload");
  `,
  );
  const serviceFile = join(cwd, "service.json");
  const save = (state) => writeFileSync(serviceFile, JSON.stringify(state));
  const read = () => JSON.parse(readFileSync(serviceFile, "utf8"));
  save({
    registry: manifest,
    head: "a".repeat(40),
    remote: "a".repeat(40),
    nextId: 30,
    publications: 0,
  });
  function step({ name, overrides = {}, directory = cwd }) {
    const body = release
      .split("      - name: " + name + "\n")[1]
      .split("        run: |\n")[1]
      .split(/\n(?=\S| {0,9}\S)/)[0]
      .replace(/^ {10}/gm, "");
    return spawnSync("bash", ["-e", "-c", body], {
      cwd: directory,
      env: { ...env, ...overrides },
      encoding: "utf8",
    });
  }
  return {
    save,
    read,
    step,
    checkDownloads: () =>
      step({ name: "Verify the full download set", directory: join(cwd, "dist") }),
    output: () => readFileSync(env.GITHUB_OUTPUT, "utf8"),
    tags: () => readFileSync(env.GITHUB_ENV, "utf8"),
    removeFile: (name) => rmSync(join(cwd, "dist", name)),
    run: (overrides) => step({ name: "Publish to GitHub Release", overrides }),
  };
}

test(
  "an interrupted native asset upload leaves no public release",
  { skip: process.platform !== "linux" },
  (t) => {
    const fixture = stageRelease({ t });
    fixture.save({ ...fixture.read(), interruptOn: nativeFiles[1] });
    const result = fixture.run();
    assert.notEqual(result.status, 0, result.stderr);
    const state = fixture.read();
    assert.equal(state.publications, 0);
    assert.equal(state.release.draft, true);
    assert.deepEqual(
      state.release.assets.map((asset) => [asset.name, asset.state]),
      [
        [nativeFiles[0], "uploaded"],
        [nativeFiles[1], "starter"],
      ],
    );
  },
);

const linuxOnly = { skip: process.platform !== "linux" };

test("a full CI rejection after all nine uploads leaves the release private", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), rejectAfterUpload: true });
  const result = fixture.run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Full CI rejected after upload/);
  const state = fixture.read();
  assert.equal(state.release.assets.length, 9);
  assert.ok(state.release.assets.every((asset) => asset.state === "uploaded"));
  assert.equal(state.release.draft, true);
  assert.equal(state.publications, 0);
});

test("a tag moved during upload cannot publish the staged files", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), moveTagOn: "SHA256SUMS" });
  const result = fixture.run();
  assert.equal(fixture.read().publications, 0);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Remote tag v1.2.3 moved/);
  assert.equal(fixture.read().release.draft, true);
});

test(
  "a prerelease retry completes the same draft and leaves unrelated assets alone",
  linuxOnly,
  (t) => {
    const fixture = stageRelease({ t, releaseTag: "v1.2.3-beta.1" });
    fixture.save({ ...fixture.read(), interruptOn: nativeFiles[1] });
    assert.notEqual(fixture.run().status, 0);
    const state = fixture.read();
    const kept = state.release.assets[0];
    const unrelated = { id: 21, name: "release-extras.txt", size: 1, state: "uploaded" };
    state.release.assets.push(unrelated);
    delete state.interruptOn;
    fixture.save(state);
    const result = fixture.run();
    assert.equal(result.status, 0, result.stderr);
    const published = fixture.read();
    assert.equal(published.publications, 1);
    assert.equal(published.release.id, state.release.id);
    assert.equal(published.release.draft, false);
    assert.equal(published.release.prerelease, true);
    assert.deepEqual(
      published.assetsAtPublication.map(({ name }) => name).sort(),
      [
        ...nativeFiles,
        "SHA256SUMS",
        "BySpace-1.2.3-beta.1-container.txt",
        "BySpace-1.2.3-beta.1-container.txt.sha256",
        unrelated.name,
      ].sort(),
    );
    assert.equal(
      published.assetsAtPublication.every((asset) => asset.state === "uploaded"),
      true,
    );
    assert.deepEqual(published.release.assets.slice(0, 2), [kept, unrelated]);
  },
);

test(
  "a stable publish with a lost response is recognized on retry without editing",
  linuxOnly,
  (t) => {
    const fixture = stageRelease({ t });
    fixture.save({ ...fixture.read(), losePublishResponse: true });
    assert.notEqual(fixture.run().status, 0);
    const published = fixture.read();
    assert.equal(published.publications, 1);
    assert.equal(published.release.draft, false);
    assert.equal(published.release.prerelease, false);
    assert.deepEqual(
      published.assetsAtPublication.map(({ name }) => name).sort(),
      [
        ...nativeFiles,
        "SHA256SUMS",
        "BySpace-1.2.3-container.txt",
        "BySpace-1.2.3-container.txt.sha256",
      ].sort(),
    );
    const result = fixture.run();
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(fixture.read(), published);
    const plan = fixture.step({ name: "Check whether the image may be pushed" });
    assert.equal(plan.status, 0, plan.stderr);
    assert.equal(fixture.output(), "push=false\n");
    fixture.save({ ...published, registry: "drifted" });
    assert.notEqual(fixture.run().status, 0);
    assert.equal(fixture.read().publications, 1);
  },
);

test("an incomplete existing public release stops for explicit recovery", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  const state = fixture.read();
  state.release = {
    id: 1,
    tag_name: "v1.2.3",
    target_commitish: "main",
    draft: false,
    prerelease: false,
    published_at: "2026-12-29T00:00:00Z",
    assets: [{ id: 21, name: "release-extras.txt", size: 1, state: "uploaded" }],
  };
  fixture.save(state);
  const result = fixture.run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /Public release v1.2.3 has missing or different assets/);
  assert.deepEqual(fixture.read().release, state.release);
});

test("a draft bound to a different commit cannot be reused", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), interruptOn: nativeFiles[1] });
  assert.notEqual(fixture.run().status, 0);
  const state = fixture.read();
  state.release.target_commitish = "b".repeat(40);
  delete state.interruptOn;
  fixture.save(state);
  const result = fixture.run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /does not match v1.2.3/);
  assert.deepEqual(fixture.read(), state);
});

test("the staged digest must match even when the upload reports success", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), corruptOn: "SHA256SUMS" });
  const result = fixture.run();
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /does not have the verified asset set/);
  assert.equal(fixture.read().publications, 0);
  assert.equal(fixture.read().release.draft, true);
});

test("an incomplete paginated asset read cannot authorize publication", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), failFinalAssetPage: true });
  assert.notEqual(fixture.run().status, 0);
  assert.equal(fixture.read().publications, 0);
  assert.equal(fixture.read().release.draft, true);
});

test("a missing staged file stops before creating a draft", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.removeFile(nativeFiles[0]);
  assert.notEqual(fixture.run().status, 0);
  assert.equal(fixture.read().release, undefined);
});

test("a failed release lookup cannot be mistaken for an absent release", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), listUnavailable: true });
  assert.notEqual(fixture.run().status, 0);
  assert.equal(fixture.read().release, undefined);
});

const manifest = JSON.stringify({
  annotations: { "org.opencontainers.image.revision": "a".repeat(40) },
  manifests: ["amd64", "arm64"].map((architecture) => ({
    platform: { os: "linux", architecture },
  })),
});
const digest = "sha256:" + hash(manifest);

test("coordinated release verification requires successful Docker and publication jobs", async () => {
  const workflows = releaseWorkflows(release);
  const coordinated = runs.filter((run) => run.id !== "docker");
  assert.deepEqual(selectRuns({ runs: coordinated, tag, sha, workflows }).missing, []);
  assert.deepEqual(
    selectRuns({ runs: coordinated, tag, sha, workflows: releaseWorkflows("jobs:\n  publish:") })
      .missing,
    ["docker.yml"],
  );
  const jobs = ["docker", "publish"].map((name) => ({ name, conclusion: "success" }));
  const api = (path) => {
    if (path.startsWith("actions/runs?"))
      return { workflow_runs: coordinated, total_count: coordinated.length };
    if (path.startsWith("actions/runs/release/")) return { jobs, total_count: jobs.length };
    if (path.startsWith("actions/runs/ci/"))
      return { jobs: [{ name: "lint", conclusion: "success" }], total_count: 1 };
    const steps = [
      "Deploy the release channel",
      "Verify the deployed relay preserves frame order",
      "Pair a fresh browser through the deployed relay",
    ].map((name) => ({ name, conclusion: "success" }));
    return { jobs: [{ name: "deploy", conclusion: "success", steps }], total_count: 1 };
  };
  await actions({ legacy: true, api, tag, sha, expectedJobs: ["lint"], workflows });
  for (const job of jobs) {
    job.conclusion = "skipped";
    await assert.rejects(
      actions({ legacy: true, api, tag, sha, expectedJobs: ["lint"], workflows }),
      /Missing successful/,
    );
    job.conclusion = "success";
  }
});

const smoke = "Verify multi-arch manifest and container smoke";

for (const [releaseTag, order, latest] of [
  ["v1.2.3", ["docker", "native"], true],
  ["v1.2.3-beta.1", ["native", "docker"], false],
]) {
  test(`${order.join(" then ")} publishes one complete ${releaseTag} release`, linuxOnly, (t) => {
    const fixture = stageRelease({ t, releaseTag });
    const resolved = fixture.step({ name: "Resolve publish tags" });
    assert.equal(resolved.status, 0, resolved.stderr);
    const image = "ghcr.io/bytetrue/byspace:" + releaseTag.slice(1);
    const expectedTags = latest ? [image, "ghcr.io/bytetrue/byspace:latest"] : [image];
    assert.deepEqual(fixture.tags().split("TAGS<<EOF\n")[1].trim().split("\n"), [
      ...expectedTags,
      "EOF",
    ]);
    for (const producer of order) {
      const producers = {
        docker: () => fixture.step({ name: smoke }),
        native: fixture.checkDownloads,
      };
      const result = producers[producer]();
      assert.equal(result.status, 0, result.stderr);
      assert.equal(fixture.read().release, undefined);
    }
    assert.equal(fixture.output(), "digest=" + digest + "\n");
    const result = fixture.run({ IMAGE_DIGEST: fixture.output().trim().slice(7) });
    assert.equal(result.status, 0, result.stderr);
    const state = fixture.read();
    assert.equal(state.publications, 1);
    assert.equal(state.assetsAtPublication.length, 9);
    const descriptor = "BySpace-" + releaseTag.slice(1) + "-container.txt";
    const contents = `image=${image}\ndigest=${digest}\nplatforms=linux/amd64,linux/arm64\nsource=${"a".repeat(40)}\n`;
    const byName = new Map(state.assetsAtPublication.map((asset) => [asset.name, asset.digest]));
    assert.equal(byName.get(descriptor), "sha256:" + hash(contents));
    assert.equal(
      byName.get(descriptor + ".sha256"),
      "sha256:" + hash(hash(contents) + "  " + descriptor + "\n"),
    );
  });
}

test("registry drift, wrong source and incomplete platforms fail closed", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  const dispatch = {
    GITHUB_EVENT_NAME: "workflow_dispatch",
    PUSH_IMAGE: "false",
    BUILT_DIGEST: "",
  };
  const plan = "Check whether the image may be pushed";
  assert.equal(fixture.step({ name: plan }).status, 0);
  assert.equal(fixture.step({ name: plan, overrides: dispatch }).status, 0);
  assert.equal(fixture.output(), "push=true\npush=false\n");
  const retry = fixture.step({ name: smoke, overrides: dispatch });
  assert.equal(retry.status, 0, retry.stderr);
  assert.notEqual(fixture.step({ name: smoke, overrides: { BUILT_DIGEST: "" } }).status, 0);
  assert.notEqual(
    fixture.step({ name: smoke, overrides: { ...dispatch, SHA: "b".repeat(40) } }).status,
    0,
  );
  const index = JSON.parse(manifest);
  index.manifests.pop();
  fixture.save({ ...fixture.read(), registry: JSON.stringify(index) });
  assert.notEqual(fixture.step({ name: smoke, overrides: dispatch }).status, 0);
  assert.notEqual(fixture.run().status, 0);
  assert.equal(fixture.read().publications, 0);
  assert.equal(fixture.read().release.draft, true);
});

test("a failed container checksum upload resumes privately", linuxOnly, (t) => {
  const fixture = stageRelease({ t });
  fixture.save({ ...fixture.read(), interruptOn: "BySpace-1.2.3-container.txt.sha256" });
  assert.notEqual(fixture.run().status, 0);
  const state = fixture.read();
  assert.equal(state.publications, 0);
  assert.equal(state.release.draft, true);
  delete state.interruptOn;
  fixture.save(state);
  const retry = fixture.run();
  assert.equal(retry.status, 0, retry.stderr);
  assert.equal(fixture.read().publications, 1);
  assert.equal(fixture.read().assetsAtPublication.length, 9);
});

test("hash all six downloaded files and bind the container to the release commit", async () => {
  const names = nativeFiles;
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
  for (const name of [...names, "SHA256SUMS", descriptor, descriptor + ".sha256"]) {
    await assert.rejects(
      verifyAssets(
        info,
        sha,
        assets.filter((asset) => asset.name !== name),
        read,
      ),
      /Missing or invalid asset/,
    );
  }
  const malformed = { name: names[0], size: 0, state: "starter" };
  await assert.rejects(
    verifyAssets(info, sha, [...assets, malformed], read),
    /Missing or invalid asset/,
  );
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

test("only manual and merge queue runs select full CI, even on workspace changes", () => {
  const changes = ci.split("  changes:\n")[1].split("\n  format:\n")[0];
  const full =
    "${{ github.event_name == 'merge_group' || github.event_name == 'workflow_dispatch' }}";
  assert.equal(
    changes.match(/^      full: (.+)$/m)[1],
    "${{ steps.full_mode.outcome == 'success' }}",
  );
  assert.equal(
    changes.match(/^      all_paths: (.+)$/m)[1],
    "${{ steps.full_mode.outcome != 'skipped' || steps.filter.outcome != 'success' || steps.filter.outputs.workspace != 'false' }}",
  );
  assert.doesNotMatch(changes, /continue-on-error/);
  assert.deepEqual(changes.match(/^      - name: CI evidence .+$/gm), [
    "      - name: CI evidence v1 full",
    "      - name: CI evidence v1 daily",
  ]);
  assert.ok(
    changes.includes(`- name: CI evidence v1 full\n        id: full_mode\n        if: ${full}\n`),
  );
  assert.ok(
    changes.includes(
      "- name: CI evidence v1 daily\n        if: ${{ steps.full_mode.outcome == 'skipped' }}\n",
    ),
  );
});

test("Windows-first daily runs keep shared checks and defer only the Linux and Mac jobs", () => {
  const routes = {
    format: ["format"],
    lint: ["quality", "go"],
    typecheck: ["quality"],
    "go-tests-windows": ["go"],
    "app-tests": ["app"],
    "build-e2e": ["browser"],
    playwright: ["browser"],
  };
  function condition(job) {
    const block = ci.split(`\n  ${job}:\n`)[1].split(/\n  [\w-]+:\n/)[0];
    return block.match(/^    if: (.+)$/m)[1];
  }
  for (const job of ["go-tests", "go-tests-linux-server", "go-tests-race", "go-tests-macos"]) {
    assert.equal(
      condition(job),
      "${{ !cancelled() && needs.changes.outputs.full == 'true' }}",
      job,
    );
  }
  for (const [job, paths] of Object.entries(routes)) {
    const gates = ["all_paths", ...paths].map((path) => `needs.changes.outputs.${path} != 'false'`);
    assert.equal(condition(job), "${{ !cancelled() && (" + gates.join(" || ") + ") }}", job);
    for (const path of paths) {
      assert.ok(ci.includes(`      ${path}: \${{ steps.filter.outputs.${path} != 'false' }}`));
    }
  }
  const lint = ci.split("\n  lint:\n")[1].split("\n  typecheck:\n")[0];
  const goGate =
    "if: needs.changes.outputs.all_paths != 'false' || needs.changes.outputs.go != 'false'";
  assert.ok(
    lint.includes(
      `${goGate}\n        run: GOOS=js GOARCH=wasm go build -o /dev/null ./workers/relay/`,
    ),
  );
  assert.ok(
    lint.includes(
      `${goGate}\n        run: |\n          npm run build:daemon-web-ui\n          go test ./internal/cli -run TestTheDaemonServesTheInterfaceItEmbeds -count=1`,
    ),
  );
});

test("publication requires marked main evidence and a stable run attempt", async () => {
  const main = {
    ...runs[0],
    id: 42,
    repository: { full_name: "ByteTrue/byspace" },
    run_attempt: 1,
    run_started_at: start,
  };
  const dispatch = { ...main, event: "workflow_dispatch", id: 43 };
  const selected = [main, ...runs.slice(1)];
  const names = releaseJobNames(ci);
  const jobs = names.map((name, i) => ({
    name,
    id: 100 + i,
    run_attempt: 1,
    run_id: 42,
    head_sha: sha,
    status: "completed",
    conclusion: "success",
    runner_id: 7,
    runner_name: "fixture",
    created_at: start,
    started_at: start,
    completed_at: finish,
    steps: [{ name: "Run tests", status: "completed", conclusion: "success" }],
  }));
  nativeExecution(jobs);
  const full = structuredClone(jobs);
  for (const job of full) {
    job.run_id = 43;
    job.id += 100;
  }
  const api = (path) => {
    if (path === `contents/.github/workflows/ci.yml?ref=${sha}`) return armWorkflow;
    if (path.startsWith("actions/runs?"))
      return { workflow_runs: selected, total_count: selected.length };
    if (path === "actions/runs/42") return main;
    if (path === "actions/runs/43") return dispatch;
    if (path.startsWith("actions/runs/43/attempts/1/jobs?"))
      return { jobs: full, total_count: full.length };
    if (path.startsWith("actions/runs/42/attempts/1/jobs?"))
      return { jobs, total_count: jobs.length };
    const steps = [
      "Deploy the release channel",
      "Verify the deployed relay preserves frame order",
      "Pair a fresh browser through the deployed relay",
    ].map((name) => ({ name, conclusion: "success" }));
    return { jobs: [{ name: "deploy", conclusion: "success", steps }], total_count: 1 };
  };
  await assert.rejects(actions({ api, tag, sha }), /CI evidence/);
  full[0].steps.push(
    { name: "CI evidence v1 full", status: "completed", conclusion: "success" },
    { name: "CI evidence v1 daily", status: "completed", conclusion: "skipped" },
  );
  jobs[0].steps.push(
    { name: "CI evidence v1 full", status: "completed", conclusion: "skipped" },
    { name: "CI evidence v1 daily", status: "completed", conclusion: "success" },
  );
  await assert.rejects(actions({ api, tag, sha }), /No successful main CI/);
  selected.push(dispatch);
  await actions({ api, tag, sha });
  function intel(path) {
    if (path.startsWith("contents/"))
      return { ...armWorkflow, sha: "52e30a0016bc148838183afe15a24fc9ae597fa5" };
    return api(path);
  }
  await assert.rejects(actions({ api: intel, tag, sha }), {
    sha,
    reason: "Unreviewed CI workflow",
  });
  const changed = (path) => (path === "actions/runs/42" ? { ...main, run_attempt: 2 } : api(path));
  await assert.rejects(actions({ api: changed, tag, sha }), /CI evidence/);
});
