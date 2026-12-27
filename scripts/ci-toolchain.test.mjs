import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { fixturesForPlatform } from "./platform-fixtures.mjs";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const workflowsDir = path.join(root, ".github", "workflows");
const workflowFiles = readdirSync(workflowsDir)
  .filter((name) => name.endsWith(".yml"))
  .sort();

function workflow(name) {
  return readFileSync(path.join(workflowsDir, name), "utf8").replaceAll("\r", "");
}

function allWorkflows() {
  return workflowFiles.map((name) => ({ name, source: workflow(name) }));
}

test("every workflow installs Node from the single pinned version file", () => {
  const versionFile = readFileSync(path.join(root, ".node-version"), "utf8").trim();
  assert.match(versionFile, /^\d+\.\d+\.\d+$/);

  for (const { name, source } of allWorkflows()) {
    const setupNodes = [...source.matchAll(/uses: actions\/setup-node@[^\n]+\n(?: {8,}.*\n)*/g)];
    for (const block of setupNodes) {
      assert.match(block[0], /node-version-file: \.node-version/, `${name} setup-node drift`);
      assert.doesNotMatch(block[0], /\bnode-version:/, `${name} hardcodes a Node version`);
    }
    assert.doesNotMatch(source, /\bnode-version:\s*["']?(?:22|24|26)\b/, `${name} hardcodes Node`);
  }

  const providerCompatibility = workflow("provider-compatibility.yml");
  assert.match(providerCompatibility, /node-version-file: \.node-version/);
  assert.doesNotMatch(providerCompatibility, /node-version:\s*["']?24/);
});

test("jobs select the pinned Node before invoking node, npm or npx", () => {
  const violations = [];
  for (const { name, source } of allWorkflows()) {
    const jobs = source.split(/^jobs:\s*$/m)[1] ?? "";
    for (const job of jobs.split(/(?=^  [\w-]+:\s*$)/m)) {
      const beforeSetup = job.split("uses: actions/setup-node@")[0];
      for (const step of beforeSetup.matchAll(/^ +(?:- )?run:([^\n]*\n(?:(?: {10,}.*)?\n)*)/gm)) {
        const script = step[1].replace(/^\s*#.*$/gm, "");
        if (/(?:^|[\s($;&|])(?:node|npm|npx)\s/m.test(script)) {
          violations.push(`${name}: ${job.trimStart().split(":")[0]}`);
        }
      }
    }
  }
  assert.deepEqual(violations, []);
});

test("Go and Web changes both run protocol checks with the installed TypeScript compiler", () => {
  const ci = workflow("ci.yml");
  const typecheck = ci.split("\n  typecheck:\n")[1].split("\n  go-tests:\n")[0];
  const install = typecheck.indexOf("node scripts/npm-retry.mjs ci");
  assert.ok(install >= 0);
  for (const name of ["go-parity-audit", "go-emit-parity", "web-layout"]) {
    const file = `scripts/${name}.test.mjs`;
    assert.ok(typecheck.indexOf(file) > install, `${file} must run after npm ci`);
    assert.ok(!ci.slice(0, ci.indexOf("\n  format:\n")).includes(file), `${file} needs npm ci`);
  }
  const paths = readFileSync(path.join(root, ".github/ci-paths.yml"), "utf8").replaceAll("\r", "");
  const quality = paths.split("\nquality:\n")[1].split("\n\n")[0];
  assert.match(quality, /"internal\/\*\*\/\*\.go"/);
  assert.match(quality, /\bts\b/);
  assert.match(typecheck, /needs\.changes\.outputs\.quality/);
});

test("every workflow installs Go from go.mod", () => {
  for (const { name, source } of allWorkflows()) {
    const setupGo = [...source.matchAll(/uses: actions\/setup-go@[^\n]+\n(?: {8,}.*\n)*/g)];
    for (const block of setupGo) {
      assert.match(block[0], /go-version-file: go\.mod/, `${name} setup-go drift`);
      assert.doesNotMatch(block[0], /\bgo-version:/, `${name} hardcodes a Go version`);
    }
    assert.doesNotMatch(source, /\bGO_VERSION\b/, `${name} still defines GO_VERSION`);
  }
});

test("the Windows Go job uses the pinned Node toolchain before running shard scripts", () => {
  const ci = workflow("ci.yml");
  const jobStart = ci.indexOf("  go-tests-windows:\n");
  assert.ok(jobStart >= 0);
  const nextJob = ci.indexOf("\n  app-tests:\n", jobStart);
  const windowsJob = ci.slice(jobStart, nextJob < 0 ? undefined : nextJob);

  const setupNode = windowsJob.indexOf("uses: actions/setup-node@");
  const setupGo = windowsJob.indexOf("uses: actions/setup-go@");
  const projectNpm = windowsJob.indexOf("node scripts/project-npm.mjs --setup-ci");
  const runShard = windowsJob.indexOf("node scripts/go-server-shard.mjs");
  assert.ok(setupNode >= 0, "go-tests-windows is missing actions/setup-node");
  assert.ok(setupNode < runShard, "setup-node must run before the shard script");
  assert.match(windowsJob.slice(setupNode, setupGo), /node-version-file: \.node-version/);
  assert.ok(projectNpm > setupNode && projectNpm < runShard, "project npm must be selected");
  assert.ok(setupGo >= 0 && runShard > setupGo);
  assert.match(windowsJob, /go-version-file: go\.mod/);
});

test("the audit runner is exercised with real Go binaries on Linux and Windows", () => {
  const ci = workflow("ci.yml");
  for (const name of ["go-tests", "go-tests-windows"]) {
    const job = ci.split(`\n  ${name}:\n`)[1].split(/\n  [\w-]+:\n/)[0];
    const setup = job.indexOf("uses: actions/setup-go@");
    const run = job.indexOf("node --test scripts/audit-execution.fixture.mjs");
    assert.ok(setup >= 0 && run > setup, `${name} must exercise the audit after setup-go`);
    if (name === "go-tests-windows") {
      assert.match(job.slice(0, run).split("- name:").at(-1), /matrix\.shard == 'rest'/);
    }
  }
  const paths = readFileSync(path.join(root, ".github/ci-paths.yml"), "utf8").replaceAll("\r", "");
  const go = paths.split("\ngo:\n")[1].split("\n\n")[0];
  assert.match(go, /"scripts\/audit\*\.mjs"/);
  assert.match(go, /"scripts\/child-process-tree\.mjs"/);
});

test("Windows-only process fixtures are routed once through the Windows rest shard", () => {
  const fixtures = fixturesForPlatform("win32");
  assert.ok(fixtures.length > 0, "no Windows-only process fixtures are registered");
  const ci = workflow("ci.yml");
  const windowsStart = ci.indexOf("  go-tests-windows:\n");
  assert.ok(windowsStart >= 0, "ci.yml is missing go-tests-windows");
  const nextJob = ci.indexOf("\n  app-tests:\n", windowsStart);
  const windowsJob = ci.slice(windowsStart, nextJob < 0 ? undefined : nextJob);
  const ubuntuStart = ci.indexOf("  go-tests:\n");
  const ubuntuJob = ci.slice(ubuntuStart, ci.indexOf("\n  go-tests-linux-server:\n", ubuntuStart));
  const setupGo = windowsJob.indexOf("uses: actions/setup-go@");
  assert.ok(setupGo >= 0, "go-tests-windows is missing actions/setup-go");

  for (const fixture of fixtures) {
    const escaped = fixture.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const routes = [
      ...windowsJob.matchAll(new RegExp(`node --test [^\\n]*\\b${escaped}\\b[^\\n]*`, "g")),
    ];
    assert.equal(
      routes.length,
      1,
      `${fixture} must be explicitly routed once by go-tests-windows, not skipped in shared tests`,
    );
    const run = routes[0].index;
    assert.ok(run > setupGo, `${fixture} must run after setup-go`);
    assert.match(
      windowsJob.slice(0, run).split("- name:").at(-1),
      /matrix\.shard == 'rest'/,
      `${fixture} must run in the Windows rest shard`,
    );
    assert.doesNotMatch(ubuntuJob, new RegExp(escaped), `${fixture} must not run on Ubuntu`);
    assert.ok(existsSync(path.join(root, fixture)), `${fixture} fixture file is missing`);
  }

  const paths = readFileSync(path.join(root, ".github/ci-paths.yml"), "utf8").replaceAll("\r", "");
  const go = paths.split("\ngo:\n")[1].split("\n\n")[0];
  for (const fixture of fixtures) {
    assert.ok(go.includes(`"${fixture}"`), `${fixture} must trigger the Windows Go route`);
  }
  for (const related of [
    "scripts/owned-process-windows/**",
    "scripts/platform-fixtures.mjs",
    "scripts/process-fixture.mjs",
    "scripts/verify-parity*.mjs",
  ]) {
    assert.ok(go.includes(`"${related}"`), `${related} must trigger the Windows Go route`);
  }

  for (const shared of ["scripts/audit.test.mjs", "scripts/verify-parity.test.mjs"]) {
    const source = readFileSync(path.join(root, shared), "utf8").replaceAll("\r", "");
    assert.doesNotMatch(
      source,
      /skip:\s*process\.platform\s*!==\s*["']win32["']/,
      `${shared} must not hide Windows regressions behind a skip`,
    );
  }
});

test("CI test steps do not inject provider credentials", () => {
  const ci = workflow("ci.yml");
  for (const secret of ["CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "OPENROUTER_API_KEY"]) {
    assert.doesNotMatch(
      ci,
      new RegExp(`\\b${secret}\\b`),
      `ci.yml test steps should not inject ${secret}`,
    );
  }
  for (const { name, source } of allWorkflows()) {
    assert.doesNotMatch(
      source,
      /secrets\.(?:CLAUDE_CODE_OAUTH_TOKEN|OPENAI_API_KEY|OPENROUTER_API_KEY)/,
      `${name} injects a provider credential`,
    );
  }
});
