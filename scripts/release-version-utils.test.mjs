import assert from "node:assert/strict";
import test from "node:test";
import { collect, report } from "./ci-health.mjs";
import {
  classifyCiState,
  classifyReleaseEvidence,
  computeNextReleaseVersion,
  getReleaseInfoFromSourceTag,
  parseReleaseVersion,
  verifyReleaseJobs,
  releaseGateAction,
  reuseFullRun,
} from "./release-version-utils.mjs";

test("computes the next beta patch from a stable version", () => {
  assert.equal(computeNextReleaseVersion("0.1.59", "beta-patch"), "0.1.60-beta.1");
});

test("advances beta versions", () => {
  assert.equal(computeNextReleaseVersion("0.1.60-beta.1", "beta-next"), "0.1.60-beta.2");
});

test("promotes beta versions to stable", () => {
  assert.equal(computeNextReleaseVersion("0.1.60-beta.2", "promote"), "0.1.60");
});

test("parses beta release metadata", () => {
  assert.deepEqual(parseReleaseVersion("0.1.60-beta.1"), {
    version: "0.1.60-beta.1",
    major: 0,
    minor: 1,
    patch: 60,
    prerelease: "beta.1",
    baseVersion: "0.1.60",
    isPrerelease: true,
    isBeta: true,
    betaNumber: 1,
  });
});

test("emits beta release info from tags", () => {
  assert.deepEqual(getReleaseInfoFromSourceTag("v0.1.60-beta.1"), {
    sourceTag: "v0.1.60-beta.1",
    releaseTag: "v0.1.60-beta.1",
    version: "0.1.60-beta.1",
    baseVersion: "0.1.60",
    prerelease: "beta.1",
    isPrerelease: true,
    isBeta: true,
    betaNumber: 1,
    releaseType: "prerelease",
    releaseChannel: "beta",
    isSmokeTag: false,
  });
});

test("rejects non-beta prerelease versions", () => {
  assert.throws(() => parseReleaseVersion("0.1.60-canary.1"), /Expected beta prerelease versions/);
});

test("classifies a CI run that has not been created yet as pending", () => {
  // Right after a push, Actions has no run for the commit. Calling that "not green" is what made
  // a release take two steps and an extra turn at the Actions tab.
  assert.equal(classifyCiState(null), "pending");
  assert.equal(classifyCiState({}), "pending");
  assert.equal(classifyCiState({ status: "", conclusion: "" }), "pending");
});

test("classifies an in-flight CI run as pending", () => {
  assert.equal(classifyCiState({ status: "queued" }), "pending");
  assert.equal(classifyCiState({ status: "in_progress" }), "pending");
});

test("classifies a successful CI run as green", () => {
  assert.equal(classifyCiState({ status: "completed", conclusion: "success" }), "green");
});

test("classifies a concluded non-success as failed", () => {
  assert.equal(classifyCiState({ status: "completed", conclusion: "failure" }), "failed");
  assert.equal(classifyCiState({ status: "completed", conclusion: "cancelled" }), "failed");
  assert.equal(classifyCiState({ status: "completed", conclusion: "" }), "failed");
});

function fullRun() {
  const names = [
    "changes",
    "format",
    "lint",
    "typecheck",
    "go-tests",
    ...[1, 2].map((i) => "go-tests (linux-server-" + i + ")"),
    "go-tests (race)",
    ...[1, 2, 3].map((i) => "go-tests (race-server-" + i + ")"),
    "go-tests (macOS)",
    "build-e2e",
    "app-tests",
    ...[1, 2, 3, 4, "rest"].map((i) => "go-tests (windows-latest, " + i + ")"),
    ...Array.from({ length: 16 }, (_, i) => "playwright (shard " + (i + 1) + "/16)"),
  ];
  return new Map(names.map((n) => [n, ["success"]]));
}

test("verifyReleaseJobs rejects a missing job, skipped matrix entry or duplicated result", () => {
  const jobs = fullRun();
  jobs.delete("build-e2e");
  jobs.get("go-tests").push("success");
  jobs.set("app-tests", ["skipped"]);
  jobs.set("playwright (shard 4/16)", ["skipped"]);
  const { missing, failed } = verifyReleaseJobs(jobs);
  assert.deepEqual(missing, ["build-e2e"]);
  assert.deepEqual(failed.sort(), ["app-tests", "go-tests", "playwright (shard 4/16)"]);
});

test("every job and each numbered shard must be present before tagging or reusing a run", () => {
  const state = { id: "42", status: "completed", conclusion: "success" };
  const all = fullRun();
  assert.deepEqual(verifyReleaseJobs(all), { missing: [], failed: [] });
  for (const name of all.keys()) {
    const partial = fullRun();
    partial.delete(name);
    assert.deepEqual(verifyReleaseJobs(partial).missing, [name]);
    assert.equal(releaseGateAction(state, partial).action, "dispatch");
    assert.equal(reuseFullRun(state, partial), false);
  }
});

test("releaseGateAction waits for a run that has not appeared yet", () => {
  assert.equal(releaseGateAction(null, null).action, "wait");
  assert.equal(releaseGateAction({ status: "in_progress" }, null).action, "wait");
});

test("releaseGateAction fails a concluded push run that did not pass", () => {
  assert.equal(
    releaseGateAction({ status: "completed", conclusion: "failure" }, null).action,
    "fail",
  );
  assert.equal(
    releaseGateAction({ status: "completed", conclusion: "cancelled" }, null).action,
    "fail",
  );
});

test("releaseGateAction tags on a full green push run", () => {
  const green = fullRun();
  assert.deepEqual(releaseGateAction({ status: "completed", conclusion: "success" }, green), {
    action: "tag",
    detail: "",
  });
});

test("releaseGateAction dispatches when the push run skipped required suites", () => {
  // A version-only push reports success with go, app, browser and relay skipped; it is not
  // evidence that the tagged code passed any of them.
  const skipped = new Map([
    ["format", ["success"]],
    ["lint", ["success"]],
    ["typecheck", ["success"]],
    ["go-tests", ["skipped"]],
    ["app-tests", ["skipped"]],
    ["playwright", ["skipped"]],
  ]);
  const { action, detail } = releaseGateAction(
    { status: "completed", conclusion: "success" },
    skipped,
  );
  assert.equal(action, "dispatch");
  assert.match(detail, /go-tests/);
  assert.match(detail, /playwright/);
});

test("releaseGateAction dispatches when the job list is unavailable", () => {
  assert.equal(
    releaseGateAction({ status: "completed", conclusion: "success" }, null).action,
    "dispatch",
  );
});

test("reuse an active or fully verified dispatch, never a stale failed or partial one", () => {
  const active = { id: "27", status: "in_progress", conclusion: "" };
  assert.equal(reuseFullRun(active, null), true);
  assert.equal(reuseFullRun({ id: "", status: "", conclusion: "" }, null), false);
  assert.equal(
    reuseFullRun({ ...active, status: "completed", conclusion: "failure" }, null),
    false,
  );
  const green = { ...active, status: "completed", conclusion: "success" };
  const jobs = fullRun();
  assert.equal(reuseFullRun(green, jobs), true);
  jobs.set("playwright (shard 9/16)", ["skipped"]);
  assert.equal(reuseFullRun(green, jobs), false);
});

function evidence() {
  const sha = "a".repeat(40);
  const run = {
    id: 42,
    created_at: "2026-01-01T00:00:00Z",
    repository: { full_name: "ByteTrue/byspace" },
    head_sha: sha,
    head_branch: "main",
    event: "push",
    path: ".github/workflows/ci.yml",
    status: "completed",
    conclusion: "success",
    run_attempt: 1,
  };
  const jobs = Array.from(fullRun().keys(), (name, i) => ({
    id: i + 100,
    run_id: 42,
    head_sha: sha,
    run_attempt: 1,
    name,
    status: "completed",
    conclusion: "success",
    steps: [],
  }));
  jobs.find((job) => job.name === "changes").steps = [
    { name: "CI evidence v1 full", status: "completed", conclusion: "success" },
    { name: "CI evidence v1 daily", status: "completed", conclusion: "skipped" },
  ];
  return { sha, run, jobs };
}

test("shadow evidence distinguishes full and daily with identical green jobs", () => {
  const sample = evidence();
  assert.equal(sample.jobs.length, 35);
  assert.equal(classifyReleaseEvidence(sample), "full");
  const markers = sample.jobs.find((job) => job.name === "changes").steps;
  markers[0].conclusion = "skipped";
  markers[1].conclusion = "success";
  assert.equal(classifyReleaseEvidence(sample), "daily");
  assert.equal(releaseGateAction(sample.run, fullRun()).action, "tag");
});

test("shadow evidence requires one exact successful main run", () => {
  const sample = evidence();
  const dispatch = { ...sample.run, event: "workflow_dispatch" };
  assert.equal(classifyReleaseEvidence({ ...sample, run: dispatch }), "full");
  for (const change of [
    { head_sha: "b".repeat(40) },
    { head_branch: "next" },
    { repository: { full_name: "fork/byspace" } },
    { path: ".github/workflows/other.yml" },
    { event: "merge_group" },
    { event: "pull_request" },
    { event: "schedule" },
    { status: "in_progress" },
    { conclusion: "cancelled" },
    { id: 0 },
    { run_attempt: null },
  ]) {
    const run = { ...sample.run, ...change };
    assert.equal(
      classifyReleaseEvidence({ ...sample, run }),
      "indeterminate",
      JSON.stringify(change),
    );
  }
  assert.equal(classifyReleaseEvidence({ ...sample, sha: "c".repeat(40) }), "indeterminate");
});

test("shadow evidence rejects incomplete inventories and mixed run identities", () => {
  const sample = evidence();
  const { jobs } = sample;
  const shard = jobs.find((job) => job.name === "playwright (shard 4/16)");
  const rest = jobs.filter((job) => job !== shard);
  for (const partial of [null, [], rest, [...jobs, shard], [...rest, jobs[0]], [...rest, null]]) {
    assert.equal(classifyReleaseEvidence({ ...sample, jobs: partial }), "indeterminate");
  }
  for (const change of [
    { id: jobs[0].id },
    { name: "unexpected" },
    { head_sha: "b".repeat(40) },
    { run_id: 43 },
    { run_attempt: 2 },
    { run_attempt: undefined },
    { status: "queued" },
    { conclusion: "skipped" },
    { conclusion: "failure" },
  ]) {
    const partial = [...rest, { ...shard, ...change }];
    assert.equal(classifyReleaseEvidence({ ...sample, jobs: partial }), "indeterminate");
  }
  const retry = { ...sample.run, run_attempt: 2 };
  assert.equal(classifyReleaseEvidence({ ...sample, run: retry }), "indeterminate");
  for (const job of jobs) job.run_attempt = 2;
  assert.equal(classifyReleaseEvidence({ ...sample, run: retry }), "full");
});

test("shadow evidence accepts conditional skips but rejects ambiguous mode markers", () => {
  const sample = evidence();
  const shard = sample.jobs.find((job) => job.name === "playwright (shard 2/16)");
  shard.steps = [
    { name: "Run Playwright E2E tests", status: "completed", conclusion: "success" },
    { name: "Test relay deployment reconnect", status: "completed", conclusion: "skipped" },
  ];
  assert.equal(classifyReleaseEvidence(sample), "full");
  const changes = sample.jobs.find((job) => job.name === "changes");
  const [full, daily] = changes.steps;
  for (const steps of [
    [{ ...full, status: "in_progress" }, daily],
    undefined,
    [],
    [full],
    [daily],
    [full, full],
    [full, daily, full],
    [full, daily, { ...daily, name: "CI evidence v2 daily" }],
    [full, { ...daily, conclusion: "success" }],
    [{ ...full, conclusion: "skipped" }, daily],
    [full, daily, null],
  ]) {
    changes.steps = steps;
    assert.equal(classifyReleaseEvidence(sample), "indeterminate");
  }
});

test("CI health identifies marked complete runs offline and leaves old runs unclassified", async () => {
  const { run, jobs } = evidence();
  const reads = [];
  const data = await collect((path) => {
    reads.push(path);
    if (path.startsWith("workflows/")) return { workflow_runs: [run] };
    return { jobs, total_count: jobs.length };
  });
  assert.match(report(data), /CI evidence \(shadow\): full 1, daily 0/);
  const changes = jobs.find((job) => job.name === "changes");
  changes.steps[0].conclusion = "skipped";
  changes.steps[1].conclusion = "success";
  assert.match(report(data), /CI evidence \(shadow\): full 0, daily 1/);
  changes.steps = [];
  assert.doesNotMatch(report(data), /CI evidence/);
  assert.deepEqual(reads, [
    "workflows/ci.yml/runs?status=completed&per_page=30",
    "runs/42/jobs?filter=all&per_page=100&page=1",
  ]);
});
