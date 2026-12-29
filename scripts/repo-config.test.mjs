import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, matchesGlob, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { collect, report } from "./ci-health.mjs";

// Repo configuration names paths: CI routing globs, formatter/linter ignores, hook excludes,
// tsconfig extends. A path that no longer exists is silent — the glob simply never matches, so a
// contract stops running, or an ignore stops protecting a vendored tree, and nothing fails.
// This guard makes the rot loud at CI time.
//
// Only literal path prefixes are checked. A glob's fixed leading segments must exist; the wildcards
// themselves are not resolved (`internal/**` checks `internal/`, `**/*.ts` checks nothing).
//
// Builtins only. The CI job that runs these contracts (`changes`) does not install dependencies —
// it is the routing gate, and every other scripts/*.test.mjs there reads with node: alone. js-yaml
// and picomatch passed locally and failed in CI with ERR_MODULE_NOT_FOUND.

const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const exists = (relative) => existsSync(join(repoRoot, relative));

// ADR filenames are permanent identifiers: docs and issues link to them by number, and a duplicate
// makes ADR-0011 ambiguous. The two historical 0004 files stay as named exceptions; every other
// number is unique, and a third 0004 is a duplicate like any other.
const HISTORICAL_ADR_DUPLICATES = new Set([
  "0004-chief-context-region-in-agents-md.md",
  "0004-mcp-hub-over-stdio.md",
]);

function adrNumberViolations(files) {
  const byNumber = new Map();
  for (const file of files) {
    const match = /^(\d{4})-.+\.md$/.exec(file);
    if (!match) continue;
    const number = match[1];
    if (!byNumber.has(number)) byNumber.set(number, []);
    byNumber.get(number).push(file);
  }

  const violations = [];
  for (const [number, names] of byNumber) {
    if (number === "0004") {
      const unexpected = names.filter((name) => !HISTORICAL_ADR_DUPLICATES.has(name)).sort();
      if (unexpected.length > 0) {
        violations.push(`0004: unexpected file(s) ${unexpected.join(", ")}`);
      }
      continue;
    }
    if (names.length > 1) {
      violations.push(`${number}: ${names.sort().join(", ")}`);
    }
  }
  return violations;
}

// .oxlintrc.json is JSONC (comments inside the overrides), and the repo has no JSONC parser on the
// Node side — the same constraint scripts/relay-worker.test.mjs:26 works around. ignorePatterns is a
// top-level array of quoted strings, which a targeted regex reads without one.
function ignorePatterns(file) {
  const source = readFileSync(join(repoRoot, file), "utf8");
  const match = source.match(/"ignorePatterns"\s*:\s*\[([^\]]*)\]/);
  assert.ok(match, `${file} should declare ignorePatterns`);
  return [...match[1].matchAll(/"([^"]+)"/g)].map((entry) => entry[1]);
}

// The two YAML shapes this guard reads, and nothing more: ci-paths.yml is `contract:` followed by
// `- "glob"` lines; lefthook.yml is a `jobs:` list of `- name:` blocks with scalar keys and an
// `exclude:` list. Both are written by hand in exactly that shape, so a line reader is enough and
// keeps the guard dependency-free.
function contracts(file) {
  const source = readFileSync(join(repoRoot, file), "utf8");
  const result = {};
  let current = null;
  for (const line of source.split("\n")) {
    const key = line.match(/^([a-z][\w-]*):\s*$/);
    if (key) {
      current = key[1];
      result[current] = [];
      continue;
    }
    const item = line.match(/^\s+-\s+"([^"]+)"\s*$/);
    if (item && current) result[current].push(item[1]);
  }
  return result;
}

function hookJobs() {
  const source = readFileSync(join(repoRoot, "lefthook.yml"), "utf8");
  const jobs = {};
  let job = null;
  let list = null;
  for (const line of source.split("\n")) {
    const start = line.match(/^\s+- name:\s*(\S+)\s*$/);
    if (start) {
      job = { name: start[1], run: "" };
      jobs[job.name] = job;
      list = null;
      continue;
    }
    if (!job) continue;
    const scalar = line.match(/^\s+(glob|run):\s*(.*)$/);
    if (scalar) {
      list = null;
      if (scalar[1] === "run") job.run = scalar[2];
      else job[scalar[1]] = scalar[2].replace(/^"(.*)"$/, "$1");
      continue;
    }
    // A block scalar (`run: |`) keeps its body lines; only the command text matters here.
    if (/^\s{8,}\S/.test(line) && !/^\s+-\s/.test(line)) {
      job.run += `\n${line.trim()}`;
      continue;
    }
    if (/^\s+exclude:\s*$/.test(line)) {
      job.exclude = [];
      list = job.exclude;
      continue;
    }
    const item = line.match(/^\s+-\s+"([^"]+)"\s*$/);
    if (item && list) list.push(item[1]);
  }
  return jobs;
}

// Whether a hook pattern covers a path. Only the two forms these lists use: a `dir/**` tree prefix,
// a `*.ext` / `*.{a,b}` basename suffix, or a literal path. `matchBase` semantics — a pattern with no
// slash matches the basename — is what lefthook does (verified by staging internal/zz_gofmt_probe.go).
function covers(pattern, path) {
  if (!pattern.includes("*")) return pattern === path;
  if (pattern.endsWith("/**")) return path.startsWith(`${pattern.slice(0, -2)}`);
  // `**/*.gen.ts` matches that suffix at any depth, including the repo root.
  if (pattern.startsWith("**/")) {
    const rest = pattern.slice(3);
    return (
      covers(rest, path) ||
      path.split("/").some((_, i) => covers(rest, path.split("/").slice(i).join("/")))
    );
  }
  if (!pattern.includes("/")) {
    const braces = pattern.match(/^\*\.\{([^}]+)\}$/);
    const extensions = braces ? braces[1].split(",") : [pattern.replace(/^\*\./, "")];
    const name = path.split("/").pop();
    return extensions.some((extension) => name.endsWith(`.${extension}`));
  }
  // A directory-scoped wildcard like web/public/schemas/*.json.
  const [dir, file] = [pattern.slice(0, pattern.lastIndexOf("/")), pattern.split("/").pop()];
  if (!path.startsWith(`${dir}/`)) return false;
  const name = path.slice(dir.length + 1);
  if (name.includes("/")) return false;
  return file.startsWith("*.") ? name.endsWith(file.slice(1)) : name === file;
}

// The path a pattern is anchored to: every leading segment without a wildcard. `internal/**` is
// anchored to `internal`, `web/public/schemas/*.json` to `web/public/schemas`, a bare `main.go` to
// itself. A pattern that opens with a wildcard is anchored to nothing and is not checked.
function anchor(pattern) {
  const fixed = [];
  for (const segment of pattern.split("/")) {
    if (/[*?[\]{}!]/.test(segment)) break;
    fixed.push(segment);
  }
  return fixed.join("/");
}

test("ci-paths routing globs name trees that exist", () => {
  const filters = contracts(".github/ci-paths.yml");
  const missing = [];
  for (const [contract, patterns] of Object.entries(filters)) {
    for (const pattern of patterns) {
      const target = anchor(pattern);
      if (target && !exists(target)) missing.push(`${contract}: ${pattern} (missing ${target})`);
    }
  }
  assert.deepEqual(
    missing,
    [],
    `ci-paths.yml names paths that do not exist:\n${missing.join("\n")}`,
  );
});

test("Go sources checked by gofmt also route to vet and Go tests", () => {
  const filters = contracts(".github/ci-paths.yml");
  const missing = [];
  for (const path of [
    "main.go",
    "internal/server/script_ownership_test.go",
    "internal/relay/relay.go",
    "workers/relay/main.go",
    "workers/relay/probe/main.go",
    "third_party/go-pty/pty_windows.go",
  ]) {
    for (const contract of ["format", "quality", "go"]) {
      if (!filters[contract].some((pattern) => matchesGlob(path, pattern)))
        missing.push([path, contract]);
    }
  }
  assert.deepEqual(missing, []);
});

function selectedContracts(filters, path) {
  const matches = [];
  for (const [key, patterns] of Object.entries(filters)) {
    if (patterns.some((pattern) => matchesGlob(path, pattern))) matches.push(key);
  }
  return matches.sort();
}

test("daily paths keep workspace, daemon, web and documentation changes distinct", () => {
  const filters = contracts(".github/ci-paths.yml");
  for (const [path, expected] of [
    [".github/workflows/ci.yml", ["workspace", "format"]],
    ["package-lock.json", ["workspace", "format", "quality"]],
    ["internal/server/server.go", ["format", "quality", "go", "browser"]],
    ["web/src/editor.tsx", ["format", "quality", "app", "browser"]],
    ["docs/testing.md", ["format"]],
  ]) {
    assert.deepEqual(selectedContracts(filters, path), expected.sort(), path);
  }
});

test("vet reaches packages outside the default root module build", () => {
  const workflow = readFileSync(join(repoRoot, ".github/workflows/ci.yml"), "utf8");
  const vet = workflow.split("- name: Vet Go")[1].split(/\n  \w/)[0];
  for (const command of [
    "go vet ./...",
    "GOOS=js GOARCH=wasm go vet ./workers/relay",
    "go vet github.com/aymanbagabas/go-pty",
  ]) {
    assert.ok(
      vet.split("\n").some((line) => line.trim().replace(/^run: /, "") === command),
      command,
    );
  }
});

test("vendored Go runtime changes route to daemon and browser checks", () => {
  const filters = contracts(".github/ci-paths.yml");
  for (const contract of ["go", "browser"]) {
    assert.ok(
      filters[contract].includes("third_party/**"),
      `${contract} must run when the PTY runtime under third_party changes`,
    );
  }
});

test("every ci-paths contract is consumed by the CI workflow", () => {
  const filters = contracts(".github/ci-paths.yml");
  const workflow = readFileSync(join(repoRoot, ".github/workflows/ci.yml"), "utf8");
  // A contract is consumed either by a downstream job's gate or inside `changes` itself, where the
  // `all_paths` output enables all shared and Windows checks.
  const unused = Object.keys(filters).filter(
    (contract) =>
      !workflow.includes(`needs.changes.outputs.${contract}`) &&
      !workflow.includes(`steps.filter.outputs.${contract}`),
  );
  assert.deepEqual(unused, [], `ci-paths contracts nothing reads: ${unused.join(", ")}`);
});

// The other direction is the silent one: a workflow reading a filter output no contract declares
// gets an empty string, and `'' != 'false'` is true — so the gate it guards is permanently open.
test("every filter output the CI workflow reads is declared", () => {
  const filters = contracts(".github/ci-paths.yml");
  const workflow = readFileSync(join(repoRoot, ".github/workflows/ci.yml"), "utf8");
  const read = [
    ...new Set(
      [...workflow.matchAll(/steps\.filter\.outputs\.([a-zA-Z_]+)/g)].map((match) => match[1]),
    ),
  ];
  const undeclared = read.filter((contract) => !(contract in filters));
  assert.deepEqual(
    undeclared,
    [],
    `ci.yml reads filter outputs with no contract: ${undeclared.join(", ")}`,
  );
});

// oxfmt and oxlint ignore vendored trees; lefthook passes staged paths to them and must exclude the
// same trees, because both tools exit non-zero when every path they receive is ignored. The three
// lists drifting apart is what made staging a shadcn file fail the hook.
test("lefthook excludes cover the formatter and linter ignores", () => {
  const format = ignorePatterns(".oxfmtrc.json");
  const lint = ignorePatterns(".oxlintrc.json");
  const jobs = hookJobs();

  const uncovered = (ignores, jobName) => {
    const excludes = jobs[jobName].exclude ?? [];

    return ignores.filter((ignored) => {
      // An ignore is covered when some exclude matches a representative file inside it.
      const probe = ignored.replace(/\*\*/g, "probe").replace(/\*/g, "probe");
      return !excludes.some((pattern) => covers(pattern, probe));
    });
  };

  assert.deepEqual(
    uncovered(format, "format"),
    [],
    "lefthook format exclude misses .oxfmtrc.json ignorePatterns",
  );
  assert.deepEqual(
    uncovered(lint, "lint"),
    [],
    "lefthook lint exclude misses .oxlintrc.json ignorePatterns",
  );
});

// A staged file the job's glob does not match is silently skipped, so the hook passes on a file
// `npm run format` (oxfmt .) and `npm run lint` (oxlint, whole repo) would both process. These sets
// are what each tool accepts, probed by handing it a file of that extension: oxlint answers
// "No files found to lint" for .json, so ci-paths' quality glob is coarser than this list.
const OXFMT_EXTENSIONS = "cjs,css,html,js,json,jsonc,jsx,md,mjs,ts,tsx,yaml,yml".split(",");
const OXLINT_EXTENSIONS = "cjs,js,jsx,mjs,ts,tsx".split(",");

test("lefthook globs cover every extension the tools process", () => {
  const jobs = hookJobs();

  const missing = (extensions, jobName) => {
    const glob = jobs[jobName].glob.match(/\.\{([^}]+)\}$/);
    assert.ok(glob, `lefthook ${jobName} glob should enumerate extensions`);
    const covered = new Set(glob[1].split(","));
    return extensions.filter((extension) => !covered.has(extension));
  };

  assert.deepEqual(
    missing(OXFMT_EXTENSIONS, "format"),
    [],
    "lefthook format glob skips extensions oxfmt processes",
  );
  assert.deepEqual(
    missing(OXLINT_EXTENSIONS, "lint"),
    [],
    "lefthook lint glob skips extensions oxlint processes",
  );
});

// oxfmt handles JS/TS/JSON/MD; Go has its own formatter, and CI's format job runs `gofmt -l` over
// main.go, internal, workers and the vendored PTY module. A hook that only calls oxfmt lets Go
// changes commit unformatted — d5519d14e reached main that way and CI went red on two files nobody
// had touched in that commit.
test("lefthook checks Go formatting the way CI does", () => {
  const jobs = hookJobs();
  const go = Object.values(jobs).find((job) => /\bgofmt\b/.test(job.run ?? ""));
  assert.ok(go, "no pre-commit job runs gofmt, so Go formatting is only caught in CI");
  assert.match(go.glob ?? "", /\bgo\b/, "the gofmt job should be scoped to Go files");

  // CI checks these roots. The hook only sees staged files, so the contract is that its glob picks
  // up a Go file anywhere CI looks — not that it repeats the root list.
  const ci = readFileSync(join(repoRoot, ".github/workflows/ci.yml"), "utf8");
  const ciRoots = ci
    .match(/gofmt -l ([^\n"`]+)/)?.[1]
    .trim()
    .split(/\s+/);
  assert.ok(ciRoots, "CI should run gofmt -l over named roots");
  // lefthook matches a slashless glob against the basename (verified: `*.go` picked up
  // internal/zz_gofmt_probe.go), so picomatch needs matchBase to model it.

  for (const root of ciRoots) {
    const probe = root.endsWith(".go") ? root : `${root}/probe.go`;
    assert.ok(covers(go.glob, probe), `the gofmt glob skips ${probe}, which CI checks`);
  }

  // `gofmt -l -e` exits 0 on unformatted files; verify the hook wrapper actually fails on them.
  assert.match(
    go.run,
    /scripts\/check-gofmt\.mjs/,
    "gofmt hook should run scripts/check-gofmt.mjs",
  );
  const dir = mkdtempSync(join(tmpdir(), "byspace-gofmt-guard-"));
  try {
    const bad = join(dir, "bad.go");
    const good = join(dir, "good.go");
    writeFileSync(bad, "package p\nfunc f( ) {}\n");
    writeFileSync(good, "package p\n\nfunc f() {}\n");

    const badRun = spawnSync(process.execPath, [join(repoRoot, "scripts/check-gofmt.mjs"), bad], {
      encoding: "utf8",
    });
    assert.notEqual(badRun.status, 0, "check-gofmt.mjs must fail on unformatted Go files");
    assert.match(badRun.stderr, /bad\.go/, "check-gofmt.mjs must list the offending file");

    const goodRun = spawnSync(process.execPath, [join(repoRoot, "scripts/check-gofmt.mjs"), good], {
      encoding: "utf8",
    });
    assert.equal(goodRun.status, 0, "check-gofmt.mjs must pass on formatted Go files");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("formatter and linter ignores name trees that exist", () => {
  const patterns = [...ignorePatterns(".oxfmtrc.json"), ...ignorePatterns(".oxlintrc.json")];
  const missing = [];
  for (const pattern of new Set(patterns)) {
    const target = anchor(pattern);
    if (target && !exists(target)) missing.push(`${pattern} (missing ${target})`);
  }
  assert.deepEqual(missing, [], `formatter/linter ignores name paths that do not exist`);
});

// AGENTS.md is the entry point: its repo map and docs table are how a reader finds anything. A root
// directory or a docs/ file missing from it is invisible — the file exists, nothing points at it.
test("AGENTS.md names every root directory and every doc", () => {
  const agents = readFileSync(join(repoRoot, "AGENTS.md"), "utf8");
  const tracked = execFileSync("git", ["ls-files"], { cwd: repoRoot, encoding: "utf8" })
    .split("\n")
    .filter(Boolean)
    // The index still contains unstaged deletions; this guard checks the working tree.
    .filter((path) => existsSync(join(repoRoot, path)));

  const roots = new Set(
    tracked.filter((path) => path.includes("/")).map((path) => path.split("/")[0]),
  );
  // CI configuration is not product repo structure.
  const skip = new Set([".github"]);
  const unnamed = [...roots]
    .filter(
      (root) =>
        !skip.has(root) && !agents.includes(`\`${root}\``) && !agents.includes(`\`${root}/`),
    )
    .sort();
  assert.deepEqual(unnamed, [], `AGENTS.md repo map omits: ${unnamed.join(", ")}`);

  const undocumented = tracked
    .filter(
      (path) => path.startsWith("docs/") && path.endsWith(".md") && !path.startsWith("docs/adr/"),
    )
    .filter((path) => !agents.includes(`(${path})`))
    .sort();
  assert.deepEqual(undocumented, [], `AGENTS.md docs table omits: ${undocumented.join(", ")}`);
  assert.ok(agents.includes("(docs/adr/)"), "AGENTS.md docs table must point to docs/adr/");
  assert.ok(
    !exists("GLOSSARY.md"),
    "GLOSSARY.md at repo root conflicts with docs/glossary.md (docs/agents/domain.md)",
  );
});

// A gitignore entry for a tree that is *supposed* to be absent (`/relay`, `local.properties`) is the
// point of the entry and stays. One naming a retired workspace is dead weight that reads as if the
// workspace still ships: check every entry under a workspace root against the workspaces list.
test("gitignore does not name retired workspaces", () => {
  const workspaces = JSON.parse(readFileSync(join(repoRoot, "package.json"), "utf8")).workspaces;
  const roots = [...new Set(workspaces.map((entry) => entry.split("/")[0]))];
  const stale = readFileSync(join(repoRoot, ".gitignore"), "utf8")
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith("#") && !line.startsWith("!"))
    .map((line) => line.replace(/^\//, ""))
    .filter((line) => {
      if (!roots.some((root) => line.startsWith(`${root}/`))) return false;
      return !workspaces.some(
        (workspace) => line === workspace || line.startsWith(`${workspace}/`),
      );
    });
  assert.deepEqual(
    stale,
    [],
    `.gitignore names paths under retired workspaces:\n${stale.join("\n")}`,
  );

  const trackedPackages = execFileSync("git", ["ls-files", "packages"], {
    cwd: repoRoot,
    encoding: "utf8",
  }).trim();
  assert.ok(
    trackedPackages !== "" || !exists("packages"),
    "retired packages/ directory has leftover ignored artifacts on disk; remove it (rm -rf packages)",
  );
});

const at = (seconds) => new Date(seconds * 1000).toISOString();
const ciRun = {
  id: 11,
  created_at: at(0),
  run_attempt: 1,
  conclusion: "success",
  html_url: "https://github.com/ByteTrue/byspace/actions/runs/11",
};
const ciJob = {
  name: "macOS",
  created_at: at(45),
  started_at: at(48),
  completed_at: at(58),
  conclusion: "success",
  run_attempt: 1,
};

test("a successful rerun cannot make the first attempt green or change its timings", async () => {
  const failed = {
    ...ciJob,
    conclusion: "failure",
    steps: [{ name: "Compile", conclusion: "failure" }],
  };
  const retry = { ...ciJob, run_attempt: 2, completed_at: at(2000) };
  const data = await collect(async (path) => {
    if (path.startsWith("workflows/ci.yml/runs?"))
      return { workflow_runs: [{ ...ciRun, run_attempt: 3 }] };
    if (path === "runs/11/attempts/1") return { ...ciRun, conclusion: "failure" };
    assert.match(path, /runs\/11\/jobs\?filter=all/);
    if (path.endsWith("page=1"))
      return { jobs: [{ ...retry, run_attempt: 3 }, retry], total_count: 3 };
    assert.match(path, /page=2$/);
    return { jobs: [failed], total_count: 3 };
  });
  const output = report(data);
  assert.match(output, /First-attempt success: 0\/1/);
  assert.match(output, /Workflow \| 1 \| 48 \| 48 \| 10 \| 10/);
  assert.match(output, /macOS \| 1 \| 3 \| 3 \| 10 \| 10/);
  assert.match(output, /Rerun workflows: 1; first failures later successful: 1/);
  assert.match(output, /runs\/11.*macOS.*Compile.*passed attempt 2/);
  assert.doesNotMatch(output, /flake|flaky/i);
});

test("attempt counts survive missing timing and unknown outcomes stay unclassified", () => {
  const output = report([
    {
      first: { ...ciRun, conclusion: "failure" },
      latest: { ...ciRun, run_attempt: 3, conclusion: "failure" },
      jobs: [
        { ...ciJob, started_at: null },
        { ...ciJob, conclusion: "timed_out" },
        { ...ciJob, conclusion: "skipped" },
        { ...ciJob, conclusion: "cancelled" },
        { ...ciJob, name: "linux", conclusion: "action_required" },
        { ...ciJob, name: "other", run_attempt: 2 },
      ],
    },
  ]);
  assert.match(output, /Rerun workflows: 1; first failures later successful: 0/);
  assert.match(
    output,
    /First-attempt jobs: 2 attempted, 1 passed, 1 skipped, 1 cancelled, 1 other/,
  );
  assert.match(output, /linux \[action_required\]/);
  assert.doesNotMatch(output, /passed attempt/);
  assert.match(output, /macOS \| 1 \| 3 \| 3 \| 10 \| 10/);
});

test("exclude cancelled, skipped and invalid timings; count cancellations separately", () => {
  const jobs = Array.from({ length: 20 }, (_, i) => ({ ...ciJob, completed_at: at(49 + i) }));
  jobs.push({ ...ciJob, conclusion: "skipped" }, { ...ciJob, started_at: null });
  const cancelled = { ...ciRun, id: 12, conclusion: "cancelled" };
  const output = report([
    { first: ciRun, latest: ciRun, jobs },
    { first: cancelled, latest: cancelled, jobs: [ciJob] },
  ]);
  assert.match(output, /First-attempt success: 1\/2/);
  assert.match(output, /cancelled: 1/);
  assert.match(output, /macOS \| 20 \| 3 \| 3 \| 10 \| 19/);
});

// A guard nobody runs is worse than no guard: it reads as coverage in the file listing while
// asserting nothing. `e2e-runnable.test.mjs` sat outside every CI job for its whole life.
test("every repository guard runs in some CI job", () => {
  const workflow = readFileSync(join(repoRoot, ".github/workflows/ci.yml"), "utf8");
  const unrun = readdirSync(join(repoRoot, "scripts"))
    .filter((name) => name.endsWith(".test.mjs"))
    .filter((name) => !workflow.includes(`scripts/${name}`))
    .sort();
  assert.deepEqual(unrun, [], `guards no CI job runs:\n${unrun.join("\n")}`);
});

test("lefthook runs repository guards on pre-commit", () => {
  const jobs = hookJobs();
  const run = jobs["repo-guards"]?.run ?? "";
  assert.match(
    run,
    /\bnode scripts\/run-repo-guards\.mjs\b/,
    "lefthook pre-commit should run scripts/*.test.mjs through the hook-env-isolated runner so fixture git commands cannot touch the checkout",
  );
  assert.doesNotMatch(
    run,
    /node --test/,
    "lefthook must not run node --test directly; Git hook env (GIT_DIR/GIT_INDEX_FILE) would leak into fixture tests",
  );
});

// A guard script nobody invokes is coverage in the file listing only: the WIP subject that motivated
// it (953b7588e) was written while every other pre-commit job was green.
test("lefthook guards commit subjects", () => {
  const jobs = hookJobs();
  const guard = Object.values(jobs).find((job) => /commit-msg-guard\.mjs/.test(job.run ?? ""));
  assert.ok(guard, "no hook runs scripts/commit-msg-guard.mjs, so a WIP subject can still land");
  assert.match(
    guard.run,
    /\{1\}/,
    "the guard needs git's commit message file path; without it every commit fails the usage check",
  );
});

// web/src/protocol/generated/validation/ws-outbound.aot.ts is gitignored runtime code imported by
// web/src/protocol/ws-client.ts. Every web test entry point and the CI e2e-prebuilt artifact must
// ensure it exists before tests import protocol modules.
test("web test scripts and CI prebuilt bundle keep protocol validators generated", () => {
  const webPkg = JSON.parse(readFileSync(join(repoRoot, "web/package.json"), "utf8"));
  for (const script of [
    "test",
    "test:unit",
    "test:related",
    "test:browser",
    "test:e2e",
    "test:e2e:compact",
  ]) {
    const preScript = `pre${script}`;
    assert.match(
      webPkg.scripts?.[preScript] ?? "",
      /generate-validation-aot\.mjs/,
      `web/package.json ${preScript} must run generate-validation-aot.mjs before ${script}`,
    );
  }

  const workflow = readFileSync(join(repoRoot, ".github/workflows/ci.yml"), "utf8");
  assert.match(
    workflow,
    /web\/src\/protocol\/generated\/validation\/ws-outbound\.aot\.ts/,
    "ci.yml e2e-prebuilt artifact must include generated ws-outbound.aot.ts",
  );
});

test("unified release matrix removes nogui/byspace-cli splits and retired platforms", () => {
  const unifiedFiles = [
    "Makefile",
    "package.json",
    "docker/Dockerfile",
    ".github/workflows/ci.yml",
    ".github/workflows/release.yml",
    "scripts/dev-daemon.mjs",
    "web/e2e/support/helpers/daemon-update.ts",
    "web/public/install.sh",
    "web/public/install.ps1",
  ];
  for (const rel of unifiedFiles) {
    const body = readFileSync(join(repoRoot, rel), "utf8");
    assert.doesNotMatch(body, /nogui/, `${rel} must not use the retired nogui build tag`);
    assert.doesNotMatch(
      body,
      /byspace-cli-/,
      `${rel} must not reference retired byspace-cli-* assets`,
    );
  }

  const makefile = readFileSync(join(repoRoot, "Makefile"), "utf8");
  assert.doesNotMatch(makefile, /release-cli|darwin\/amd64|android\/arm64/);

  const releaseWorkflow = readFileSync(join(repoRoot, ".github/workflows/release.yml"), "utf8");
  assert.match(releaseWorkflow, /goarch:\s*\[arm64\]/);
  assert.doesNotMatch(releaseWorkflow, /goarch:\s*\[arm64,\s*amd64\]/);

  for (const installer of ["web/public/install.sh", "web/public/install.ps1"]) {
    const body = readFileSync(join(repoRoot, installer), "utf8");
    assert.doesNotMatch(body, /Wails/, `${installer} should not carry stale Wails comments`);
  }
});

test("ADR numbers are unique except the two historical 0004 files", () => {
  const adrFiles = readdirSync(join(repoRoot, "docs", "adr")).filter((name) =>
    name.endsWith(".md"),
  );
  assert.deepEqual(
    adrNumberViolations(adrFiles),
    [],
    "docs/adr contains duplicate ADR numbers outside the historical 0004 pair",
  );
  assert.deepEqual(
    adrFiles.filter((name) => name.startsWith("0004-")).sort(),
    ["0004-chief-context-region-in-agents-md.md", "0004-mcp-hub-over-stdio.md"],
    "the two historical 0004 ADRs must stay in place",
  );
  assert.ok(
    adrFiles.includes("0011-multiple-relay-endpoints-and-route-priority.md"),
    "mainline ADR-0011 must stay numbered 0011",
  );
});

test("ADR numbering guard rejects a future duplicate and a third 0004", () => {
  const historical = [
    "0004-chief-context-region-in-agents-md.md",
    "0004-mcp-hub-over-stdio.md",
    "0011-multiple-relay-endpoints-and-route-priority.md",
  ];
  assert.deepEqual(adrNumberViolations(historical), []);

  const duplicate = adrNumberViolations([...historical, "0012-first.md", "0012-second.md"]);
  assert.match(duplicate.join("\n"), /0012/);

  const third0004 = adrNumberViolations([...historical, "0004-third.md"]);
  assert.match(third0004.join("\n"), /0004/);

  const duplicateMainline = adrNumberViolations([...historical, "0011-second.md"]);
  assert.match(duplicateMainline.join("\n"), /0011/);
});
