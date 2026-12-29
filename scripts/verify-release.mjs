import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { setTimeout as sleep } from "node:timers/promises";
import { parseArgs } from "node:util";
import { isMainModule } from "./is-main-module.mjs";
import { getReleaseInfoFromSourceTag, verifyReleaseJobs } from "./release-version-utils.mjs";
import {
  list,
  mainCiRuns,
  confirmRuns,
  readEvidence,
  jobConclusions,
  readGh,
  retryRead,
} from "./release-reads.mjs";
import { releaseNotesForTag } from "./sync-release-notes-from-changelog.mjs";

const repo = "ByteTrue/byspace";
const legacyWorkflows = ["release.yml", "docker.yml", "deploy-app.yml", "release-notes-sync.yml"];
const downloads = [
  "byspace-darwin-arm64.dmg",
  "byspace-darwin-arm64.zip",
  "byspace-linux-amd64",
  "byspace-linux-arm64",
  "byspace-windows-amd64.exe",
  "byspace-windows-arm64.exe",
];

function check(condition, message) {
  if (!condition) throw new Error(message);
}

function get(url, consume = (response) => response.text(), headers = {}) {
  return retryRead(url, async () => {
    const response = await fetch(url, {
      headers,
      signal: AbortSignal.timeout(consume === hashStream ? 300000 : 60000),
    });
    if (!response.ok) {
      await response.body?.cancel();
      throw new Error(`HTTP ${response.status} reading ${url}`);
    }
    return consume(response);
  });
}

async function hashStream(response) {
  const hash = createHash("sha256");
  for await (const chunk of response.body) hash.update(chunk);
  return hash.digest("hex");
}

function github(useGh) {
  return async (path) => {
    const endpoint = `repos/${repo}/${path}`;
    return JSON.parse(
      useGh ? await readGh(["api", endpoint]) : await get(`https://api.github.com/${endpoint}`),
    );
  };
}

async function verifyTag(api, tag, sha) {
  let { object } = await api(`git/ref/tags/${tag}`);
  if (object.type === "tag") ({ object } = await api(`git/tags/${object.sha}`));
  check(
    object.type === "commit" && object.sha === sha,
    `Remote ${tag} differs from local commit ${sha}`,
  );
}

export function releaseWorkflows(source) {
  if (!/^  docker:$/m.test(source)) return legacyWorkflows;
  return legacyWorkflows.filter((file) => file !== "docker.yml");
}

export function selectRuns({ runs, tag, sha, workflows = legacyWorkflows }) {
  const sameCommit = runs.filter((run) => run.head_sha === sha);
  const tagged = sameCommit.filter((run) => run.head_branch === tag && run.event === "push");
  const ci = mainCiRuns(runs, sha);
  const missing = workflows.filter(
    (file) => !tagged.some((run) => run.path === ".github/workflows/" + file),
  );
  if (!ci.some((run) => run.event === "push")) missing.push("main push CI");
  const selected = [...ci, ...tagged];
  for (const run of selected) {
    if (run.status === "completed")
      check(run.conclusion === "success", `${run.name} ${run.conclusion}: ${run.html_url}`);
    else missing.push(`${run.name} (${run.status})`);
  }
  return { selected, missing };
}

function seconds(start, end) {
  return (Date.parse(end) - Date.parse(start)) / 1000;
}

export function timings(run, jobs) {
  return {
    name: run.name,
    url: run.html_url,
    attempt: run.run_attempt,
    event: run.event,
    created: run.created_at,
    finished: run.updated_at,
    elapsedSeconds: seconds(run.created_at, run.updated_at),
    jobs: jobs
      .filter((job) => job.started_at && job.completed_at)
      .map((job) => ({
        name: job.name,
        conclusion: job.conclusion,
        startOffsetSeconds: seconds(run.created_at, job.started_at),
        durationSeconds: seconds(job.started_at, job.completed_at),
      }))
      .sort((a, b) => b.durationSeconds - a.durationSeconds),
  };
}

// Read the tagged workflow as data, never execute code from an older release.
// Support the inline shard axis used by this repository and fail closed on drift.
export function releaseJobNames(ci) {
  const jobs = ci
    .replaceAll("\r", "")
    .replace(/^ +#.*\n/gm, "")
    .split("\njobs:\n")[1]
    .split(/^  [\w-]+:\n/m)
    .slice(1);
  const results = new Set();
  for (const job of jobs) {
    const name = job.match(/^    name: (.+)$/m)?.[1];
    check(name, "Every CI job needs an explicit name");
    const matrix = job.match(/^      matrix:\n((?:        .*\n)+)/m)?.[1];
    const shards = job.match(/^        shard: \[(.+)\]$/m)?.[1].split(/,\s*/);
    if (job.includes("      matrix:")) {
      check(/^        shard: \[.+\]\n$/.test(matrix ?? ""), "Unsupported matrix for " + name);
      check(shards, "Expected an inline shard list for " + name);
    }
    for (const shard of shards ?? [null]) {
      const label = name
        .replace("${{ matrix.shard }}", String(shard))
        .replace("${{ strategy.job-total }}", String(shards?.length));
      check(!results.has(label), "Duplicate CI job: " + label);
      results.add(label);
    }
  }

  check(results.size > 0, "Empty release job inventory");
  return [...results];
}

async function workflowEvidence({ api, run, sha, expectedJobs, legacy }) {
  const onMain = run.head_branch === "main";
  const requireMarkers = onMain && !legacy;
  if (requireMarkers) return readEvidence({ api, run, sha, expectedJobs });
  const jobs = await list(api, `actions/runs/${run.id}/jobs`, "jobs");
  const noInventory = !onMain || !expectedJobs.length;
  if (noInventory) return { jobs };
  const results = jobConclusions(jobs);
  const complete = expectedJobs.every((name) => {
    const values = results.get(name);
    return values?.length === 1 && values[0] === "success";
  });
  if (complete) return { jobs, mode: "full" };
  return { jobs };
}

export async function actions({
  api,
  tag,
  sha,
  watch = false,
  report = {},
  legacy = false,
  expectedJobs = verifyReleaseJobs(new Map()).missing,
  workflows = legacyWorkflows,
}) {
  const deadline = Date.now() + 45 * 60000;
  let selected;
  while (true) {
    const runs = await list(api, `actions/runs?head_sha=${sha}`, "workflow_runs");
    const state = selectRuns({ runs, tag, sha, workflows });
    if (!state.missing.length) {
      selected = state.selected;
      break;
    }
    const message = `Waiting for ${state.missing.join(", ")}`;
    check(watch && Date.now() < deadline, message);
    console.error(message);
    await sleep(30000);
  }
  const runs = selected.map((run) => timings(run, []));
  const tagRuns = runs.filter((_, i) => selected[i].head_branch === tag);
  const span = (rows) =>
    (Math.max(...rows.map((r) => Date.parse(r.finished))) -
      Math.min(...rows.map((r) => Date.parse(r.created)))) /
    1000;
  Object.assign(report, {
    ciThroughPublishSeconds: span(runs),
    tagWorkflowsSeconds: span(tagRuns),
    runs,
  });
  let fullCI = false;
  const relaySteps = [];
  for (const [index, run] of selected.entries()) {
    const { jobs, mode } = await workflowEvidence({ api, run, sha, expectedJobs, legacy });
    check(jobs.length > 0, `Missing jobs: ${run.html_url}`);
    if (mode === "full") fullCI = true;
    if (run.path === ".github/workflows/release.yml" && !workflows.includes("docker.yml")) {
      for (const name of ["docker", "publish"]) {
        check(
          jobs.some((job) => job.name === name && job.conclusion === "success"),
          `Missing successful ${name} job: ${run.html_url}`,
        );
      }
    }
    if (run.path === ".github/workflows/deploy-app.yml") {
      const deploy = jobs.find((job) => job.name === "deploy" && job.conclusion === "success");
      for (const name of [
        "Deploy the release channel",
        "Verify the deployed relay preserves frame order",
        "Pair a fresh browser through the deployed relay",
      ]) {
        check(
          deploy?.steps.some((step) => step.name === name && step.conclusion === "success"),
          `No successful ${name} step: ${run.html_url}`,
        );
        relaySteps.push(name);
      }
    }
    runs[index] = timings(run, jobs);
  }
  check(fullCI, "No successful main CI covering all required jobs and shards");
  if (!legacy) await confirmRuns({ api, sha, runs: mainCiRuns(selected, sha) });
  report.relaySteps = relaySteps;
  return report;
}

export function verifyNotes(release, info, changelog) {
  const tag = info.releaseTag;
  check(
    release.tag_name === tag &&
      release.draft === false &&
      release.published_at &&
      release.prerelease === info.isBeta,
    `Wrong release or publication state for ${tag}`,
  );
  const expected = releaseNotesForTag(changelog, tag);
  check(
    expected && release.body?.replaceAll("\r\n", "\n").trim() === expected.trim(),
    "Release body differs from tagged changelog",
  );
}

function checksums(text, names) {
  const entries = new Map();
  for (const line of text.trim().split(/\r?\n/)) {
    const match = line.match(/^([a-f0-9]{64})  (.+)$/);
    check(
      match && names.includes(match[2]) && !entries.has(match[2]),
      "Invalid or duplicate checksum entry",
    );
    entries.set(match[2], match[1]);
  }
  check(entries.size === names.length, "Incomplete checksum manifest");
  return entries;
}

export async function verifyAssets(info, sha, assets, read = get) {
  const descriptor = `BySpace-${info.version}-container.txt`;
  const base = `https://github.com/${repo}/releases/download/${info.releaseTag}/`;
  for (const name of [...downloads, "SHA256SUMS", descriptor, descriptor + ".sha256"]) {
    const [asset, duplicate] = assets.filter((entry) => entry.name === name);
    const uploaded = asset?.state === "uploaded";
    const nonempty = Number.isSafeInteger(asset?.size) && asset.size > 0;
    check(uploaded && nonempty && !duplicate, `Missing or invalid asset ${name}`);
  }
  const sums = checksums(await read(base + "SHA256SUMS"), downloads);
  const expected = checksums(await read(base + descriptor + ".sha256"), [descriptor]).get(
    descriptor,
  );
  const body = await read(base + descriptor);
  check(
    createHash("sha256").update(body).digest("hex") === expected,
    "Container checksum mismatch",
  );
  const digest = body.match(/^digest=(sha256:[a-f0-9]{64})$/m)?.[1];
  check(
    digest &&
      body.trim() ===
        `image=ghcr.io/bytetrue/byspace:${info.version}\ndigest=${digest}\nplatforms=linux/amd64,linux/arm64\nsource=${sha}`,
    "Invalid container descriptor or source",
  );
  for (const [name, sum] of sums) {
    console.error(`Checking ${name}`);
    check((await read(base + name, hashStream)) === sum, `Checksum mismatch for ${name}`);
  }
  return { sha256: Object.fromEntries([...sums, [descriptor, expected]]), digest };
}

export async function verifyDocker(info, digest, read = get) {
  // Anonymous public pull only. Never consult local Docker credentials.
  const { token } = JSON.parse(
    await read("https://ghcr.io/token?service=ghcr.io&scope=repository:bytetrue/byspace:pull"),
  );
  check(token, "Anonymous GHCR pull unavailable");
  const images = {};
  for (const tag of [info.version, "latest"]) {
    const manifest = await read("https://ghcr.io/v2/bytetrue/byspace/manifests/" + tag, undefined, {
      Authorization: "Bearer " + token,
      Accept:
        "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json",
    });
    const actual = "sha256:" + createHash("sha256").update(manifest).digest("hex");
    check(
      (digest === actual) === (tag !== "latest" || !info.isBeta),
      `Unexpected Docker digest for ${tag}: ${actual}`,
    );
    const { manifests } = JSON.parse(manifest);
    for (const arch of ["amd64", "arm64"])
      check(
        manifests.some((m) => m.platform?.os === "linux" && m.platform.architecture === arch),
        `Missing linux/${arch} in ${tag}`,
      );
    images[tag] = actual;
  }
  return images;
}

export async function verifyWeb(info, read = get) {
  const origin = info.isBeta ? "https://app-beta.byspace.cc.cd" : "https://app.byspace.cc.cd";
  const html = await read(origin + "/");
  const asset = html.match(/<script [^>]*src="(\/assets\/index-[\w-]+\.js)"/)?.[1];
  check(asset && html.includes("<title>BySpace</title>"), `Invalid web app: ${origin}`);
  const bundle = await read(origin + asset);
  const version = bundle.match(/name:["'`]byspace["'`],version:["'`]([^"'`]+)["'`]/)?.[1];
  check(version === info.version, `Web version: ${version}, expected ${info.version}`);
  const { status } = JSON.parse(await read(origin + "/health"));
  check(status === "ok", `Unhealthy relay at ${origin}`);
  return { origin, asset, version, health: status };
}

async function main() {
  const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: {
      watch: { type: "boolean" },
      gh: { type: "boolean" },
      "timings-only": { type: "boolean" },
    },
  });
  check(
    positionals.length === 1,
    "Usage: node scripts/verify-release.mjs vX.Y.Z [--watch] [--gh] [--timings-only]",
  );
  const [tag] = positionals;
  const info = getReleaseInfoFromSourceTag(tag);
  check(info.releaseTag === tag, "Use the exact v-prefixed tag");
  const git = (...args) =>
    execFileSync("git", args, { encoding: "utf8", maxBuffer: 16 * 1024 * 1024 }).trim();
  const sha = git("rev-parse", `refs/tags/${tag}^{commit}`);
  const api = github(values.gh);
  await verifyTag(api, tag, sha);
  const report = { tag, sha, actions: {} };
  try {
    // Last main before the v1 markers in #500. Missing markers never opt a newer tag out.
    const boundary = "551984cefef005b67658face1a4f9c57ded6b9e3";
    const legacy = git("merge-base", sha, boundary) === sha;
    const expectedJobs = releaseJobNames(git("show", sha + ":.github/workflows/ci.yml"));
    const releaseWorkflow = git("show", sha + ":.github/workflows/release.yml");
    const workflows = releaseWorkflows(releaseWorkflow);
    await actions({
      api,
      tag,
      sha,
      watch: values.watch,
      report: report.actions,
      expectedJobs,
      legacy,
      workflows,
    });
    if (!values["timings-only"]) {
      const release = await api("releases/tags/" + tag);
      verifyNotes(release, info, git("show", sha + ":CHANGELOG.md"));
      report.release = { url: release.html_url, published: release.published_at, notes: "match" };
      report.assets = await verifyAssets(info, sha, release.assets);
      report.docker = await verifyDocker(info, report.assets.digest);
      report.web = await verifyWeb(info);
      await verifyTag(api, tag, sha);
      report.verified = true;
    }
  } catch (error) {
    report.error = error.message;
    throw error;
  } finally {
    console.log(JSON.stringify(report, null, 2));
  }
}

if (isMainModule(import.meta.url)) {
  try {
    await main();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
