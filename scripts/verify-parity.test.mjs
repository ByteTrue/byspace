import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { createVerificationSteps, parseArgs, selectSteps } from "./verify-parity.mjs";

const repoRoot = fileURLToPath(new URL("..", import.meta.url));

test("verification gate includes every static, guard, targeted and pairing E2E step", () => {
  const steps = createVerificationSteps(repoRoot);
  const names = new Set(steps.map((step) => step.name));
  for (const required of [
    "Go build",
    "Typecheck",
    "Lint",
    "Format check",
    "Go protocol parity audit",
    "Go outbound emit audit",
    "Repo guards",
    "Targeted Go server suite",
    "Web unit tests",
    "Web browser tests",
    "Pairing E2E specs",
  ]) {
    assert.ok(names.has(required), `missing verification step: ${required}`);
  }
  const webBuildIndex = steps.findIndex((step) => step.name === "Web build");
  const daemonBinaryIndex = steps.findIndex((step) => step.name === "Daemon binary");
  assert.ok(webBuildIndex >= 0, "missing Web build step");
  assert.ok(daemonBinaryIndex >= 0, "missing Daemon binary step");
  assert.ok(
    webBuildIndex < daemonBinaryIndex,
    "Web build must embed the daemon web UI before the daemon binary is compiled",
  );
  assert.deepEqual(steps[webBuildIndex].args, ["run", "build:daemon-web-ui"]);

  const e2e = steps.find((step) => step.name === "Pairing E2E specs");
  assert.ok(e2e);
  for (const spec of [
    "e2e/browser/host-password-refusal.spec.ts",
    "e2e/browser/daemon-password-management.spec.ts",
    "e2e/browser/local-web-password.spec.ts",
    "e2e/browser/device-auth.spec.ts",
    "e2e/browser/pair-or-invite.spec.ts",
  ]) {
    assert.ok(e2e.args.includes(spec), `missing pairing E2E spec: ${spec}`);
    assert.ok(existsSync(join(repoRoot, "web", spec)), `spec file missing: ${spec}`);
  }
});

test("--only filters steps and --list prints the selected commands", () => {
  const options = parseArgs(["--list", "--only", "audit"]);
  const selected = selectSteps(createVerificationSteps(repoRoot), options);
  assert.deepEqual(
    selected.map((step) => step.name),
    ["Go protocol parity audit", "Go outbound emit audit"],
  );
  const result = spawnSync(
    process.execPath,
    [join(repoRoot, "scripts/verify-parity.mjs"), "--list", "--only", "audit"],
    { cwd: repoRoot, encoding: "utf8" },
  );
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /Go protocol parity audit: npm run audit:go-parity/);
  assert.match(result.stdout, /Go outbound emit audit: npm run audit:emit/);
});
