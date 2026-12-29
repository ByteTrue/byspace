import { classifyCiState, verifyExecutionHistory } from "./release-version-utils.mjs";
import { execFileSync } from "node:child_process";
import { setTimeout as sleep } from "node:timers/promises";

function transient(error) {
  const detail = [error.stderr, error.message, error.code, error.cause?.code].join(" ");
  const http = detail.match(/\bHTTP (\d{3})\b/i);
  if (http) return /^(408|429|500|502|503|504)$/.test(http[1]);
  return (
    error.name === "TimeoutError" ||
    /\b(EOF|ECONNRESET|ETIMEDOUT|EAI_AGAIN|EPIPE|UND_ERR_(SOCKET|CONNECT_TIMEOUT|HEADERS_TIMEOUT|BODY_TIMEOUT))\b|connection (reset|aborted|timed out)|forcibly closed|TLS handshake timeout|i\/o timeout|context deadline exceeded|temporary failure in name resolution|socket hang up/i.test(
      detail,
    )
  );
}

// Keep mutations (including dispatch) outside this boundary. Retry a whole paginated
// read so a late EOF cannot leave the previous attempt's first page in the result.
export async function retryRead(label, read, pause = sleep) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await read();
    } catch (error) {
      if (attempt >= 4 || !transient(error)) throw error;
      const delay = 1000 * 2 ** (attempt - 1);
      console.warn(`Transient read failure: ${label}; retry ${attempt}/3 in ${delay} ms`);
      await pause(delay);
    }
  }
}

export function readGh(args, execute = execFileSync, pause) {
  const [command, target, ...options] = args;
  const get =
    command === "api" &&
    target.startsWith("repos/") &&
    options.every((arg) => ["--paginate", "--slurp"].includes(arg));
  if (!get && !(command === "run" && target === "list"))
    throw new Error("Expected a read-only gh command");
  return retryRead(
    `gh ${args.slice(0, 2).join(" ")}`,
    () =>
      execute("gh", args, {
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
        timeout: 45000,
        maxBuffer: 8 * 1024 * 1024,
      }).trim(),
    pause,
  );
}

export function jobConclusions(jobs) {
  const results = new Map();
  for (const { name, conclusion } of jobs) {
    results.set(name, [...(results.get(name) ?? []), conclusion || "unfinished"]);
  }
  return results;
}

export function remoteTagCommit(output, tag) {
  const ref = `refs/tags/${tag}`;
  const refs = new Map(
    output
      .trim()
      .split(/\r?\n/)
      .map((line) => {
        const [sha, name] = line.split(/\s+/);
        return [name, sha];
      }),
  );
  const sha = refs.get(ref + "^{}") ?? refs.get(ref);
  if (output.trim() && !/^[a-f0-9]{40}$/.test(sha))
    throw new Error(`Unexpected ls-remote result for ${tag}`);
  return sha ?? "";
}

export async function list(api, path, key) {
  const rows = [];
  let total;
  for (let page = 1; page <= 10; page++) {
    const result = await api(`${path}${path.includes("?") ? "&" : "?"}per_page=100&page=${page}`);
    total ??= result.total_count;
    if (result.total_count !== total) throw new Error(`Changed ${path} listing`);
    rows.push(...result[key]);
    if (rows.length === result.total_count) return rows;
    const incomplete = !result[key].length || rows.length > result.total_count;
    if (incomplete) throw new Error(`Incomplete ${path} listing`);
  }
  throw new Error(`Too many pages: ${path}`);
}

export function mainCiRuns(runs, sha) {
  return runs.filter(
    (run) =>
      run.head_sha === sha &&
      run.head_branch === "main" &&
      run.path === ".github/workflows/ci.yml" &&
      ["push", "workflow_dispatch"].includes(run.event),
  );
}

class ReleaseEvidenceError extends Error {
  constructor(sha, reason) {
    super(reason + " for " + sha);
    this.sha = sha;
    this.reason = reason;
  }
}

// Pin the whole Git blob from 64030060, including the architecture assertion,
// native commands and routing. Review and rotate the pin alongside CI changes.
const armWorkflow = "30ffcee4da6d3933184158453007f37d419aed32";

export async function readEvidence({ api, run, sha, expectedJobs }) {
  const root = `actions/runs/${run.id}`;
  const ambiguous = new Error(`Unverified CI evidence for run ${run.id}. Require a full rerun.`);
  const invalidAttempt = !Number.isSafeInteger(run.run_attempt) || run.run_attempt < 1;
  if (invalidAttempt) throw ambiguous;
  const jobs = await list(api, `${root}/attempts/${run.run_attempt}/jobs`, "jobs");
  const history = [];
  const inherited = jobs.some((job) => Date.parse(job.created_at) > Date.parse(job.completed_at));
  if (inherited) {
    for (let n = 1; n < run.run_attempt; n++) {
      const path = `${root}/attempts/${n}`;
      const previous = await api(path);
      const priorJobs = await list(api, `${path}/jobs`, "jobs");
      history.push({ run: previous, jobs: priorJobs });
    }
  }
  const mode = verifyExecutionHistory({ sha, run, jobs, history, expectedJobs });
  if (mode === "indeterminate") throw ambiguous;
  const source = await api(`contents/.github/workflows/ci.yml?ref=${sha}`);
  const file = source.type === "file" && source.path === run.path;
  const trusted = file && source.sha === armWorkflow;
  if (!trusted) throw new ReleaseEvidenceError(sha, "Unreviewed CI workflow");
  const current = await api(root);
  if (!sameRun(current, run)) throw ambiguous;
  return { mode, jobs };
}

function sameRun(current, run) {
  const fields = [
    "id",
    "run_attempt",
    "head_sha",
    "head_branch",
    "path",
    "event",
    "status",
    "conclusion",
    "updated_at",
    "created_at",
    "run_started_at",
  ];
  if (current.repository?.full_name !== run.repository?.full_name) return false;
  return fields.every((key) => current[key] === run[key]);
}

// A second same-SHA run may have appeared while another run's jobs were read.
export async function confirmRuns({ api, sha, runs }) {
  const latest = await list(api, `actions/runs?head_sha=${sha}`, "workflow_runs");
  const current = mainCiRuns(latest, sha);
  const entries = current.map((run) => [run.id, run]);
  const byId = new Map(entries);
  const changedCount = current.length !== runs.length || byId.size !== runs.length;
  if (changedCount) throw new Error("CI run set changed");
  for (const run of runs) {
    const match = byId.get(run.id);
    const changedRun = !match || !sameRun(match, run);
    if (changedRun) throw new Error("CI changed while checking evidence");
    byId.delete(run.id);
  }
}

export async function preTagDecision({ api, sha, runs, noWait, requested }) {
  const failed = runs.find((run) => classifyCiState(run) === "failed");
  if (failed) throw new Error(`CI ${failed.id} concluded ${failed.conclusion}. Refusing to tag.`);
  const pending =
    runs.some((run) => run.status !== "completed") || !runs.some((run) => run.event === "push");
  const shouldWait = pending && !noWait;
  if (shouldWait) return "wait";
  let full = false;
  for (const run of runs) {
    if (run.status !== "completed") continue;
    const evidence = await readEvidence({ api, sha, run });
    if (evidence.mode === "full") full = true;
  }
  if (noWait) {
    if (runs.some((run) => run.event === "workflow_dispatch")) return "wait";
    return "dispatch";
  }
  if (full) return "tag";
  if (requested) return "wait";
  return "dispatch";
}

// Publication and deployment can only observe the pre-tag decision. Neither
// waiting for a run nor requesting a dispatch constitutes release evidence.
export async function verifyFullCi({ api, sha }) {
  if (!/^[a-f0-9]{40}$/.test(sha)) throw new TypeError("Expected a full lowercase commit SHA");
  const all = await list(api, `actions/runs?head_sha=${sha}`, "workflow_runs");
  const runs = mainCiRuns(all, sha);
  const decision = await preTagDecision({ api, sha, runs });
  if (decision !== "tag")
    throw new ReleaseEvidenceError(sha, "No verified full CI and successful main push");
  await confirmRuns({ api, sha, runs });
}
