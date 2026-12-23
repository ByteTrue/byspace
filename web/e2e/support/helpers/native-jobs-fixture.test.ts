import { spawn, type ChildProcess } from "node:child_process";
import { constants as fsConstants } from "node:fs";
import { chmod, mkdir, mkdtemp, rm, stat, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  OwnedFixtureProcess,
  assertSafeArgv,
  disposeNativeJobsFixture,
  parseNativeJobsFixture,
  requiredFixtureAccessMode,
  resolveFixtureFile,
  waitForNativeJobsReady,
} from "./native-jobs-fixture";

const tempDirs: string[] = [];
const spareChildren: ChildProcess[] = [];

async function tempDir(): Promise<string> {
  const dir = await mkdtemp(path.join(os.tmpdir(), "native-jobs-fixture-unit-"));
  tempDirs.push(dir);
  return dir;
}

function stayAlive(): ChildProcess {
  const child = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], {
    stdio: "pipe",
  });
  spareChildren.push(child);
  return child;
}

function killSpare(child: ChildProcess): void {
  if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL");
}

afterEach(async () => {
  for (const child of spareChildren.splice(0)) killSpare(child);
  for (const dir of tempDirs.splice(0)) {
    await rm(dir, { recursive: true, force: true });
  }
});

describe("fixture preflight", () => {
  it("requires R_OK for files and adds X_OK only for executables on platforms with execute bits", () => {
    expect(requiredFixtureAccessMode(false, "linux")).toBe(fsConstants.R_OK);
    expect(requiredFixtureAccessMode(false, "win32")).toBe(fsConstants.R_OK);
    expect(requiredFixtureAccessMode(true, "linux")).toBe(fsConstants.R_OK | fsConstants.X_OK);
    expect(requiredFixtureAccessMode(true, "darwin")).toBe(fsConstants.R_OK | fsConstants.X_OK);
    expect(requiredFixtureAccessMode(true, "win32")).toBe(fsConstants.R_OK);
  });

  it("rejects missing, relative, NUL, directory, and unreadable fixture paths", async () => {
    const dir = await tempDir();
    const readable = path.join(dir, "index.html");
    await writeFile(readable, "<html></html>");
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_BROWSER_INDEX", {
        env: {},
      }),
    ).rejects.toThrow(/explicit absolute fixture file/);
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_BROWSER_INDEX", {
        env: { BYSPACE_NATIVE_JOBS_BROWSER_INDEX: "relative/index.html" },
      }),
    ).rejects.toThrow(/explicit absolute fixture file/);
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_BROWSER_INDEX", {
        env: { BYSPACE_NATIVE_JOBS_BROWSER_INDEX: `${readable}\0` },
      }),
    ).rejects.toThrow(/explicit absolute fixture file/);
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_BROWSER_INDEX", {
        env: { BYSPACE_NATIVE_JOBS_BROWSER_INDEX: dir },
      }),
    ).rejects.toThrow(/regular fixture file/);
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_BROWSER_INDEX", {
        env: { BYSPACE_NATIVE_JOBS_BROWSER_INDEX: readable },
      }),
    ).resolves.toBe(readable);
  });

  it("requires execute access for the binary where the platform supports it", async () => {
    if (process.platform === "win32") return;
    const dir = await tempDir();
    const binary = path.join(dir, "fixture");
    await writeFile(binary, "#!/bin/sh\n");
    await chmod(binary, 0o600);
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_TEST_BINARY", {
        executable: true,
        env: { BYSPACE_NATIVE_JOBS_TEST_BINARY: binary },
      }),
    ).rejects.toThrow(/readable executable file/);
    await chmod(binary, 0o755);
    await expect(
      resolveFixtureFile("BYSPACE_NATIVE_JOBS_TEST_BINARY", {
        executable: true,
        env: { BYSPACE_NATIVE_JOBS_TEST_BINARY: binary },
      }),
    ).resolves.toBe(binary);
  });

  it("rejects blank argv entries and NUL bytes, including argv[0]", () => {
    expect(() => assertSafeArgv([])).toThrow(/must not be empty/);
    expect(() => assertSafeArgv(["/bin/fixture", "-test.parallel=1"])).not.toThrow();
    expect(() => assertSafeArgv(["/bin/fixture", "   "])).toThrow(/non-blank/);
    expect(() => assertSafeArgv(["/bin/fixture", ""])).toThrow(/non-blank/);
    expect(() => assertSafeArgv(["/bin/fixture", "bad\0arg"])).toThrow(/NUL/);
    expect(() => assertSafeArgv(["/bin/fix\0ture", "-test.parallel=1"])).toThrow(/NUL/);
  });
});

describe("ready fixture validation", () => {
  it("returns a typed fixture only for the exact loopback shape", () => {
    const fixture = parseNativeJobsFixture(
      JSON.stringify({
        url: "http://127.0.0.1:45678",
        serverId: "srv_1",
        agentId: "native-jobs-http",
        workspaceId: "ws_1",
      }),
    );
    expect(fixture).toEqual({
      url: "http://127.0.0.1:45678",
      serverId: "srv_1",
      agentId: "native-jobs-http",
      workspaceId: "ws_1",
    });
  });

  it.each([
    ["invalid JSON", "{"],
    ["missing field", JSON.stringify({ url: "http://127.0.0.1:1", serverId: "s", agentId: "a" })],
    [
      "blank id",
      JSON.stringify({
        url: "http://127.0.0.1:1",
        serverId: " ",
        agentId: "a",
        workspaceId: "w",
      }),
    ],
    [
      "wrong type",
      JSON.stringify({
        url: "http://127.0.0.1:1",
        serverId: 7,
        agentId: "a",
        workspaceId: "w",
      }),
    ],
    [
      "non-loopback host",
      JSON.stringify({
        url: "http://localhost:1",
        serverId: "s",
        agentId: "a",
        workspaceId: "w",
      }),
    ],
    [
      "non-http URL",
      JSON.stringify({
        url: "https://127.0.0.1:1",
        serverId: "s",
        agentId: "a",
        workspaceId: "w",
      }),
    ],
    [
      "URL with a path",
      JSON.stringify({
        url: "http://127.0.0.1:1/extra",
        serverId: "s",
        agentId: "a",
        workspaceId: "w",
      }),
    ],
    [
      "extra field",
      JSON.stringify({
        url: "http://127.0.0.1:1",
        serverId: "s",
        agentId: "a",
        workspaceId: "w",
        extra: true,
      }),
    ],
  ])("rejects %s", (_name, raw) => {
    expect(() => parseNativeJobsFixture(raw)).toThrow();
  });
});

describe("owned fixture lifecycle", () => {
  it("reads a valid ready file from a running owned process", async () => {
    const dir = await tempDir();
    const readyFile = path.join(dir, "ready.json");
    await writeFile(
      readyFile,
      JSON.stringify({
        url: "http://127.0.0.1:45679",
        serverId: "srv_1",
        agentId: "native-jobs-http",
        workspaceId: "ws_1",
      }),
    );
    const owned = new OwnedFixtureProcess(stayAlive());
    try {
      const fixture = await waitForNativeJobsReady({
        readyFile,
        process: owned,
        timeoutMs: 1_000,
        pollIntervalMs: 10,
      });
      expect(fixture.url).toBe("http://127.0.0.1:45679");
    } finally {
      await disposeNativeJobsFixture(owned, dir, { stopTimeoutMs: 50, killTimeoutMs: 3_000 });
    }
  });

  it("bounds the ready wait and captures direct diagnostic output on timeout", async () => {
    const dir = await tempDir();
    const readyFile = path.join(dir, "missing-ready.json");
    const child = spawn(
      process.execPath,
      ["-e", "process.stdout.write('direct fixture diagnostic\\n'); setInterval(() => {}, 1000)"],
      { stdio: "pipe" },
    );
    spareChildren.push(child);
    const owned = new OwnedFixtureProcess(child);
    try {
      let message = "";
      try {
        await waitForNativeJobsReady({
          readyFile,
          process: owned,
          timeoutMs: 120,
          pollIntervalMs: 10,
        });
      } catch (error) {
        message = error instanceof Error ? error.message : String(error);
      }
      expect(message).toContain("did not report ready within 120ms");
      expect(message).toContain("still running");
      expect(message).toContain("direct fixture diagnostic");
      expect(owned.hasExited()).toBe(false);
    } finally {
      await disposeNativeJobsFixture(owned, dir, { stopTimeoutMs: 50, killTimeoutMs: 3_000 });
    }
    expect(owned.hasExited()).toBe(true);
  });

  it("reports direct output and exit state when the fixture exits before ready", async () => {
    const dir = await tempDir();
    const readyFile = path.join(dir, "missing-ready.json");
    const child = spawn(
      process.execPath,
      ["-e", "process.stderr.write('fixture exited loudly\\n'); process.exit(3)"],
      { stdio: "pipe" },
    );
    spareChildren.push(child);
    const owned = new OwnedFixtureProcess(child);
    try {
      await expect(
        waitForNativeJobsReady({
          readyFile,
          process: owned,
          timeoutMs: 2_000,
          pollIntervalMs: 10,
        }),
      ).rejects.toMatchObject({
        message: expect.stringMatching(
          /exited before reporting ready[\s\S]*exit code 3[\s\S]*fixture exited loudly/,
        ),
      });
    } finally {
      await disposeNativeJobsFixture(owned, dir, { stopTimeoutMs: 50, killTimeoutMs: 3_000 });
    }
  });

  it("terminates only its exact owned child within a bounded stop/kill budget", async () => {
    const dir = await tempDir();
    const target = stayAlive();
    const sibling = stayAlive();
    const owned = new OwnedFixtureProcess(target);
    const started = Date.now();
    await disposeNativeJobsFixture(owned, dir, { stopTimeoutMs: 50, killTimeoutMs: 3_000 });
    expect(owned.hasExited()).toBe(true);
    expect(Date.now() - started).toBeLessThan(7_000);
    expect(sibling.exitCode).toBeNull();
    expect(sibling.signalCode).toBeNull();
  });

  it("removes its temp directory even when the child had already exited", async () => {
    const dir = await tempDir();
    const nested = path.join(dir, "nested");
    await mkdir(nested);
    const child = spawn(process.execPath, ["-e", "process.exit(0)"], { stdio: "pipe" });
    const owned = new OwnedFixtureProcess(child);
    await owned.waitForExit(2_000);
    await disposeNativeJobsFixture(owned, dir, { stopTimeoutMs: 50, killTimeoutMs: 1_000 });
    await expect(stat(dir)).rejects.toThrow();
  });
});
