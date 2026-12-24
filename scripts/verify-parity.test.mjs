import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  createCommandInvocation,
  createVerificationSteps,
  parseArgs,
  resolveExecutable,
  runVerificationCommand,
  runVerificationSteps,
  selectSteps,
} from "./verify-parity.mjs";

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

const TRICKY_ARGS = [
  "two words",
  "a&b",
  "c|d",
  "e>f",
  "g<f",
  "h^i",
  "j%PATH%k",
  'l"m',
  "trail\\",
  "end\\\\",
  "",
  "~!@#$%^&*()",
  "中文 参数",
  "a'b",
  "--workspace=@bytetrue/web",
  "e2e/browser/pair-or-invite.spec.ts",
  "x & echo injected > injected.txt",
];

async function withTempDir(prefix, run) {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  try {
    return await run(dir);
  } finally {
    rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 50 });
  }
}

function writeReflectScript(dir) {
  const script = join(dir, "reflect.cjs");
  writeFileSync(
    script,
    `const fs = require("node:fs");
fs.writeFileSync(process.env.B5_REFLECT_OUT, JSON.stringify(process.argv.slice(2)));
process.exit(Number(process.env.B5_EXIT ?? 0));
`,
  );
  return script;
}

function writeBatchReflect(dir) {
  const script = writeReflectScript(dir);
  const scriptName = script.slice(script.lastIndexOf("\\") + 1);
  const batch = join(dir, "reflect.cmd");
  writeFileSync(batch, `@echo off\r\n"${process.execPath}" "%~dp0${scriptName}" %*\r\n`);
  return batch;
}

test("Win32 npm resolves to a quoted batch invocation without concatenating argument text", () => {
  assert.equal(resolveExecutable("npm", "win32"), "npm.cmd");
  assert.equal(resolveExecutable("npm", "linux"), "npm");
  assert.equal(resolveExecutable("node", "win32"), process.execPath);

  const invocation = createCommandInvocation(
    "C:\\tools\\npm.cmd",
    ["run", "two words", "a&b", "%PATH%"],
    {
      platform: "win32",
      cwd: "C:\\work",
      env: {
        ComSpec: "C:\\Windows\\System32\\cmd.exe",
        SystemRoot: "C:\\Windows",
      },
    },
  );
  assert.equal(invocation.command, "C:\\Windows\\System32\\cmd.exe");
  assert.deepEqual(invocation.args.slice(0, 5), ["/d", "/e:ON", "/v:OFF", "/s", "/c"]);
  assert.equal(
    invocation.args[5],
    '""%BYSPACE_VERIFY_COMMAND%" %BYSPACE_VERIFY_ARG_0% %BYSPACE_VERIFY_ARG_1% %BYSPACE_VERIFY_ARG_2% %BYSPACE_VERIFY_ARG_3%"',
  );
  assert.ok(
    !invocation.args[5].includes("a&b"),
    "argument text must not be spliced into the shell line",
  );
  assert.ok(
    !invocation.args[5].includes("%PATH%"),
    "argument variables must not be expanded by cmd",
  );
  assert.equal(invocation.env.BYSPACE_VERIFY_COMMAND, "C:\\tools\\npm.cmd");
  assert.equal(invocation.env.BYSPACE_VERIFY_ARG_0, '"run"');
  assert.equal(invocation.env.BYSPACE_VERIFY_ARG_1, '"two words"');
  assert.equal(invocation.env.BYSPACE_VERIFY_ARG_2, '"a&b"');
  assert.equal(invocation.env.BYSPACE_VERIFY_ARG_3, '"%PATH%"');
  assert.equal(invocation.options.windowsVerbatimArguments, true);

  assert.throws(
    () =>
      createCommandInvocation("C:\\tools\\npm.cmd", ["bad\narg"], {
        platform: "win32",
        cwd: "C:\\work",
        env: { ComSpec: "C:\\Windows\\System32\\cmd.exe" },
      }),
    /newline|NUL/i,
  );
  assert.throws(
    () =>
      createCommandInvocation('C:\\tools\\bad"path.cmd', ["ok"], {
        platform: "win32",
        cwd: "C:\\work",
        env: { ComSpec: "C:\\Windows\\System32\\cmd.exe" },
      }),
    /quote|unsafe/i,
  );
});

test("the command adapter preserves arguments and exit status through a real subprocess", async () => {
  await withTempDir("b5 generic adapter ", async (dir) => {
    const reflect = writeReflectScript(dir);
    const out = join(dir, "reflect.json");
    const result = await runVerificationCommand(
      { command: process.execPath, args: [reflect, ...TRICKY_ARGS] },
      { cwd: dir, env: { ...process.env, B5_REFLECT_OUT: out }, stdio: "ignore" },
    );
    assert.equal(result.ok, true);
    assert.equal(result.status, 0);
    assert.equal(result.signal, null);
    assert.deepEqual(JSON.parse(readFileSync(out, "utf8")), TRICKY_ARGS);
    assert.equal(existsSync(join(dir, "injected.txt")), false);

    const failed = await runVerificationCommand(
      { command: process.execPath, args: ["-e", "process.exit(7)"] },
      { cwd: dir, env: process.env, stdio: "ignore" },
    );
    assert.equal(failed.ok, false);
    assert.equal(failed.status, 7);
    assert.equal(failed.signal, null);
  });
});

test("runVerificationCommand distinguishes launch failures from a target that exits 1", async () => {
  await withTempDir("b5 launch failure ", async (dir) => {
    const missingCommand = `byspace-missing-command-${process.pid}-${Date.now()}`;
    const missing = await runVerificationCommand(
      { command: missingCommand, args: [] },
      { cwd: dir, env: process.env, stdio: "ignore" },
    );
    assert.equal(missing.ok, false);
    assert.equal(missing.status, null);
    assert.equal(missing.aborted, false);
    assert.equal(missing.interruption, null);
    assert.ok(missing.error instanceof Error);
    assert.ok(missing.error.message.includes(missingCommand), missing.error.message);

    const genuine = await runVerificationCommand(
      {
        command: process.execPath,
        args: ["-e", `process.stderr.write("owned-process: launch fake\\n"); process.exit(1);`],
      },
      { cwd: dir, env: process.env, stdio: "ignore" },
    );
    assert.equal(genuine.ok, false);
    assert.equal(genuine.status, 1);
    assert.equal(genuine.error, null);
    assert.equal(genuine.signal, null);
    assert.equal(genuine.aborted, false);
    assert.equal(genuine.interruption, null);

    const errors = [];
    const outcome = await runVerificationSteps(
      [
        { name: "missing", command: missingCommand, args: [] },
        { name: "fake", command: process.execPath, args: ["-e", "process.exit(1)"] },
      ],
      {
        keepGoing: true,
        cwd: dir,
        env: process.env,
        stdio: "ignore",
        log: () => {},
        errorLog: (line) => errors.push(line),
      },
    );
    assert.equal(outcome.exitCode, 1);
    assert.match(errors.join("\n"), /✗ missing failed \(could not start: .+\)/);
    assert.match(errors.join("\n"), /✗ fake failed \(exit 1\)/);
  });
});

test(
  "parity reports a synchronous Windows helper build failure as could not start",
  { skip: process.platform !== "win32", timeout: 30_000 },
  async () => {
    await withTempDir("b5 build failure ", async (dir) => {
      const out = join(dir, "result.json");
      const driver = join(dir, "driver.mjs");
      const moduleUrl = new URL("./verify-parity.mjs", import.meta.url).href;
      writeFileSync(
        driver,
        `import { writeFileSync } from "node:fs";
import { runVerificationSteps } from ${JSON.stringify(moduleUrl)};
const errors = [];
const outcome = await runVerificationSteps(
  [{ name: "build-error", command: process.execPath, args: ["-e", "process.exit(0)"] }],
  {
    cwd: process.env.B5_DRIVER_DIR,
    env: process.env,
    stdio: "ignore",
    log: () => {},
    errorLog: (line) => errors.push(line),
  },
);
writeFileSync(process.env.B5_BUILD_ERROR_OUT, JSON.stringify({ exitCode: outcome.exitCode, errors }));
`,
      );
      const child = spawnSync(process.execPath, [driver], {
        cwd: dir,
        env: {
          ...process.env,
          GOFLAGS: "-not-a-valid-flag",
          B5_BUILD_ERROR_OUT: out,
          B5_DRIVER_DIR: dir,
        },
        encoding: "utf8",
        timeout: 20_000,
        windowsHide: true,
      });
      assert.equal(child.status, 0, child.stdout + child.stderr);
      const result = JSON.parse(readFileSync(out, "utf8"));
      assert.equal(result.exitCode, 1);
      assert.match(
        result.errors.join("\n"),
        /✗ build-error failed \(could not start: Could not build the Windows owned-process helper/,
      );
    });
  },
);

test(
  "Win32 batch adapter reflects arguments, exit status and cwd through cmd.exe",
  { skip: process.platform !== "win32" },
  async () => {
    await withTempDir("b5 batch & cmd ", async (dir) => {
      const batch = writeBatchReflect(dir);
      const out = join(dir, "reflect.json");
      const result = await runVerificationCommand(
        { command: batch, args: TRICKY_ARGS },
        { cwd: dir, env: { ...process.env, B5_REFLECT_OUT: out }, stdio: "ignore" },
      );
      assert.equal(result.ok, true);
      assert.equal(result.status, 0);
      assert.equal(result.signal, null);
      assert.deepEqual(JSON.parse(readFileSync(out, "utf8")), TRICKY_ARGS);
      assert.equal(existsSync(join(dir, "injected.txt")), false);

      const failed = await runVerificationCommand(
        { command: batch, args: ["fail"] },
        { cwd: dir, env: { ...process.env, B5_REFLECT_OUT: out, B5_EXIT: "7" }, stdio: "ignore" },
      );
      // The fixture exits with the requested status when B5_EXIT is set.
      assert.equal(failed.status, 7);
      assert.equal(failed.ok, false);
    });
  },
);

test("runs npm script arguments and exit status through the platform command adapter (npm.cmd on Windows)", async () => {
  await withTempDir("b5 verify npm ", async (dir) => {
    const rootManifest = JSON.parse(readFileSync(join(repoRoot, "package.json"), "utf8"));
    writeFileSync(
      join(dir, "package.json"),
      JSON.stringify({
        name: "byspace-verify-probe",
        version: "1.0.0",
        private: true,
        packageManager: rootManifest.packageManager,
        scripts: {
          reflect: "node reflect.cjs",
          fail: "node fail.cjs",
        },
      }),
    );
    writeFileSync(
      join(dir, "reflect.cjs"),
      `const fs = require("node:fs");\nfs.writeFileSync(process.env.B5_REFLECT_OUT, JSON.stringify(process.argv.slice(2)));\n`,
    );
    writeFileSync(join(dir, "fail.cjs"), "process.exit(7);\n");
    const userConfig = join(dir, ".npmrc");
    writeFileSync(userConfig, "");
    const out = join(dir, "npm-reflect.json");
    const env = {
      ...process.env,
      B5_REFLECT_OUT: out,
      NO_UPDATE_NOTIFIER: "1",
      npm_config_audit: "false",
      npm_config_cache: join(dir, ".npm-cache"),
      npm_config_fund: "false",
      npm_config_update_notifier: "false",
      npm_config_userconfig: userConfig,
    };

    const result = await runVerificationCommand(
      { command: "npm", args: ["run", "--silent", "reflect", "--", ...TRICKY_ARGS] },
      { cwd: dir, env, stdio: "ignore" },
    );
    assert.equal(result.ok, true);
    assert.equal(result.status, 0);
    assert.deepEqual(JSON.parse(readFileSync(out, "utf8")), TRICKY_ARGS);
    assert.equal(existsSync(join(dir, "injected.txt")), false);

    const failed = await runVerificationCommand(
      { command: "npm", args: ["run", "--silent", "fail"] },
      { cwd: dir, env, stdio: "ignore" },
    );
    assert.equal(failed.ok, false);
    assert.equal(failed.status, 7);
  });
});

test("runVerificationSteps reports exit status and stops at the first failed step", async () => {
  await withTempDir("b5 steps fail ", async (dir) => {
    const later = join(dir, "later.txt");
    const logs = [];
    const errors = [];
    const outcome = await runVerificationSteps(
      [
        { name: "ok", command: process.execPath, args: ["-e", "process.exit(0)"] },
        { name: "fail", command: process.execPath, args: ["-e", "process.exit(7)"] },
        {
          name: "later",
          command: process.execPath,
          args: ["-e", `require("node:fs").writeFileSync(${JSON.stringify(later)}, "ran")`],
        },
      ],
      {
        cwd: dir,
        env: process.env,
        stdio: "ignore",
        log: (line) => logs.push(line),
        errorLog: (line) => errors.push(line),
      },
    );
    assert.equal(outcome.exitCode, 1);
    assert.deepEqual(
      outcome.results.map((result) => ({ name: result.name, ok: result.ok })),
      [
        { name: "ok", ok: true },
        { name: "fail", ok: false },
      ],
    );
    assert.equal(existsSync(later), false);
    assert.match(errors.join("\n"), /✗ fail failed \(exit 7\)/);
    assert.match(logs.join("\n"), /\(1 step\(s\) skipped after failure\)/);
  });
});

test("runVerificationSteps with keepGoing runs remaining steps and still exits non-zero", async () => {
  await withTempDir("b5 steps keep-going ", async (dir) => {
    const later = join(dir, "later.txt");
    const logs = [];
    const errors = [];
    const outcome = await runVerificationSteps(
      [
        { name: "fail", command: process.execPath, args: ["-e", "process.exit(5)"] },
        {
          name: "later",
          command: process.execPath,
          args: ["-e", `require("node:fs").writeFileSync(${JSON.stringify(later)}, "ran")`],
        },
      ],
      {
        keepGoing: true,
        cwd: dir,
        env: process.env,
        stdio: "ignore",
        log: (line) => logs.push(line),
        errorLog: (line) => errors.push(line),
      },
    );
    assert.equal(outcome.exitCode, 1);
    assert.deepEqual(
      outcome.results.map((result) => ({ name: result.name, ok: result.ok })),
      [
        { name: "fail", ok: false },
        { name: "later", ok: true },
      ],
    );
    assert.equal(readFileSync(later, "utf8"), "ran");
    assert.match(errors.join("\n"), /✗ fail failed \(exit 5\)/);
    assert.match(logs.join("\n"), /✓ later/);
  });
});

test("runVerificationSteps returns zero after every step succeeds", async () => {
  await withTempDir("b5 steps pass ", async (dir) => {
    const logs = [];
    const outcome = await runVerificationSteps(
      [{ name: "ok", command: process.execPath, args: ["-e", "process.exit(0)"] }],
      {
        cwd: dir,
        env: process.env,
        stdio: "ignore",
        log: (line) => logs.push(line),
        errorLog: () => {},
      },
    );
    assert.equal(outcome.exitCode, 0);
    assert.equal(outcome.interrupted, null);
    assert.deepEqual(
      outcome.results.map((result) => ({ name: result.name, ok: result.ok })),
      [{ name: "ok", ok: true }],
    );
    assert.match(logs.join("\n"), /✓ ok/);
  });
});

function writeSleeperFixtures(dir) {
  const grandchild = join(dir, "grandchild.cjs");
  writeFileSync(
    grandchild,
    `setInterval(() => {}, 1000);\nsetTimeout(() => process.exit(0), 6000);\n`,
  );
  const sleeper = join(dir, "sleeper.cjs");
  writeFileSync(
    sleeper,
    `const { spawn } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const child = spawn(process.execPath, [path.join(__dirname, "grandchild.cjs")], { stdio: "ignore" });
fs.writeFileSync(process.env.B5_MARKER, JSON.stringify({ pid: process.pid, childPid: child.pid }));
setInterval(() => {}, 1000);
setTimeout(() => process.exit(0), 6000);
`,
  );
  const marker = join(dir, "started.json");
  const batch = join(dir, "sleeper.cmd");
  writeFileSync(batch, `@echo off\r\n"${process.execPath}" "%~dp0sleeper.cjs" %*\r\n`);
  return { sleeper, batch, marker };
}

async function waitForJsonFile(file, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (!existsSync(file)) {
    if (Date.now() > deadline) throw new Error(`Timed out waiting for ${file}`);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  return JSON.parse(readFileSync(file, "utf8"));
}

function processExists(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    if (error.code === "ESRCH") return false;
    throw error;
  }
}

function processCommandLine(pid) {
  if (process.platform === "win32") {
    const script = `$p = Get-CimInstance Win32_Process -Filter "ProcessId=${Math.trunc(pid)}"; if ($p -and $p.CommandLine) { [Console]::Out.Write($p.CommandLine) }`;
    const result = spawnSync("powershell", ["-NoProfile", "-Command", script], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
      windowsHide: true,
    });
    return result.status === 0 ? result.stdout : "";
  }
  const result = spawnSync("ps", ["-p", String(pid), "-o", "command="], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "ignore"],
  });
  return result.status === 0 ? result.stdout : "";
}

function killOwnedProcess(pid, marker) {
  if (!processExists(pid)) return;
  if (!processCommandLine(pid).includes(marker)) return;
  if (process.platform === "win32") {
    spawnSync(
      "powershell",
      [
        "-NoProfile",
        "-Command",
        "Stop-Process -Id ${Math.trunc(pid)} -Force -ErrorAction SilentlyContinue",
      ],
      { stdio: "ignore", windowsHide: true },
    );
  } else {
    try {
      process.kill(pid, "SIGKILL");
    } catch {
      // already gone
    }
  }
}

async function waitForProcessExit(pid, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (processExists(pid)) {
    if (Date.now() > deadline) assert.fail(`process ${pid} survived interruption`);
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
}

async function settleWithin(promise, timeoutMs, message) {
  let timer;
  try {
    return await Promise.race([
      promise,
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error(message)), timeoutMs);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

test(
  "runVerificationSteps aborts the active process tree and skips remaining steps",
  { timeout: 15000 },
  async () => {
    await withTempDir("b5 abort steps ", async (dir) => {
      const { sleeper, marker } = writeSleeperFixtures(dir);
      const later = join(dir, "later.txt");
      const controller = new AbortController();
      const errors = [];
      const run = runVerificationSteps(
        [
          { name: "sleep", command: process.execPath, args: [sleeper] },
          {
            name: "later",
            command: process.execPath,
            args: ["-e", `require("node:fs").writeFileSync(${JSON.stringify(later)}, "ran")`],
          },
        ],
        {
          signal: controller.signal,
          cwd: dir,
          env: { ...process.env, B5_MARKER: marker },
          stdio: "ignore",
          log: () => {},
          errorLog: (line) => errors.push(line),
        },
      );
      const started = await waitForJsonFile(marker);
      controller.abort("SIGINT");
      const outcome = await run;
      assert.equal(outcome.exitCode, 130);
      assert.equal(outcome.interrupted, "SIGINT");
      assert.deepEqual(
        outcome.results.map((result) => ({ name: result.name, ok: result.ok })),
        [{ name: "sleep", ok: false }],
      );
      assert.match(errors.join("\n"), /✗ sleep interrupted \(SIGINT\)/);
      assert.equal(existsSync(later), false);
      await waitForProcessExit(started.pid);
      await waitForProcessExit(started.childPid);
    });
  },
);

test(
  "runVerificationCommand bounds cleanup of lingering Windows descendants after the root exits",
  { skip: process.platform !== "win32", timeout: 20_000 },
  async () => {
    await withTempDir("b5 linger ", async (dir) => {
      const startedFile = join(dir, "descendant.started.json");
      const descendant = join(dir, "descendant.cjs");
      writeFileSync(
        descendant,
        `const fs = require("node:fs");
fs.writeFileSync(${JSON.stringify(startedFile)}, JSON.stringify({ pid: process.pid }));
setInterval(() => {}, 1000);
`,
      );
      const rootScript = join(dir, "root.cjs");
      writeFileSync(
        rootScript,
        `const { spawn } = require("node:child_process");
const fs = require("node:fs");
spawn(process.execPath, [${JSON.stringify(descendant)}], { stdio: "ignore", detached: true });
const startedFile = ${JSON.stringify(startedFile)};
const deadline = Date.now() + 5000;
const timer = setInterval(() => {
  if (fs.existsSync(startedFile)) {
    clearInterval(timer);
    process.exit(0);
  }
  if (Date.now() > deadline) {
    clearInterval(timer);
    process.exit(3);
  }
}, 10);
`,
      );
      const running = runVerificationCommand(
        { command: process.execPath, args: [rootScript] },
        { cwd: dir, env: process.env, stdio: "ignore" },
      );
      const started = await waitForJsonFile(startedFile);
      try {
        const result = await settleWithin(
          running,
          8000,
          "verification command with a lingering Windows descendant never settled",
        );
        assert.equal(result.ok, true);
        assert.equal(result.status, 0);
        assert.equal(result.error, null);
        assert.equal(result.aborted, false);
        await waitForProcessExit(started.pid);
      } finally {
        killOwnedProcess(started.pid, descendant);
      }
    });
  },
);

test(
  "parity reports Windows helper cleanup failures as cleanup failures, not launch failures",
  { skip: process.platform !== "win32", timeout: 30_000 },
  async () => {
    await withTempDir("b5 cleanup error ", async (dir) => {
      const rootScript = join(dir, "root.cjs");
      writeFileSync(
        rootScript,
        `const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const ps = '$p = Get-CimInstance Win32_Process -Filter "ProcessId=' + process.ppid + '"; [Console]::Out.Write($p.CommandLine)';
const commandLine = execFileSync("powershell", ["-NoProfile", "-Command", ps], { encoding: "utf8" });
const marker = "--root-status ";
const start = commandLine.indexOf(marker);
if (start < 0) process.exit(4);
const rest = commandLine.slice(start + marker.length);
const match = rest.match(/^"([^"]+)"|^(\\S+)/);
const rootStatusPath = match[1] || match[2];
fs.mkdirSync(rootStatusPath, { recursive: true });
process.exit(0);
`,
      );
      const result = await runVerificationCommand(
        { command: process.execPath, args: [rootScript] },
        { cwd: dir, env: process.env, stdio: "ignore" },
      );
      assert.equal(result.ok, false);
      assert.equal(result.status, null);
      assert.equal(result.error, null);
      assert.equal(result.aborted, false);
      assert.ok(result.cleanupError instanceof Error);
      assert.match(result.cleanupError.message, /publish root status|write root status/);
      const errors = [];
      const outcome = await runVerificationSteps(
        [{ name: "cleanup-error", command: process.execPath, args: [rootScript] }],
        {
          cwd: dir,
          env: process.env,
          stdio: "ignore",
          log: () => {},
          errorLog: (line) => errors.push(line),
        },
      );
      assert.equal(outcome.exitCode, 1);
      assert.match(errors.join("\n"), /✗ cleanup-error failed \(cleanup failed: .*root status/);
      assert.doesNotMatch(errors.join("\n"), /could not start/);
    });
  },
);

test(
  "Win32 batch interruption kills cmd.exe and its descendant process tree",
  { skip: process.platform !== "win32", timeout: 15000 },
  async () => {
    await withTempDir("b5 abort batch ", async (dir) => {
      const { batch, marker } = writeSleeperFixtures(dir);
      const controller = new AbortController();
      const run = runVerificationCommand(
        { command: batch, args: [] },
        {
          signal: controller.signal,
          cwd: dir,
          env: { ...process.env, B5_MARKER: marker },
          stdio: "ignore",
        },
      );
      const started = await waitForJsonFile(marker);
      controller.abort("SIGTERM");
      const result = await run;
      assert.equal(result.ok, false);
      assert.equal(result.aborted, true);
      assert.equal(result.interruption, "SIGTERM");
      await waitForProcessExit(started.pid);
      await waitForProcessExit(started.childPid);
    });
  },
);

test(
  "runCli handles SIGINT during a real subprocess step and returns the interruption code",
  { timeout: 20000 },
  async () => {
    await withTempDir("b5 abort cli ", async (dir) => {
      const { sleeper, marker } = writeSleeperFixtures(dir);
      const later = join(dir, "later.txt");
      const driver = join(dir, "driver.mjs");
      const moduleUrl = new URL("./verify-parity.mjs", import.meta.url).href;
      writeFileSync(
        driver,
        `import { existsSync } from "node:fs";
import { runCli } from ${JSON.stringify(moduleUrl)};
const marker = process.env.B5_MARKER;
const watchdog = setTimeout(() => process.exit(99), 12000);
const poll = setInterval(() => {
  if (!existsSync(marker)) return;
  clearInterval(poll);
  process.emit("SIGINT");
}, 20);
process.exitCode = await runCli({
  argv: [],
  steps: [
    { name: "sleep", command: process.execPath, args: [process.env.B5_SLEEPER] },
    { name: "later", command: process.execPath, args: ["-e", "require('node:fs').writeFileSync(process.env.B5_LATER, 'ran')"] },
  ],
  cwd: process.env.B5_DIR,
  env: process.env,
  stdio: "ignore",
  log: () => {},
  errorLog: () => {},
});
clearInterval(poll);
clearTimeout(watchdog);
`,
      );
      const child = spawnSync(process.execPath, [driver], {
        cwd: dir,
        env: {
          ...process.env,
          B5_DIR: dir,
          B5_MARKER: marker,
          B5_LATER: later,
          B5_SLEEPER: sleeper,
        },
        encoding: "utf8",
        timeout: 15000,
      });
      assert.equal(child.status, 130, child.stdout + child.stderr);
      assert.equal(existsSync(later), false);
      const started = await waitForJsonFile(marker);
      await waitForProcessExit(started.pid);
      await waitForProcessExit(started.childPid);
    });
  },
);
