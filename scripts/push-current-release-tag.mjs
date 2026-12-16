import { execFileSync } from "node:child_process";
import { readGh, jobConclusions, remoteTagCommit, retryRead } from "./release-reads.mjs";
import { readFileSync } from "node:fs";
import path from "node:path";
import { releaseGateAction, reuseFullRun, verifyReleaseJobs } from "./release-version-utils.mjs";
import { fileURLToPath } from "node:url";

const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function usageAndExit(code = 0) {
  process.stderr.write(`Usage: node scripts/push-current-release-tag.mjs [--branch main]\n`);
  process.exit(code);
}

function run(cmd, args) {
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

run("git", ["push", "origin", "HEAD:main"]);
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

const repository = process.env.GITHUB_REPOSITORY || "ByteTrue/byspace";
const waitMs = Number(process.env.RELEASE_CI_WAIT_MS ?? 45 * 60_000);
const pollMs = 20_000;
const noWait = !Number.isFinite(waitMs) || waitMs <= 0;

// A run routed by path filters is not evidence about the commit it reports on. A docs-only or
// version-only change goes green with go/app/browser/relay skipped, and that "success" was enough
// to tag v0.25.0 — which then shipped a pairing flow no suite had ever run.
async function ciJobs(runId) {
  const out = await readGh([
    "api",
    `repos/${repository}/actions/runs/${runId}/jobs`,
    "--paginate",
    "--slurp",
  ]);
  const jobs = JSON.parse(out).flatMap((page) => page.jobs);
  if (!jobs.length)
    throw new Error(`No jobs returned for CI ${runId}; refusing to infer skipped jobs.`);
  return jobConclusions(jobs);
}

async function ciRunState(commit, event) {
  const out = await readGh([
    "run",
    "list",
    "--repo",
    repository,
    "--workflow",
    "CI",
    "--branch",
    branchRef,
    "--commit",
    commit,
    "--event",
    event,
    "--limit",
    "1",
    "--json",
    "databaseId,status,conclusion",
  ]);
  const [first] = JSON.parse(out);
  return {
    id: String(first?.databaseId ?? ""),
    status: String(first?.status ?? ""),
    conclusion: String(first?.conclusion ?? ""),
  };
}

async function waitForCi(commit, event, label, previousId = "") {
  const deadline = Date.now() + waitMs;
  console.log(`Waiting for ${label} on ${commit.slice(0, 9)}`);
  let lastReported = "";
  let runState = { id: "", status: "", conclusion: "" };
  while (Date.now() < deadline) {
    runState = await ciRunState(commit, event);
    if (runState.id && runState.status && runState.status !== lastReported) {
      lastReported = runState.status;
      console.log(`  CI ${runState.status}`);
    }
    if (runState.id !== previousId && runState.conclusion) return runState;
    await new Promise((resolve) => setTimeout(resolve, pollMs));
  }
  if (!runState.id) {
    throw new Error(
      `${label} never appeared for ${commit} within ${Math.round(waitMs / 60_000)}m.`,
    );
  }
  throw new Error(`${label} on ${commit} did not finish within ${Math.round(waitMs / 60_000)}m.`);
}

const shortSha = headCommit.slice(0, 9);

async function ensureFullRun() {
  const current = await ciRunState(headCommit, "workflow_dispatch");
  const jobs = current.conclusion === "success" ? await ciJobs(current.id) : null;
  if (reuseFullRun(current, jobs)) {
    console.log(`  reusing CI dispatch ${current.id} on ${shortSha}`);
    return "";
  }
  await verifyMain();
  run("gh", ["workflow", "run", "CI", "--repo", repository, "--ref", branchRef]);
  return current.id;
}

if (noWait) {
  await ensureFullRun();
  throw new Error(
    `Full CI requested for ${headCommit}; rerun npm run release:push once that run is green.`,
  );
}

const pushRun = await waitForCi(headCommit, "push", "the push CI");
if (pushRun.conclusion !== "success") {
  throw new Error(
    `Push CI on ${headCommit} concluded ${pushRun.conclusion}; refusing to tag. Inspect the failed jobs before retrying release:push.`,
  );
}

const gate = releaseGateAction(pushRun, await ciJobs(pushRun.id));
if (gate.action === "fail" || gate.action === "wait") {
  throw new Error(`Push CI on ${headCommit} failed; refusing to tag.`);
}
if (gate.action === "dispatch") {
  console.log(`  push CI did not run the full set (${gate.detail}); checking for full CI`);
  const previousId = await ensureFullRun();
  const dispatched = await waitForCi(
    headCommit,
    "workflow_dispatch",
    "the dispatched full CI",
    previousId,
  );
  if (dispatched.conclusion !== "success") {
    throw new Error(
      `Full CI on ${headCommit} concluded ${dispatched.conclusion}; refusing to tag. Inspect the failed jobs before retrying release:push.`,
    );
  }
  const { missing, failed } = verifyReleaseJobs(await ciJobs(dispatched.id));
  if (missing.length > 0 || failed.length > 0) {
    const detail = [
      missing.length > 0 ? `did not run: ${missing.join(", ")}` : "",
      failed.length > 0 ? `did not pass: ${failed.join(", ")}` : "",
    ]
      .filter(Boolean)
      .join("; ");
    throw new Error(
      `Full CI on ${headCommit} went green without proving anything (${detail}); refusing to tag.`,
    );
  }
} else {
  console.log(`  full push CI green on ${shortSha}; reusing it for the tag`);
}
console.log(`  full CI green on ${shortSha}`);

await verifyMain();
if (!localTagCommit) run("git", ["tag", "-a", tag, headCommit, "-m", tag]);
if (remoteCommit) {
  console.log(`Tag ${tag} already exists on origin`);
} else {
  run("git", ["push", "origin", tag]);
}
console.log(`Release tag published after exact-SHA CI: ${tag} (${headCommit})`);
