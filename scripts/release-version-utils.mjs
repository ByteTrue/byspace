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
const requiredJobs = [
  "changes",
  "format",
  "lint",
  "typecheck",
  "go-tests",
  ...[1, 2].map((shard) => `go-tests (linux-server-${shard})`),
  "go-tests (race)",
  ...[1, 2, 3].map((shard) => `go-tests (race-server-${shard})`),
  "go-tests (macOS)",
  ...[1, 2, 3, 4, "rest"].map((shard) => `go-tests (windows-latest, ${shard})`),
  "build-e2e",
  "app-tests",
  ...Array.from({ length: 16 }, (_, i) => `playwright (shard ${i + 1}/16)`),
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

/**
 * Decide what the release tag may do with the pushed commit's CI run.
 *
 * A full green push run is evidence on its own, and waiting for it avoids dispatching a second
 * full run that the shared concurrency group would then serialize behind the first one. A green
 * run that skipped required jobs is not evidence, so the caller dispatches a full run instead.
 * A pending run means wait; a failed one is terminal.
 *
 * @param {{status?: string, conclusion?: string} | null | undefined} pushState
 * @param {Map<string, string[]> | null | undefined} conclusions exact job name -> conclusions
 * @returns {{action: "wait" | "fail" | "tag" | "dispatch", detail: string}}
 */
export function releaseGateAction(pushState, conclusions) {
  const state = classifyCiState(pushState);
  if (state === "pending") return { action: "wait", detail: "" };
  if (state === "failed") {
    return { action: "fail", detail: "the push CI run did not pass" };
  }
  const { missing, failed } = verifyReleaseJobs(conclusions ?? new Map());
  if (missing.length === 0 && failed.length === 0) return { action: "tag", detail: "" };
  return { action: "dispatch", detail: [...missing, ...failed].join(", ") };
}

// The caller restricts the lookup to CI dispatches on the same branch and SHA.
export function reuseFullRun(run, conclusions) {
  if (!run?.id) return false;
  const { action } = releaseGateAction(run, conclusions);
  return action === "wait" || action === "tag";
}

function positiveInteger(value) {
  return Number.isSafeInteger(value) && value > 0;
}

function successful(record) {
  return record?.status === "completed" && record.conclusion === "success";
}

function completeAttempt(run, jobs) {
  if (!Array.isArray(jobs)) return false;
  const remaining = new Set(requiredJobs);
  const ids = new Set();
  for (const job of jobs) {
    if (!successful(job)) return false;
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

// Shadow only. Existing tag and publication checks do not depend on these markers.
export function classifyReleaseEvidence({ sha, run, jobs }) {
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

  if (!completeAttempt(run, jobs)) return "indeterminate";
  const changes = jobs.find((job) => job.name === "changes");
  return recordedMode(changes, run.event);
}
