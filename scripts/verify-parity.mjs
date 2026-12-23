#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { existsSync, readdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// One final gate for parity work: build both halves, run static checks/audits/guards, targeted Go
// suites, web unit/browser tests, and the five pairing browser E2E specs. Review fixes must rerun
// this gate rather than relying on the narrow tests touched by the fix.
const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");

const PAIRING_E2E_SPECS = [
  "e2e/browser/host-password-refusal.spec.ts",
  "e2e/browser/daemon-password-management.spec.ts",
  "e2e/browser/local-web-password.spec.ts",
  "e2e/browser/device-auth.spec.ts",
  "e2e/browser/pair-or-invite.spec.ts",
];

const TARGETED_SERVER_TESTS =
  "TestMCP|TestAgentMCP|TestNetworkTunnel|TestTunnelExposure|TestWorkspaceScript|TestBuiltin|TestSessionScope|TestConnected|TestHostTarget|TestOwnerIPC|TestDaemonTailscale|TestAccess";

export function createVerificationSteps(repoRoot = ROOT) {
  const guardTests = readdirSync(join(repoRoot, "scripts"))
    .filter((name) => name.endsWith(".test.mjs"))
    .sort()
    .map((name) => join("scripts", name));
  return [
    { name: "Go build", command: "go", args: ["build", "./..."] },
    { name: "Daemon binary", command: "npm", args: ["run", "build:daemon"] },
    {
      name: "Web build",
      command: "npm",
      args: ["run", "build", "--workspace=@bytetrue/web"],
    },
    { name: "Typecheck", command: "npm", args: ["run", "typecheck"] },
    { name: "Lint", command: "npm", args: ["run", "lint"] },
    { name: "Format check", command: "npm", args: ["run", "format:check"] },
    { name: "Go protocol parity audit", command: "npm", args: ["run", "audit:go-parity"] },
    { name: "Go outbound emit audit", command: "npm", args: ["run", "audit:emit"] },
    { name: "Repo guards", command: "node", args: ["--test", ...guardTests] },
    {
      name: "Targeted Go server suite",
      command: "go",
      args: [
        "test",
        "./internal/server",
        "-run",
        TARGETED_SERVER_TESTS,
        "-count=1",
        "-timeout=180s",
      ],
    },
    {
      name: "Targeted Go packages",
      command: "go",
      args: [
        "test",
        "./internal/authz",
        "./internal/store",
        "./internal/terminal",
        "./internal/e2ee",
        "./internal/proc",
        "./internal/daemon",
        "-count=1",
        "-timeout=180s",
      ],
    },
    {
      name: "Targeted Go CLI",
      command: "go",
      args: [
        "test",
        "./internal/cli",
        "-run",
        "TestHostCLI|TestOwnerIPC",
        "-count=1",
        "-timeout=120s",
      ],
    },
    { name: "Web unit tests", command: "npm", args: ["run", "test:web:unit"] },
    {
      name: "Web browser tests",
      command: "npm",
      args: ["run", "test:browser", "--workspace=@bytetrue/web"],
    },
    {
      name: "Pairing E2E specs",
      command: "npm",
      args: ["run", "test:e2e", "--workspace=@bytetrue/web", "--", ...PAIRING_E2E_SPECS],
    },
  ];
}

export function parseArgs(argv) {
  const options = { list: false, keepGoing: false, only: [], help: false };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--list") options.list = true;
    else if (arg === "--keep-going") options.keepGoing = true;
    else if (arg === "--only") {
      const pattern = argv[++i];
      if (!pattern) throw new Error("--only requires a step name pattern");
      options.only.push(pattern.toLowerCase());
    } else if (arg === "--help" || arg === "-h") options.help = true;
    else throw new Error(`Unknown option: ${arg}`);
  }
  return options;
}

export function selectSteps(steps, options) {
  if (options.only.length === 0) return steps;
  return steps.filter((step) =>
    options.only.some((pattern) => step.name.toLowerCase().includes(pattern)),
  );
}

function printHelp() {
  console.log(`Usage: npm run verify:parity -- [options]

Runs the final parity verification gate: builds, typecheck, lint, formatting, Go audits, repo
guards, targeted Go suites, web unit/browser tests, and five pairing E2E specs.

Options:
  --list                 List the verification steps without running them
  --only <pattern>       Run only steps whose name matches (case-insensitive; repeatable)
  --keep-going           Continue after a failing step and report every failure
  -h, --help             Show this help`);
}

function resolveExecutable(command) {
  if (command === "node") return process.execPath;
  if (command === "npm") return process.platform === "win32" ? "npm.cmd" : "npm";
  return command;
}

function formatStep(step) {
  return `${step.command} ${step.args.join(" ")}`;
}

function isMainModule() {
  return process.argv[1] && resolve(fileURLToPath(import.meta.url)) === resolve(process.argv[1]);
}

function runCli() {
  const options = parseArgs(process.argv.slice(2));
  if (options.help) {
    printHelp();
    return 0;
  }
  const allSteps = createVerificationSteps();
  for (const spec of PAIRING_E2E_SPECS) {
    if (!existsSync(join(ROOT, "web", spec))) {
      console.error(`Missing pairing E2E spec: web/${spec}`);
      return 1;
    }
  }
  const steps = selectSteps(allSteps, options);
  if (options.list) {
    for (const step of steps) console.log(`${step.name}: ${formatStep(step)}`);
    return 0;
  }
  if (steps.length === 0) {
    console.error("No verification steps matched --only.");
    return 1;
  }
  const results = [];
  for (let i = 0; i < steps.length; i++) {
    const step = steps[i];
    console.log(`\n[${i + 1}/${steps.length}] ${step.name}: ${formatStep(step)}`);
    const result = spawnSync(resolveExecutable(step.command), step.args, {
      cwd: ROOT,
      env: process.env,
      stdio: "inherit",
    });
    const ok = result.status === 0;
    results.push({ name: step.name, ok });
    if (!ok) {
      console.error(`\n✗ ${step.name} failed (exit ${result.status ?? result.signal ?? "error"})`);
      if (!options.keepGoing) break;
    }
  }
  console.log("\nVerification summary:");
  for (const result of results) {
    console.log(`  ${result.ok ? "✓" : "✗"} ${result.name}`);
  }
  if (results.length < steps.length) {
    console.log(`  (${steps.length - results.length} step(s) skipped after failure)`);
  }
  return results.every((result) => result.ok) && results.length === steps.length ? 0 : 1;
}

if (isMainModule()) {
  try {
    process.exit(runCli());
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  }
}
