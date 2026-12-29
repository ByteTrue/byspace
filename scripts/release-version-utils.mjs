import { isDeepStrictEqual } from "node:util";

const versionPattern =
  /^(?<major>\d+)\.(?<minor>\d+)\.(?<patch>\d+)(?:-(?<prerelease>[0-9A-Za-z.-]+))?$/;
const sourceTagPattern =
  /^(?:desktop(?:-(?:windows|linux|macos))?-)?v(?<version>\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)$/;

function assertInteger(value, label) {
  if (!Number.isInteger(value) || value < 0) {
    throw new Error(`Invalid ${label}: ${value}`);
  }
}

export function parseReleaseVersion(version) {
  const trimmed = version.trim();
  const match = trimmed.match(versionPattern);
  if (!match?.groups) {
    throw new Error(
      `Unsupported release version "${version}". Expected semver like 0.1.41 or 0.1.41-beta.1.`,
    );
  }

  const major = Number.parseInt(match.groups.major, 10);
  const minor = Number.parseInt(match.groups.minor, 10);
  const patch = Number.parseInt(match.groups.patch, 10);
  const prerelease = match.groups.prerelease ?? null;
  const betaMatch = prerelease?.match(/^beta\.(?<beta>\d+)$/) ?? null;
  const betaNumber = betaMatch?.groups?.beta ? Number.parseInt(betaMatch.groups.beta, 10) : null;

  if (prerelease !== null && betaNumber === null) {
    throw new Error(
      `Unsupported release version "${version}". Expected beta prerelease versions like 0.1.41-beta.1.`,
    );
  }

  assertInteger(major, "major version");
  assertInteger(minor, "minor version");
  assertInteger(patch, "patch version");
  if (betaNumber !== null) {
    assertInteger(betaNumber, "beta number");
  }

  return {
    version: trimmed,
    major,
    minor,
    patch,
    prerelease,
    baseVersion: `${major}.${minor}.${patch}`,
    isPrerelease: prerelease !== null,
    isBeta: betaNumber !== null,
    betaNumber,
  };
}

export function formatReleaseVersion({ major, minor, patch, prerelease = null }) {
  assertInteger(major, "major version");
  assertInteger(minor, "minor version");
  assertInteger(patch, "patch version");
  return prerelease ? `${major}.${minor}.${patch}-${prerelease}` : `${major}.${minor}.${patch}`;
}

export function normalizeReleaseTag(rawTag) {
  const trimmed = rawTag.trim().replace(/^refs\/tags\//, "");
  const match = trimmed.match(sourceTagPattern);
  if (!match?.groups?.version) {
    throw new Error(
      `Unsupported release tag "${rawTag}". Expected vX.Y.Z, vX.Y.Z-beta.N, or desktop-v...`,
    );
  }
  return `v${match.groups.version}`;
}

export function getReleaseInfoFromSourceTag(sourceTag) {
  const releaseTag = normalizeReleaseTag(sourceTag);
  const parsed = parseReleaseVersion(releaseTag.slice(1));
  return {
    sourceTag,
    releaseTag,
    version: parsed.version,
    baseVersion: parsed.baseVersion,
    prerelease: parsed.prerelease,
    isPrerelease: parsed.isPrerelease,
    isBeta: parsed.isBeta,
    betaNumber: parsed.betaNumber,
    releaseType: parsed.isPrerelease ? "prerelease" : "release",
    releaseChannel: parsed.isBeta ? "beta" : "latest",
    isSmokeTag: sourceTag.includes("gha-smoke"),
  };
}

export function computeNextReleaseVersion(currentVersion, mode) {
  const parsed = parseReleaseVersion(currentVersion);

  if (mode === "patch" || mode === "minor" || mode === "major") {
    if (parsed.isPrerelease) {
      throw new Error(
        `Cannot cut a stable ${mode} release from prerelease version ${currentVersion}. Promote it first.`,
      );
    }
    if (mode === "patch") {
      return formatReleaseVersion({
        major: parsed.major,
        minor: parsed.minor,
        patch: parsed.patch + 1,
      });
    }
    if (mode === "minor") {
      return formatReleaseVersion({
        major: parsed.major,
        minor: parsed.minor + 1,
        patch: 0,
      });
    }
    return formatReleaseVersion({
      major: parsed.major + 1,
      minor: 0,
      patch: 0,
    });
  }

  if (mode === "beta-patch" || mode === "beta-minor" || mode === "beta-major") {
    if (parsed.isPrerelease) {
      throw new Error(
        `Cannot start a new beta line from prerelease version ${currentVersion}. Use beta-next or promote.`,
      );
    }
    if (mode === "beta-patch") {
      return formatReleaseVersion({
        major: parsed.major,
        minor: parsed.minor,
        patch: parsed.patch + 1,
        prerelease: "beta.1",
      });
    }
    if (mode === "beta-minor") {
      return formatReleaseVersion({
        major: parsed.major,
        minor: parsed.minor + 1,
        patch: 0,
        prerelease: "beta.1",
      });
    }
    return formatReleaseVersion({
      major: parsed.major + 1,
      minor: 0,
      patch: 0,
      prerelease: "beta.1",
    });
  }

  if (mode === "beta-next") {
    if (!parsed.isBeta || parsed.betaNumber === null) {
      throw new Error(
        `Cannot advance beta number from ${currentVersion}. Expected a version like 0.1.41-beta.1.`,
      );
    }
    return formatReleaseVersion({
      major: parsed.major,
      minor: parsed.minor,
      patch: parsed.patch,
      prerelease: `beta.${parsed.betaNumber + 1}`,
    });
  }

  if (mode === "promote") {
    if (!parsed.isBeta) {
      throw new Error(
        `Cannot promote ${currentVersion}. Expected a beta version like 0.1.41-beta.1.`,
      );
    }
    return parsed.baseVersion;
  }

  throw new Error(`Unsupported release mode "${mode}".`);
}

/**
 * Classify the CI state of a commit as seen through `gh run list`.
 *
 * A push does not create a run instantly, so the first poll after `git push` sees no run at all.
 * Treating that as "not green" is what forced a release into two steps; treating it as "wait" is
 * what makes one command possible. A concluded non-success is terminal — retrying the wait would
 * only burn time on a commit that cannot pass.
 *
 * @param {{status?: string, conclusion?: string} | null | undefined} state
 * @returns {"green" | "pending" | "failed"}
 */
export function classifyCiState(state) {
  const status = (state?.status ?? "").trim();
  const conclusion = (state?.conclusion ?? "").trim();
  if (status === "completed") {
    return conclusion === "success" ? "green" : "failed";
  }
  if (
    status === "queued" ||
    status === "in_progress" ||
    status === "requested" ||
    status === "waiting" ||
    status === "pending"
  ) {
    return "pending";
  }
  // No run yet: the push happened seconds ago and Actions has not created it.
  return "pending";
}

// The jobs a release tag must actually have run. A path-filtered run reports success with these
// skipped, and that success tagged v0.25.0 on code no end-to-end suite had ever executed.
// Keep each matrix entry distinct: a green shard cannot vouch for a missing sibling.
const linuxShards = [
  ...[1, 2].map((shard) => `go-tests (linux-server-${shard})`),
  "go-tests (race)",
  ...[1, 2, 3].map((shard) => `go-tests (race-server-${shard})`),
];
const windowsShards = [1, 2, 3, 4, "rest"].map((shard) => `go-tests (windows-latest, ${shard})`);
const browserShards = Array.from({ length: 16 }, (_, i) => `playwright (shard ${i + 1}/16)`);
const requiredJobs = [
  "changes",
  "format",
  "lint",
  "typecheck",
  "go-tests",
  ...linuxShards,
  "go-tests (macOS)",
  ...windowsShards,
  "build-e2e",
  "app-tests",
  ...browserShards,
];

export function verifyReleaseJobs(conclusions) {
  const missing = [];
  const failed = [];
  for (const job of requiredJobs) {
    const results = conclusions.get(job);
    if (!results) missing.push(job);
    else if (results.length !== 1 || results[0] !== "success") failed.push(job);
  }
  return { missing, failed };
}

function positiveInteger(value) {
  return Number.isSafeInteger(value) && value > 0;
}

function successful(record) {
  return record?.status === "completed" && record.conclusion === "success";
}

// GitHub skips a matrix before expansion. Its one literal record accounts
// for the entire matrix on a daily route, never for a successful execution.
const linuxTemplates = [
  "go-tests (linux-server-${{ matrix.shard }})",
  "go-tests (${{ matrix.shard }})",
];
const windowsTemplate = "go-tests (windows-latest, ${{ matrix.shard }})";
const browserTemplate = "playwright (shard ${{ matrix.shard }}/${{ strategy.job-total }})";

const dailyRoutes = [
  { templates: linuxTemplates, peers: ["go-tests", "go-tests (macOS)"], members: linuxShards },
  { templates: [windowsTemplate], peers: [], members: windowsShards },
  { templates: [browserTemplate], peers: ["build-e2e"], members: browserShards },
];

function dailyInventory(jobs, remaining) {
  for (const { templates, peers, members } of dailyRoutes) {
    const collapsed = jobs.some((job) => templates.includes(job?.name));
    const matrix = collapsed ? templates : members;
    const names = [...peers, ...matrix];
    const route = jobs.filter((job) => names.includes(job?.name));
    const skipped = route.filter((job) => job.conclusion === "skipped");
    // One job-level condition covers the entire matrix, including any peers.
    const mustSkip = collapsed || skipped.length > 0;
    const partialSkip = mustSkip && skipped.length !== names.length;
    if (partialSkip) return false;
    if (!collapsed) continue;
    for (const name of members) {
      if (!remaining.delete(name)) return false;
    }
    for (const template of templates) remaining.add(template);
  }
  return true;
}

function completeAttempt({ run, jobs, expectedJobs, mode }) {
  if (!Array.isArray(jobs)) return false;
  const remaining = new Set(expectedJobs);
  const invalidInventory = !remaining.has("changes") || remaining.size !== expectedJobs.length;
  if (invalidInventory) return false;
  const invalidRoute = mode === "daily" && !dailyInventory(jobs, remaining);
  if (invalidRoute) return false;
  const ids = new Set();
  for (const job of jobs) {
    if (job?.status !== "completed") return false;
    if (!remaining.delete(job.name)) return false;
    const uniqueId = positiveInteger(job.id) && !ids.has(job.id);
    if (!uniqueId) return false;
    const sameAttempt = job.run_id === run.id && job.run_attempt === run.run_attempt;
    if (!sameAttempt) return false;
    if (job.head_sha !== run.head_sha) return false;
    ids.add(job.id);
  }
  return remaining.size === 0;
}

function recordedMode(changes, event) {
  if (!Array.isArray(changes.steps)) return "indeterminate";
  if (changes.steps.some((step) => typeof step?.name !== "string")) return "indeterminate";
  const markers = changes.steps.filter((step) => step.name.startsWith("CI evidence "));
  if (markers.length !== 2) return "indeterminate";
  const full = markers.find((step) => step.name === "CI evidence v1 full");
  const daily = markers.find((step) => step.name === "CI evidence v1 daily");
  const markersComplete = full?.status === "completed" && daily?.status === "completed";
  if (!markersComplete) return "indeterminate";
  const fullSelected = successful(full) && daily.conclusion === "skipped";
  if (fullSelected) return "full";
  const dailyPush = event === "push" && successful(daily) && full.conclusion === "skipped";
  if (dailyPush) return "daily";
  return "indeterminate";
}

// The health report sees job records without verifying execution lineage.
export function classifyReleaseEvidence({
  sha,
  run,
  jobs,
  expectedJobs = requiredJobs,
  routed = false,
}) {
  const validSha = typeof sha === "string" && /^[a-f0-9]{40}$/.test(sha);
  if (!validSha) return "indeterminate";
  const exactMain = run?.head_branch === "main" && run.head_sha === sha;
  if (!exactMain) return "indeterminate";
  if (!successful(run)) return "indeterminate";
  if (run.repository?.full_name !== "ByteTrue/byspace") return "indeterminate";
  if (run.path !== ".github/workflows/ci.yml") return "indeterminate";
  if (!["push", "workflow_dispatch"].includes(run.event)) return "indeterminate";
  const validAttempt = positiveInteger(run.id) && positiveInteger(run.run_attempt);
  if (!validAttempt) return "indeterminate";

  if (!Array.isArray(jobs)) return "indeterminate";
  const changes = jobs.find((job) => job?.name === "changes");
  if (!successful(changes)) return "indeterminate";
  const mode = recordedMode(changes, run.event);
  if (!completeAttempt({ run, jobs, expectedJobs, mode })) return "indeterminate";
  const allowSkipped = routed && mode === "daily";
  const accepted = jobs.every(
    (job) => successful(job) || (allowSkipped && job.conclusion === "skipped"),
  );
  if (!accepted) return "indeterminate";
  return mode;
}

function executed(job, run) {
  if (!positiveInteger(job.runner_id)) return false;
  const missingRunner = typeof job.runner_name !== "string" || !job.runner_name.trim();
  if (missingRunner) return false;
  const missingSteps = !Array.isArray(job.steps) || !job.steps.some(successful);
  if (missingSteps) return false;
  if (job.steps.some((step) => step?.status !== "completed")) return false;
  const created = Date.parse(job.created_at);
  const start = Date.parse(job.started_at);
  const end = Date.parse(job.completed_at);
  const ordered = Date.parse(run.created_at) <= created && created <= start && start <= end;
  return ordered && Date.parse(run.run_started_at) <= start && end <= Date.parse(run.updated_at);
}

// A failed-only rerun can mint new IDs for old executions. Follow each copy
// back to a completed execution, never to a different run with the same SHA.
function copiedSuccess({ job, previous, run }) {
  const invalidSource = !successful(previous) || previous.id === job.id;
  if (invalidSource) return false;
  const created = Date.parse(job.created_at);
  const copied = Date.parse(job.completed_at) < created && created <= Date.parse(run.updated_at);
  const invalidCopy = !copied || !(created >= Date.parse(run.run_started_at));
  if (invalidCopy) return false;
  const fields = ["runner_id", "runner_name", "started_at", "completed_at", "steps"];
  return fields.every((key) => isDeepStrictEqual(job[key], previous[key]));
}

function priorAttempt({ previous, current, expectedJobs, mode }) {
  const { run, jobs } = previous;
  const keys = ["id", "event", "path", "head_branch", "head_sha", "created_at"];
  if (!keys.every((key) => run[key] === current[key])) return false;
  if (run.repository?.full_name !== current.repository.full_name) return false;
  const notFailed = run.status !== "completed" || run.conclusion !== "failure";
  if (notFailed) return false;
  if (run.run_attempt !== current.run_attempt - 1) return false;
  if (!(Date.parse(run.updated_at) <= Date.parse(current.run_started_at))) return false;
  if (!completeAttempt({ run, jobs, expectedJobs, mode })) return false;
  if (!jobs.some((job) => job.conclusion === "failure")) return false;
  const changes = jobs.find((job) => job.name === "changes");
  return successful(changes) && recordedMode(changes, run.event) === mode;
}

// Positions in the pinned workflow include runner setup, checkout and setup-go.
// A fast architecture assertion can begin and finish within the same second.
const nativeSteps = new Map([
  [2, "Verify Apple Silicon runner"],
  [5, "Test native tray"],
  [6, "Test process identity and daemon handoff"],
  [7, "Test file observation"],
  [8, "Test checkout observation"],
]);

function nativeExecution(job) {
  if (!isDeepStrictEqual(job.labels, ["macos-15"])) return false;
  const missingSteps = !Array.isArray(job.steps) || job.steps.length < 8;
  if (missingSteps) return false;
  let end = Date.parse(job.started_at);
  const names = new Set();
  let last = 0;
  for (const [index, step] of job.steps.entries()) {
    const invalid = !successful(step) || names.has(step.name);
    if (invalid) return false;
    const numbered = positiveInteger(step.number) && step.number > last;
    if (!numbered) return false;
    last = step.number;
    names.add(step.name);
    const expected = nativeSteps.get(index + 1);
    const wrongName = expected && step.name !== expected;
    const wrongPosition = index < 8 && step.number !== index + 1;
    if (wrongName || wrongPosition) return false;
    const start = Date.parse(step.started_at);
    const finish = Date.parse(step.completed_at);
    const ordered = end <= start && start <= finish;
    if (!ordered) return false;
    end = finish;
  }
  return end <= Date.parse(job.completed_at);
}

function verifiedSnapshot({ run, jobs, previous, ids, mode }) {
  const created = Date.parse(run.created_at);
  const started = Date.parse(run.run_started_at);
  const ordered = created <= started && started <= Date.parse(run.updated_at);
  if (!ordered) return false;
  let fresh = false;
  for (const job of jobs) {
    if (ids.has(job.id)) return false;
    ids.add(job.id);
    const routedSkip = mode === "daily" && job.conclusion === "skipped";
    if (routedSkip) {
      const unassigned = job.runner_id === null && job.runner_name === null;
      const empty = Array.isArray(job.steps) && !job.steps.length;
      if (!unassigned || !empty) return false;
      continue;
    }
    if (!["success", "failure"].includes(job.conclusion)) return false;
    const mac = job.name === "go-tests (macOS)" && successful(job);
    if (mac && !nativeExecution(job)) return false;
    if (executed(job, run)) {
      fresh = true;
      continue;
    }
    if (!successful(job)) return false;
    if (!copiedSuccess({ job, previous: previous.get(job.name), run })) return false;
  }
  return fresh;
}

export function verifyExecutionHistory({
  sha,
  run,
  jobs,
  history = [],
  expectedJobs = requiredJobs,
}) {
  const inventory = new Set(expectedJobs);
  const reviewed = new Set(requiredJobs);
  if (!isDeepStrictEqual(inventory, reviewed)) return "indeterminate";
  const mode = classifyReleaseEvidence({ sha, run, jobs, expectedJobs, routed: true });
  if (mode === "indeterminate") return mode;
  // Only a manual dispatch can supply full proof under Windows-first routing.
  const unexpectedFull = mode === "full" && run.event !== "workflow_dispatch";
  if (unexpectedFull) return "indeterminate";
  const ids = new Set();
  let previous = new Map();
  for (const [index, attempt] of history.entries()) {
    if (attempt.run.run_attempt !== index + 1) return "indeterminate";
    const current = history[index + 1]?.run ?? run;
    if (!priorAttempt({ previous: attempt, current, expectedJobs, mode })) return "indeterminate";
    if (!verifiedSnapshot({ ...attempt, previous, ids, mode })) return "indeterminate";
    const entries = attempt.jobs.map((job) => [job.name, job]);
    previous = new Map(entries);
  }
  if (!verifiedSnapshot({ run, jobs, previous, ids, mode })) return "indeterminate";
  return mode;
}
