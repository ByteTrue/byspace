// node scripts/ci-health.mjs — read-only, public Actions metadata only.
import { classifyReleaseEvidence } from "./release-version-utils.mjs";
import { readGh } from "./release-reads.mjs";
import { isMainModule } from "./is-main-module.mjs";

async function github(path) {
  if (process.argv.includes("--gh"))
    return JSON.parse(await readGh(["api", "repos/ByteTrue/byspace/actions/" + path]));
  const response = await fetch(`https://api.github.com/repos/ByteTrue/byspace/actions/${path}`, {
    signal: AbortSignal.timeout(30000),
  });
  if (!response.ok) {
    const reset = response.headers.get("x-ratelimit-reset");
    const hint =
      response.headers.get("x-ratelimit-remaining") === "0" && reset
        ? `; anonymous quota resets at ${new Date(Number(reset) * 1000).toISOString()}`
        : "";
    throw new Error(`GitHub Actions ${path}: HTTP ${response.status}${hint}`);
  }
  return response.json();
}

export async function collect(get = github) {
  const { workflow_runs: runs } = await get("workflows/ci.yml/runs?status=completed&per_page=30");
  const data = [];
  for (const run of runs) {
    // The runs endpoint replaces the original conclusion when someone retries.
    const first = run.run_attempt === 1 ? run : await get(`runs/${run.id}/attempts/1`);
    const jobs = [];
    for (let page = 1; ; page++) {
      const batch = await get(`runs/${run.id}/jobs?filter=all&per_page=100&page=${page}`);
      jobs.push(...batch.jobs);
      if (jobs.length >= batch.total_count) break;
      if (!batch.jobs.length) throw new Error(`Incomplete jobs for run ${run.id}`);
    }
    data.push({ first, latest: run, jobs });
  }
  return data;
}

function percentiles(values) {
  values.sort((a, b) => a - b);
  return [0.5, 0.95].map((p) => values[Math.ceil(values.length * p) - 1] / 1000).join(" | ");
}

function exceptionDetail(job, jobs) {
  if (["success", "skipped"].includes(job.conclusion)) return null;
  const step = job.steps?.find((s) => s.conclusion === "failure");
  const passedAttempts = jobs
    .filter(
      (other) => other.run_attempt > 1 && other.name === job.name && other.conclusion === "success",
    )
    .map((other) => other.run_attempt);
  let detail = `${job.name} [${job.conclusion ?? "unknown"}]`;
  if (step) detail += ": " + step.name;
  if (passedAttempts.length) detail += ` (passed attempt ${Math.min(...passedAttempts)})`;
  return detail;
}

function addWorkflowSample(samples, first, timed) {
  if (timed.length) {
    const start = Math.min(...timed.map((job) => Date.parse(job.started_at)));
    const end = Math.max(...timed.map((job) => Date.parse(job.completed_at)));
    const queue = start - Date.parse(first.created_at);
    if (queue >= 0) {
      if (!samples.has("Workflow")) samples.set("Workflow", []);
      samples.get("Workflow").push({ queue, execution: end - start });
    }
  }
}

export function report(data) {
  if (!data.length) throw new Error("No completed CI runs");
  const samples = new Map();
  const evidence = [];
  const outcomes = { attempted: 0, passed: 0, skipped: 0, cancelled: 0, other: 0 };
  const reruns = data.filter(({ latest }) => latest.run_attempt > 1);
  const recovered = reruns.filter(
    ({ first, latest }) => first.conclusion === "failure" && latest.conclusion === "success",
  );
  const count = (status) => data.filter(({ first }) => first.conclusion === status).length;
  const modes = { full: 0, daily: 0 };
  for (const { first, latest, jobs } of data) {
    const mode = classifyReleaseEvidence({ sha: latest.head_sha, run: latest, jobs });
    if (mode !== "indeterminate") modes[mode]++;
    const initial = jobs.filter((job) => job.run_attempt === 1);
    const failures = [];
    const timed = [];
    for (const job of initial) {
      const detail = exceptionDetail(job, jobs);
      if (detail) failures.push(detail);
      if (["skipped", "cancelled"].includes(job.conclusion)) {
        outcomes[job.conclusion]++;
        continue;
      }
      if (!["success", "failure", "timed_out"].includes(job.conclusion)) {
        outcomes.other++;
        continue;
      }
      outcomes.attempted++;
      if (job.conclusion === "success") outcomes.passed++;
      if (first.conclusion === "cancelled") continue;
      const queue = Date.parse(job.started_at) - Date.parse(job.created_at);
      const execution = Date.parse(job.completed_at) - Date.parse(job.started_at);
      if (!(queue >= 0 && execution >= 0)) continue;
      timed.push(job);
      for (const key of ["All jobs", job.name]) {
        if (!samples.has(key)) samples.set(key, []);
        samples.get(key).push({ queue, execution });
      }
    }
    addWorkflowSample(samples, first, timed);
    if (first.conclusion !== "success" || failures.length)
      evidence.push(
        `- [${first.id}](${first.html_url}/attempts/1) ${first.conclusion}: ${failures.join("; ") || "no failed job reported"}`,
      );
  }
  const shadow = [];
  if (modes.full + modes.daily > 0) {
    shadow.push(
      `CI evidence (shadow): full ${modes.full}, daily ${modes.daily}. Only marked main runs with every job green in one attempt.`,
      "",
    );
  }
  return [
    `# CI · ${data.length} completed runs · ${data.at(-1).first.created_at} – ${data[0].first.created_at}`,
    "",
    `First-attempt success: ${count("success")}/${data.length} (${((100 * count("success")) / data.length).toFixed(1)}%); failed: ${count("failure")}; cancelled: ${count("cancelled")}`,
    "",
    `Rerun workflows: ${reruns.length}; first failures later successful: ${recovered.length} (latest attempt). Causes unknown.`,
    "",
    ...shadow,
    `First-attempt jobs: ${outcomes.attempted} attempted, ${outcomes.passed} passed, ${outcomes.skipped} skipped, ${outcomes.cancelled} cancelled, ${outcomes.other} other. Attempted counts success, failure and timeout even without timings or in cancelled runs.`,
    "",
    "First-attempt jobs in seconds (nearest rank). Queue: job creation to start; execution: start to completion. Excludes cancelled runs, skipped/cancelled jobs and incomplete timings.",
    "",
    "Workflow: creation to first job start, then wall time to last included job completion (includes downstream waits).",
    "",
    "Job | n | Queue p50 | Queue p95 | Execution p50 | Execution p95",
    "--- | ---: | ---: | ---: | ---: | ---:",
    ...Array.from(samples, ([name, rows]) =>
      [
        name,
        rows.length,
        percentiles(rows.map((r) => r.queue)),
        percentiles(rows.map((r) => r.execution)),
      ].join(" | "),
    ),
    "",
    "## First-attempt exceptions and retry evidence",
    "",
    ...(evidence.length ? evidence : ["None."]),
  ].join("\n");
}
if (isMainModule(import.meta.url)) console.log(report(await collect()));
