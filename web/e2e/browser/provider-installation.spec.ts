import { copyFile, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import type { WebSocketRoute } from "@playwright/test";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { fileURLToPath } from "node:url";
import { expect, test } from "../support/fixtures";
import { checkedNodeFixtureCommand } from "../support/helpers/fixture-command";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { getServerId } from "../support/helpers/server-id";
import { gotoAppShell } from "../support/helpers/app";

const fixtureRoot = fileURLToPath(new URL("../../../.dev/", import.meta.url));
const englishState = path.join(fixtureRoot, "provider-installation-fixture-en");
const chineseState = path.join(fixtureRoot, "provider-installation-fixture-zh-CN");
const inspectionState = path.join(fixtureRoot, "provider-installation-inspection");
const disabledState = path.join(fixtureRoot, "provider-installation-disabled");
const launcher = fileURLToPath(new URL("../fixtures/provider-installation.mjs", import.meta.url));
const command = checkedNodeFixtureCommand(process.execPath, launcher);

async function prepareAlternateLauncher(directory: string) {
  const alternate = path.join(directory, "alternate-launcher.mjs");
  await copyFile(launcher, alternate);
  return checkedNodeFixtureCommand(process.execPath, alternate, "--fixture-launch-b");
}
test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        claude: { enabled: false, command, env: { BYSPACE_INSTALLATION_FIXTURE: disabledState } },
        codex: { enabled: false },
        opencode: { enabled: false },
        pi: { enabled: false },
        copilot: {
          enabled: true,
          extends: "acp",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: englishState },
        },
        "copilot-inspection": {
          enabled: true,
          extends: "copilot",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: inspectionState },
        },
        "copilot-zh": {
          enabled: true,
          extends: "copilot",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: chineseState },
        },
      },
    },
  },
});
test.afterAll(async () => {
  await rm(englishState, { recursive: true, force: true });
  await rm(chineseState, { recursive: true, force: true });
  await rm(inspectionState, { recursive: true, force: true });
  await rm(disabledState, { recursive: true, force: true });
});

test("disabled installations stay hidden; pending inspection can be refreshed and retried after failure", async ({
  page,
}) => {
  await mkdir(disabledState, { recursive: true });
  await mkdir(inspectionState, { recursive: true });
  await writeFile(path.join(inspectionState, "inspect-wait"), "1");
  await gotoAppShell(page);
  await page.goto(`/settings/hosts/${getServerId()}/providers/claude`);
  await expect(page.getByTestId("provider-installation")).toHaveCount(0);
  await expect(readFile(path.join(disabledState, "calls"), "utf8")).rejects.toThrow();
  await page.goto(`/settings/hosts/${getServerId()}/providers/copilot-inspection`);
  await expect
    .poll(async () =>
      readFile(path.join(inspectionState, "inspect-started"), "utf8").catch(() => ""),
    )
    .toBe("1");
  const installation = page.getByTestId("provider-installation");
  const refresh = page.getByTestId("provider-installation-refresh");
  await refresh.click();
  await expect(refresh).toBeDisabled();
  await writeFile(path.join(inspectionState, "inspect-fail"), "1");
  await writeFile(path.join(inspectionState, "inspect-release"), "1");
  await expect(installation).toContainText("Unable to check installation");
  await expect(installation.getByRole("alert")).toBeVisible();
  await expect(refresh).toBeEnabled();
  await rm(path.join(inspectionState, "inspect-wait"), { force: true });
  await rm(path.join(inspectionState, "inspect-fail"), { force: true });
  await refresh.click();
  await expect(installation).toContainText("1.0.110");
  await expect(installation.getByRole("alert")).toHaveCount(0);
  expect(await readFile(path.join(inspectionState, "calls"), "utf8")).not.toContain("update");
});

for (const locale of ["en", "zh-CN"]) {
  test.describe(locale, () => {
    test.use({ locale });
    // Separate saved launches also keep the two operation ledgers independent.
    const state = locale === "en" ? englishState : chineseState;
    const provider = locale === "en" ? "copilot" : "copilot-zh";
    test("provider updater retains progress across reload, fails, cancels and retries", async ({
      page,
    }, testInfo) => {
      test.setTimeout(120_000);
      await mkdir(state, { recursive: true });
      await rm(path.join(state, "version"), { force: true });
      await rm(path.join(state, "release"), { force: true });
      await writeFile(path.join(state, "fail"), "1");
      await gotoAppShell(page);
      await page.goto(`/settings/hosts/${getServerId()}/providers/${provider}`);
      const installation = page.getByTestId("provider-installation");
      const operation = page.getByTestId("provider-installation-operation");
      const update = page.getByTestId("provider-installation-update");
      await page.getByTestId("provider-installation-refresh").click();
      await expect(installation).toContainText("1.0.110");
      await expect(installation).toContainText(
        locale === "en" ? "Automatic update checks are not supported" : "不支持自动检查更新",
      );
      await update.click();
      await expect(operation).toContainText("Controlled updater waiting");
      await expect(update).toBeDisabled();
      await page.reload();
      await expect(operation).toContainText("Controlled updater waiting");
      await writeFile(path.join(state, "release"), "1");
      await expect(operation).toContainText("Controlled update failed");
      await expect(operation).toContainText(locale === "en" ? "Update failed" : "更新失败");
      await page.screenshot({ path: testInfo.outputPath(`failure-${locale}.png`) });
      await rm(path.join(state, "release"), { force: true });
      await rm(path.join(state, "fail"), { force: true });
      await update.click();
      await expect(operation).toContainText("Controlled updater waiting");
      await operation
        .getByRole("button", { name: locale === "en" ? "Cancel update" : "取消更新", exact: true })
        .click();
      await expect(operation).toContainText(locale === "en" ? "Update cancelled" : "已取消更新");
      await update.click();
      await expect(operation).toContainText("Controlled updater waiting");
      await writeFile(path.join(state, "release"), "1");
      await expect(operation).toContainText(locale === "en" ? "Update completed" : "更新完成");
      await expect(installation).toContainText("1.0.111");
      await page.screenshot({ path: testInfo.outputPath(`success-${locale}.png`) });
    });
  });
}

test("the open installation section follows a saved command change for the same provider", async ({
  page,
}, testInfo) => {
  const provider = "copilot-saved-command";
  const state = testInfo.outputPath("launch");
  await mkdir(state, { recursive: true });
  const commandB = await prepareAlternateLauncher(state);
  const client = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "installation-save",
  });
  try {
    await client.patchDaemonConfig({
      providers: {
        [provider]: {
          enabled: true,
          extends: "copilot",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: state },
        },
      },
    });
    await page.goto(`/settings/hosts/${getServerId()}/providers/${provider}`);
    const installation = page.getByTestId("provider-installation");
    await expect(installation).toContainText("1.0.110");

    await expect(
      client.patchDaemonConfig({
        providers: { [provider]: { command: [""] } },
      }),
    ).rejects.toThrow();
    const unchanged = await client.patchDaemonConfig({ providers: { [provider]: { command } } });
    expect(unchanged.config.providers[provider]?.command).toEqual(command);
    await expect(installation).toContainText("1.0.110");
    await expect(page.getByTestId("provider-installation-operation")).toHaveCount(0);

    await client.patchDaemonConfig({
      providers: { [provider]: { command: commandB } },
    });

    await expect(installation).toContainText("2.0.210");
    await expect(installation).not.toContainText("1.0.110");
  } finally {
    await client.patchDaemonConfig({ removeProviders: [provider] });
    await client.close();
  }
});

test("a command edit discards held old replies and retains exact cancellation", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const provider = "copilot-held-installation";
  const launchA = testInfo.outputPath("launch-a");
  const launchB = testInfo.outputPath("launch-b");
  await Promise.all([mkdir(launchA, { recursive: true }), mkdir(launchB, { recursive: true })]);
  const commandB = await prepareAlternateLauncher(launchB);
  const client = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "installation-observer",
  });

  const held = new Map<string, { socket: WebSocketRoute; raw: string | Buffer }>();
  const hold = new Set<string>(["check"]);
  const cancelIDs: string[] = [];
  const observingSockets = new Set<WebSocketRoute>();
  const serverInfoFrames = new Map<WebSocketRoute, string>();
  let observationRequests = 0;
  let forwardedChecks = 0;
  let reconnect = async () => {};
  await writeFile(path.join(launchA, "noisy-progress"), "1");
  await page.clock.install();
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((raw) => {
      const { message } = JSON.parse(raw.toString());
      if (
        message?.type === "provider.installation.get_update.request" &&
        message.provider === provider
      ) {
        observingSockets.add(ws);
        observationRequests++;
        reconnect = () => ws.close({ code: 1012, reason: "Fixture reconnect" });
      }
      if (
        message?.type === "provider.installation.cancel_update.request" &&
        message.provider === provider
      ) {
        cancelIDs.push(message.operationId);
      }
      server.send(raw);
    });
    server.onMessage((raw) => {
      const { message } = JSON.parse(raw.toString());
      if (message?.type === "status" && message.payload?.status === "server_info") {
        serverInfoFrames.set(ws, raw.toString());
      }
      const kind = /^provider\.installation\.(inspect|check|get_update)\.response$/.exec(
        message?.type,
      )?.[1];
      if (kind && message.payload?.provider === provider) {
        if (hold.delete(kind)) {
          held.set(kind, { socket: ws, raw });
          return;
        }
        if (kind === "check") forwardedChecks++;
      }
      ws.send(raw);
    });
  });

  try {
    await client.patchDaemonConfig({
      providers: {
        [provider]: {
          enabled: true,
          extends: "copilot",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: launchA },
        },
      },
    });
    const first = await client.updateProviderInstallation(provider);
    expect(first.error).toBeNull();
    const operationID = first.operation?.id;
    expect(operationID).toMatch(/^\d+-\d+$/);
    const duplicate = await client.updateProviderInstallation(provider);
    expect(duplicate.operation?.id).toBe(operationID);
    await page.goto(`/settings/hosts/${getServerId()}/providers/${provider}`);
    const installation = page.getByTestId("provider-installation");
    const operation = page.getByTestId("provider-installation-operation");
    await expect(installation).toContainText("1.0.110");
    await expect(operation).toContainText("Controlled updater waiting");
    await expect(operation).toContainText("Earlier output was truncated");
    const output = await operation.locator("pre").textContent();
    expect(Buffer.byteLength(output ?? "")).toBeLessThanOrEqual(64 * 1024);
    expect(output?.includes("\u001b") || output?.includes("DISCARDED_OUTPUT_START")).toBe(false);

    hold.add("inspect");
    hold.add("get_update");
    await rm(path.join(launchA, "inspect-started"), { force: true });
    await writeFile(path.join(launchA, "inspect-wait"), "1");
    await page.getByTestId("provider-installation-refresh").click();
    await expect
      .poll(() => readFile(path.join(launchA, "inspect-started"), "utf8").catch(() => ""), {
        timeout: 20_000,
      })
      .toBe("1");
    await writeFile(path.join(launchA, "inspect-release"), "1");
    await expect
      .poll(() => Array.from(held.keys()).sort(), { timeout: 20_000 })
      .toEqual(["check", "get_update", "inspect"]);

    await client.patchDaemonConfig({
      providers: {
        [provider]: {
          extends: "agy",
          command: commandB,
          env: { BYSPACE_INSTALLATION_FIXTURE: launchB },
        },
      },
    });
    await expect(installation).toContainText("2.0.210");
    await expect(installation).toContainText("Automatic update checks are not supported");
    expect(forwardedChecks).toBe(1);
    await expect(installation.getByRole("link", { name: "Update instructions" })).toHaveCount(0);
    await expect(page.getByTestId("provider-installation-update")).toHaveCount(0);
    await expect(operation).toHaveCount(0);

    for (const frame of Array.from(held.values()).toReversed()) frame.socket.send(frame.raw);
    await expect(installation).not.toContainText("1.0.110");
    const cancelPrevious = installation.getByRole("button", { name: "Cancel update", exact: true });
    await expect(cancelPrevious).toBeVisible();
    await cancelPrevious.click();
    expect(cancelIDs).toEqual([operationID]);
    await expect(
      installation.getByRole("button", { name: "Cancel update", exact: true }),
    ).toHaveCount(0);
    expect(
      (await readFile(path.join(launchA, "calls"), "utf8"))
        .split("\n")
        .filter((call) => call === "update"),
    ).toHaveLength(1);
    expect(await readFile(path.join(launchB, "calls"), "utf8")).not.toContain("update");

    const socketsBeforeReconnect = observingSockets.size;
    await reconnect();
    await expect.poll(() => observingSockets.size).toBeGreaterThan(socketsBeforeReconnect);
    await expect(installation).toContainText("2.0.210");
    await expect(installation).not.toContainText("1.0.110");
    await expect(operation).toHaveCount(0);

    held.clear();
    hold.add("get_update");
    await expect.poll(() => held.has("get_update")).toBe(true);
    const activeSocket = Array.from(observingSockets).at(-1);
    const info = activeSocket && serverInfoFrames.get(activeSocket);
    if (!activeSocket || !info) throw new Error("Missing the active socket's server info");
    // Exercise the browser's grant-delivery boundary on the live socket, even
    // if a reply already authorized by the daemon reaches it after withdrawal.
    const denied = JSON.parse(info);
    denied.message.payload.permissions = ["workspace.read"];
    activeSocket.send(JSON.stringify(denied));
    await expect(installation).toHaveCount(0);
    const withdrawnReply = held.get("get_update");
    if (withdrawnReply) withdrawnReply.socket.send(withdrawnReply.raw);
    const beforeWithdrawnPoll = observationRequests;
    await page.clock.runFor(3_500);
    expect(observationRequests).toBe(beforeWithdrawnPoll);
    await expect(installation).toHaveCount(0);
  } finally {
    await Promise.all([
      writeFile(path.join(launchA, "release"), "1"),
      writeFile(path.join(launchA, "inspect-release"), "1"),
    ]);
    await client.patchDaemonConfig({ removeProviders: [provider] });
    await client.close();
  }
});

test("a lost update acknowledgement is resolved by observation after reconnect", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const provider = "copilot-unknown-update";
  const state = testInfo.outputPath("launch");
  await mkdir(state, { recursive: true });
  const client = await connectToDaemon<DaemonConnection>({ connectionIdPrefix: "unknown-update" });
  let lostSocket: WebSocketRoute | undefined;
  let starts = 0;
  const observations: Array<{ socket: WebSocketRoute; raw: string | Buffer }> = [];
  let holdObservations = true;
  await page.routeWebSocket(daemonWsRoutePattern(), (socket) => {
    const server = socket.connectToServer();
    socket.onMessage((raw) => {
      const { message } = JSON.parse(raw.toString());
      if (
        message?.type === "provider.installation.update.request" &&
        message.provider === provider
      ) {
        starts++;
      }
      server.send(raw);
    });
    server.onMessage(async (raw) => {
      const { message } = JSON.parse(raw.toString());
      if (message?.payload?.provider === provider) {
        if (message.type === "provider.installation.update.response" && !lostSocket) {
          lostSocket = socket;
          await socket.close({ code: 1012, reason: "Fixture lost update reply" });
          return;
        }
        if (
          message.type === "provider.installation.get_update.response" &&
          lostSocket &&
          socket !== lostSocket &&
          holdObservations
        ) {
          observations.push({ socket, raw });
          return;
        }
      }
      socket.send(raw);
    });
  });
  try {
    await client.patchDaemonConfig({
      providers: {
        [provider]: {
          enabled: true,
          extends: "copilot",
          command,
          env: { BYSPACE_INSTALLATION_FIXTURE: state },
        },
      },
    });
    await page.goto(`/settings/hosts/${getServerId()}/providers/${provider}`);
    const update = page.getByTestId("provider-installation-update");
    await update.click();
    await expect.poll(() => observations.length).toBeGreaterThan(0);
    await expect(update).toBeDisabled();
    expect(starts).toBe(1);

    holdObservations = false;
    for (const frame of observations) frame.socket.send(frame.raw);
    const operation = page.getByTestId("provider-installation-operation");
    await expect(operation).toContainText("Controlled updater waiting");
    await expect(update).toBeDisabled();
    await writeFile(path.join(state, "release"), "1");
    await expect(operation).toContainText("Update completed");
    await expect(page.getByTestId("provider-installation")).toContainText("1.0.111");
    expect(starts).toBe(1);
  } finally {
    await writeFile(path.join(state, "release"), "1");
    await client.patchDaemonConfig({ removeProviders: [provider] });
    await client.close();
  }
});
