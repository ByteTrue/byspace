import { spawn, type ChildProcess } from "node:child_process";
import { mkdtemp, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { once } from "node:events";
import { test, expect } from "@playwright/test";
import { buildSeededHost } from "../support/helpers/daemon-registry";
import { buildHostAgentDetailRoute } from "../../src/utils/host-routes";

interface Fixture {
  url: string;
  serverId: string;
  agentId: string;
  workspaceId: string;
}
let fixture: Fixture;
let dir: string;
let child: ChildProcess | undefined;
let stopFile: string;
let exited: Promise<unknown>;

async function absoluteFile(name: string): Promise<string> {
  const value = process.env[name];
  if (!value || !path.isAbsolute(value) || !(await stat(value)).isFile()) {
    throw new Error(`${name} must name an explicit absolute fixture file`);
  }
  return value;
}

test.beforeAll(async () => {
  // Both files must be supplied by the person authorizing the browser run. No PATH
  // provider discovery, current daemon probing, or automatic daemon/build startup.
  const binary = await absoluteFile("BYSPACE_NATIVE_JOBS_TEST_BINARY");
  const index = await absoluteFile("BYSPACE_NATIVE_JOBS_BROWSER_INDEX");
  const assets = path.dirname(index);
  if (path.basename(index) !== "index.html") throw new Error("Expected built web index.html");
  dir = await mkdtemp(path.join(tmpdir(), "byspace-native-jobs-browser-"));
  const readyFile = path.join(dir, "ready.json");
  stopFile = path.join(dir, "stop");
  const args = ["-test.run=^TestNativeJobsBrowserFixture$", "-test.parallel=1"];
  if (args.some((arg) => !arg.trim())) throw new Error("Blank fixture argument");
  child = spawn(binary, args, {
    cwd: dir,
    env: {
      SystemRoot: process.env.SystemRoot,
      HOME: dir,
      USERPROFILE: dir,
      APPDATA: dir,
      LOCALAPPDATA: dir,
      TEMP: dir,
      TMP: dir,
      GOMAXPROCS: "2",
      BYSPACE_NATIVE_JOBS_BROWSER_ASSETS: assets,
      BYSPACE_NATIVE_JOBS_BROWSER_READY: readyFile,
      BYSPACE_NATIVE_JOBS_BROWSER_STOP: stopFile,
    },
    stdio: "pipe",
  });
  exited = once(child, "exit");
  let output = "";
  child.stdout?.on("data", (data: Buffer) => {
    output += data.toString();
  });
  child.stderr?.on("data", (data: Buffer) => {
    output += data.toString();
  });
  await expect
    .poll(async () => {
      if (child?.exitCode !== null) throw new Error(`Fixture exited: ${output}`);
      try {
        fixture = JSON.parse(await readFile(readyFile, "utf8")) as Fixture;
        return true;
      } catch {
        return false;
      }
    })
    .toBe(true);
  if (new URL(fixture.url).hostname !== "127.0.0.1") throw new Error("Fixture must own loopback");
});

test.afterAll(async () => {
  if (stopFile) await writeFile(stopFile, "stop");
  if (child) await exited;
  if (dir) await rm(dir, { recursive: true, force: true });
});

test("native track preserves read-only jobs and exposes stop failure, retry and terminal refresh", async ({
  page,
  request,
}) => {
  const daemon = buildSeededHost({
    serverId: fixture.serverId,
    endpoint: new URL(fixture.url).host,
    nowIso: new Date().toISOString(),
  });
  await page.addInitScript((host) => {
    localStorage.setItem("@byspace:daemon-registry", JSON.stringify([host]));
    localStorage.setItem("@byspace:e2e", "1");
  }, daemon);
  await page.goto(
    fixture.url + buildHostAgentDetailRoute(fixture.serverId, fixture.agentId, fixture.workspaceId),
  );
  const pill = page.getByTestId("pi-background-terminal-track");
  await expect(pill).toBeVisible();
  await pill.click();
  const panel = page.getByTestId("pi-background-terminal-track-panel");
  await expect(panel.getByText("Read-only native work")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Stop native-read-only" })).toHaveCount(0);
  await expect(panel.getByText("foreign-work")).toHaveCount(0);
  await panel.getByRole("button", { name: "Stop native-build" }).click();
  await expect(panel.getByRole("alert")).toContainText("Could not stop");
  await request.post(fixture.url + "/__fixture/native-jobs", {
    data: { running: true, failStop: false },
  });
  await panel.getByRole("button", { name: "Stop native-build" }).click();
  await expect(panel.getByText("Native build", { exact: true })).toHaveCount(0);
  await expect(panel.getByText("Read-only native work")).toBeVisible();
  await expect(panel.getByRole("alert")).toHaveCount(0);
  // A real timer-driven network refresh fails and keeps the last authoritative roster.
  await request.post(fixture.url + "/__fixture/native-jobs", {
    data: { running: false, failList: true },
  });
  await expect(
    panel.getByText("Could not refresh background activity. Showing the last known state."),
  ).toBeVisible({ timeout: 15_000 });
  await request.post(fixture.url + "/__fixture/native-jobs", { data: { running: false } });
  await panel.getByRole("button", { name: "Retry" }).click();
  await expect(
    panel.getByText("Could not refresh background activity. Showing the last known state."),
  ).toHaveCount(0);
});
