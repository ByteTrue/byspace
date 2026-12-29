import { execFileSync } from "node:child_process";
import {
  readGh,
  list,
  mainCiRuns,
  confirmRuns,
  readEvidence,
  remoteTagCommit,
  retryRead,
} from "./release-reads.mjs";
import { readFileSync } from "node:fs";
import path from "node:path";

import { classifyCiState } from "./release-version-utils.mjs";
import { fileURLToPath } from "node:url";

const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function usageAndExit(code = 0) {
  process.stderr.write(`Usage: node scripts/push-current-release-tag.mjs [--branch main]\n`);
  process.exit(code);
}

function execute(cmd, args) {
  execFileSync(cmd, args, { cwd: rootDir, stdio: "inherit" });
}

function runQuiet(cmd, args) {
  return execFileSync(cmd, args, { cwd: rootDir, encoding: "utf8", timeout: 45000 }).trim();
}

function parseArgs(argv) {
  let branch = "";
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === "--branch") {
      branch = argv[index + 1] ?? "";
      index += 1;
    } else if (arg === "--help" || arg === "-h") {
      usageAndExit(0);
    } else {
      usageAndExit(1);
    }
  }
  return { branch };
}

const { branch } = parseArgs(process.argv.slice(2));
const version = JSON.parse(
  readFileSync(path.join(rootDir, "package.json"), "utf8"),
).version?.trim();
if (!version) throw new Error('Root package.json must contain a valid "version"');

const currentBranch = runQuiet("git", ["branch", "--show-current"]);
const branchRef = branch || currentBranch;
if (branchRef !== "main" || currentBranch !== "main") {
  throw new Error(
    `Release tags can only be pushed from main, not ${currentBranch === "main" ? branchRef : currentBranch || "detached HEAD"}.`,
  );
}
if (runQuiet("git", ["status", "--porcelain"])) {
  throw new Error("Release worktree must be clean before pushing main or a tag.");
}

const tag = `v${version}`;
const headCommit = runQuiet("git", ["rev-parse", "HEAD"]);
const localTagCommit = runQuiet("git", ["tag", "--list", tag])
  ? runQuiet("git", ["rev-parse", `refs/tags/${tag}^{commit}`])
  : "";
if (localTagCommit && localTagCommit !== headCommit) {
  throw new Error(`Local tag ${tag} points to ${localTagCommit}, but HEAD is ${headCommit}.`);
}

const tagRef = `refs/tags/${tag}`;
// Without --exit-code an absent tag is a successful empty listing. Never turn a
// failed transport or permission check into permission to create a tag.
const remoteCommit = remoteTagCommit(
  await retryRead("origin tag", () =>
    runQuiet("git", ["ls-remote", "origin", tagRef, tagRef + "^{}"]),
  ),
  tag,
);
if (remoteCommit && remoteCommit !== headCommit) {
  throw new Error(`Remote tag ${tag} points to ${remoteCommit}, but HEAD is ${headCommit}.`);
}

const repository = "ByteTrue/byspace";
const wrongRepository =
  process.env.GITHUB_REPOSITORY && process.env.GITHUB_REPOSITORY !== repository;
if (wrongRepository) throw new Error("Unexpected release repository");
execute("git", ["push", "origin", "HEAD:main"]);
async function verifyMain() {
  const remoteMainCommit = await retryRead(
    "origin/main",
    () =>
      runQuiet("git", ["ls-remote", "--exit-code", "--refs", "origin", "refs/heads/main"]).split(
        /\s+/,
      )[0],
  );
  if (remoteMainCommit !== headCommit || runQuiet("git", ["rev-parse", "HEAD"]) !== headCommit) {
    throw new Error(
      `Release commit changed: origin/main is ${remoteMainCommit}, expected ${headCommit}.`,
    );
  }
}
await verifyMain();

const shortSha = headCommit.slice(0, 9);
const waitMs = Number(process.env.RELEASE_CI_WAIT_MS ?? 45 * 60_000);
const pollMs = 20_000;
const noWait = !Number.isFinite(waitMs) || waitMs <= 0;

async function api(endpoint) {
  return JSON.parse(await readGh(["api", `repos/${repository}/${endpoint}`]));
}

async function snapshot() {
  const runs = await list(api, `actions/runs?head_sha=${headCommit}`, "workflow_runs");
  const ci = mainCiRuns(runs, headCommit);
  for (const run of ci) {
    if (classifyCiState(run) === "failed")
      throw new Error(`CI ${run.id} concluded ${run.conclusion}. Refusing to tag.`);
  }
  return ci;
}

function dispatches(runs) {
  return runs.filter((run) => run.event === "workflow_dispatch");
}

async function requestFull() {
  await verifyMain();
  execute("gh", ["workflow", "run", "CI", "--repo", repository, "--ref", branchRef]);
}

// Keep the successful push mandatory even if a full dispatch finishes first.
async function verifyCi() {
  let runs = await snapshot();
  if (noWait) {
    for (const run of runs) {
      if (run.status === "completed") await readEvidence({ api, run, sha: headCommit });
    }
    if (!dispatches(runs).length) await requestFull();
    throw new Error(
      `Full CI requested for ${headCommit}; rerun npm run release:push once that run is green.`,
    );
  }
  const deadline = Date.now() + waitMs;
  let requested = false;
  const seen = new Set();
  while (Date.now() < deadline) {
    const ids = new Set(runs.map((run) => run.id));
    const consistent = ids.size === runs.length && [...seen].every((id) => ids.has(id));
    if (!consistent) throw new Error("Inconsistent CI run listing");
    for (const id of ids) seen.add(id);
    const ready =
      runs.some((run) => run.event === "push") && runs.every((run) => run.status === "completed");
    if (ready) {
      const decisions = [];
      for (const run of runs) decisions.push(await readEvidence({ api, run, sha: headCommit }));
      if (decisions.some((result) => result.mode === "full")) {
        await confirmRuns({ api, sha: headCommit, runs });
        return;
      }
      if (!requested) {
        await requestFull();
        requested = true;
      }
    }
    await new Promise((resolve) => setTimeout(resolve, pollMs));
    runs = await snapshot();
  }
  throw new Error(`Timed out waiting for full CI on ${headCommit}`);
}
await verifyCi();
console.log(`  full CI green on ${shortSha}`);

await verifyMain();
if (!localTagCommit) execute("git", ["tag", "-a", tag, headCommit, "-m", tag]);
if (remoteCommit) {
  console.log(`Tag ${tag} already exists on origin`);
} else {
  execute("git", ["push", "origin", tag]);
}
console.log(`Release tag published after exact-SHA CI: ${tag} (${headCommit})`);
